package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

type POSImportHandler struct {
	pool    *pgxpool.Pool
	queries *db.Queries
}

func NewPOSImportHandler(pool *pgxpool.Pool, queries *db.Queries) *POSImportHandler {
	return &POSImportHandler{pool: pool, queries: queries}
}

// Parse — POST /api/pos-import/parse
// Accepts a multipart Excel upload and returns parsed data as JSON preview (no DB writes).
func (h *POSImportHandler) Parse(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(20 << 20); err != nil {
		respondError(w, http.StatusBadRequest, "gagal membaca form (maks 20 MB)")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		respondError(w, http.StatusBadRequest, "tidak ada file yang diunggah")
		return
	}
	defer file.Close()

	result, err := service.ParsePOSExcel(file, header.Filename)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Keep what the file said, server-side, for the audit (see migration 098).
	// The confirm must name this batch: it is the "original" side of the
	// comparison, and taking it from the client would let it be edited along
	// with the figures it audits. The file itself is not kept.
	ctx := r.Context()
	parsed, err := json.Marshal(result.AuditSnapshot())
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan hasil baca file")
		return
	}
	_ = h.queries.DeleteStalePOSImportBatches(ctx)
	batchID, err := h.queries.InsertPOSImportBatch(ctx, &db.InsertPOSImportBatchParams{
		Filename: result.Filename,
		Parsed:   parsed,
		ParsedBy: optionalUser(middleware.UserIDFromCtx(ctx)),
	})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan hasil baca file")
		return
	}

	respondJSON(w, http.StatusOK, struct {
		*service.POSParseResult
		BatchID pgtype.UUID `json:"batch_id"`
	}{result, batchID})
}

// optionalUser maps the zero UUID (no authenticated user) to NULL.
func optionalUser(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: id != uuid.Nil}
}

// confirmMapping is one line in a confirm request (revenue / cash / discount / expense).
type confirmMapping struct {
	Label     string `json:"label"`
	AccountID string `json:"account_id"`
	Amount    int64  `json:"amount"`
}

// confirmEntry is one date-group in the confirm request body.
type confirmEntry struct {
	Date             string           `json:"date"`
	Description      string           `json:"description"`
	RevenueMappings  []confirmMapping `json:"revenue_mappings"`
	CashMappings     []confirmMapping `json:"cash_mappings"`
	DiscountMappings []confirmMapping `json:"discount_mappings"`
	ExpenseMappings  []confirmMapping `json:"expense_mappings"`
}

// Confirm — POST /api/pos-import/confirm
// Saves parsed data with account mappings, updating account balances per entry.
func (h *POSImportHandler) Confirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Imports  []confirmEntry `json:"imports"`
		Filename string         `json:"filename"`
		// BatchID names the parse this confirm belongs to (POST /parse returns
		// it). Required: it is what the audit compares the saved figures with.
		BatchID     string                       `json:"batch_id"`
		Commissions []service.POSCommissionInput `json:"commissions"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	if len(body.Imports) == 0 {
		respondError(w, http.StatusBadRequest, "data tidak lengkap")
		return
	}

	ctx := r.Context()
	userID := middleware.UserIDFromCtx(ctx)
	username := middleware.UsernameFromCtx(ctx)

	// Validate before touching the DB.
	for _, entry := range body.Imports {
		if entry.Date == "" {
			respondError(w, http.StatusBadRequest, "tanggal wajib diisi")
			return
		}
		for _, m := range append(entry.RevenueMappings, entry.CashMappings...) {
			if m.AccountID == "" {
				respondError(w, http.StatusBadRequest, fmt.Sprintf(`akun belum dipilih untuk "%s"`, m.Label))
				return
			}
			if m.Amount <= 0 {
				respondError(w, http.StatusBadRequest, fmt.Sprintf(`jumlah tidak valid untuk "%s"`, m.Label))
				return
			}
		}
		for _, m := range entry.DiscountMappings {
			if m.AccountID == "" {
				respondError(w, http.StatusBadRequest, "akun diskon belum dipilih")
				return
			}
		}
		for _, m := range entry.ExpenseMappings {
			if m.AccountID == "" {
				respondError(w, http.StatusBadRequest, "akun biaya tambahan belum dipilih")
				return
			}
		}
	}

	// The parse this confirm belongs to, for the audit of what was changed.
	// The audit is a by-product, never a gate: a missing, unknown or unreadable
	// batch (a page loaded before an update, a batch swept away) saves the
	// import without one. Only a batch already confirmed is refused, because
	// that is the same file being submitted twice.
	var batchID pgtype.UUID
	var parsed service.POSAuditParsed
	if batchUUID, err := parseUUID(body.BatchID); err == nil {
		id := pgtype.UUID{Bytes: batchUUID, Valid: true}
		batch, err := h.queries.GetPOSImportBatch(ctx, id)
		switch {
		case err == nil && batch.ConfirmedAt.Valid:
			respondError(w, http.StatusConflict, "file ini sudah dikonfirmasi — unggah ulang file untuk mengimpor lagi")
			return
		case err == nil && json.Unmarshal(batch.Parsed, &parsed) == nil:
			batchID = id
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			respondError(w, http.StatusInternalServerError, "gagal mengambil data hasil baca file")
			return
		}
	}
	hasBatch := batchID.Valid
	filePayments := map[string]bool{}
	for _, p := range parsed.Payments {
		filePayments[p.Name] = true
	}
	// Commission rows only feed the audit (the journal is built from the
	// mappings), so a row the audit cannot use is dropped, not refused.
	commissions := body.Commissions[:0]
	for _, c := range body.Commissions {
		if hasBatch && !filePayments[c.PaymentLabel] {
			continue
		}
		if c.PosAmount <= 0 || c.RealAmount < 0 {
			continue
		}
		commissions = append(commissions, c)
	}
	body.Commissions = commissions
	toAudit := func(ms []confirmMapping) []service.POSAuditLine {
		out := make([]service.POSAuditLine, len(ms))
		for i, m := range ms {
			out[i] = service.POSAuditLine{Label: m.Label, AccountID: m.AccountID, Amount: m.Amount}
		}
		return out
	}
	var dates []string
	var rev, cash, disc, exp [][]service.POSAuditLine
	for _, e := range body.Imports {
		dates = append(dates, e.Date)
		rev = append(rev, toAudit(e.RevenueMappings))
		cash = append(cash, toAudit(e.CashMappings))
		disc = append(disc, toAudit(e.DiscountMappings))
		exp = append(exp, toAudit(e.ExpenseMappings))
	}
	submitted := service.SummarizePOSSubmission(dates, rev, cash, disc, exp, body.Commissions)
	submittedJSON, err := json.Marshal(submitted)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyiapkan data audit")
		return
	}
	audit := service.ComparePOSImport(parsed, submitted)
	auditNote := "sesuai file"
	if !hasBatch {
		auditNote = "tanpa audit file"
	} else if audit.EditedCount > 0 {
		auditNote = fmt.Sprintf("%d angka diubah manual", audit.EditedCount)
	}
	if n := len(body.Commissions); n > 0 {
		auditNote += fmt.Sprintf(", %d komisi platform", n)
	}

	type savedImport struct {
		ID          pgtype.UUID        `json:"id"`
		Description pgtype.Text        `json:"description"`
		Date        pgtype.Date        `json:"date"`
		SourceFile  pgtype.Text        `json:"source_file"`
		TotalAmount int64              `json:"total_amount"`
		CreatedAt   pgtype.Timestamptz `json:"created_at"`
	}

	var savedImports []savedImport

	for i, entry := range body.Imports {
		saleDate, err := time.Parse("2006-01-02", entry.Date)
		if err != nil {
			respondError(w, http.StatusBadRequest, fmt.Sprintf("format tanggal tidak valid: %s", entry.Date))
			return
		}

		totalRevenue := int64(0)
		for _, m := range entry.RevenueMappings {
			totalRevenue += m.Amount
		}

		description := entry.Description
		if description == "" {
			description = fmt.Sprintf("POS Import %s", entry.Date)
		}

		tx, err := h.pool.Begin(ctx)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
			return
		}

		qtx := h.queries.WithTx(tx)

		// One journal entry per import:
		//
		//   Dr cash accounts        the payment-channel breakdown
		//     Cr revenue accounts   per-category net sales
		//   Dr Piutang Ongkir DO    delivery fee earned, not yet settled
		//     Cr the mapped account delivery fee revenue
		//
		// Discount lines are not posted. The parser computes Net = gross - disc
		// (service/pos_import.go) and the payment breakdown sums to Net, so the
		// revenue figures are already net of discount — posting them again would
		// double-count. Confirmed across the existing imports: cash equals
		// revenue on 100 of 103 while discounts total ~51M.
		//
		// "ExpenseMappings" carries the POS "Biaya Tambahan" column, which is the
		// delivery fee — revenue, despite the field name (kept for the client's
		// payload shape). Net excludes it and so does the payment breakdown, so
		// the money is earned but not yet in any cash account: it is a receivable
		// until the platform settles.
		//
		// With both pairs balanced, the only residual left is the POS's own
		// rounding (a few rupiah per import), which still goes to the suspense
		// account rather than being dropped.
		var journalLines []service.Line
		var net int64

		addLine := func(m confirmMapping, debit bool) bool {
			accountID, err := parseUUID(m.AccountID)
			if err != nil {
				tx.Rollback(ctx)
				respondError(w, http.StatusBadRequest, fmt.Sprintf("account_id tidak valid untuk \"%s\"", m.Label))
				return false
			}
			line := service.Cr(accountID, m.Amount)
			if debit {
				line = service.Dr(accountID, m.Amount)
			}
			journalLines = append(journalLines, line.WithMemo(m.Label))
			net += line.Amount
			return true
		}

		for _, m := range entry.CashMappings {
			if !addLine(m, true) {
				return
			}
		}
		for _, m := range entry.RevenueMappings {
			if !addLine(m, false) {
				return
			}
		}

		// Delivery fee: Cr the mapped revenue account, Dr the receivable.
		var deliveryFee int64
		for _, m := range entry.ExpenseMappings {
			if !addLine(m, false) {
				return
			}
			deliveryFee += m.Amount
		}
		if deliveryFee != 0 {
			receivable, err := qtx.GetSystemAccountByNumber(ctx, pgtype.Int4{Int32: service.DeliveryFeeReceivableNumber, Valid: true})
			if err != nil {
				tx.Rollback(ctx)
				respondError(w, http.StatusInternalServerError, "akun piutang ongkir DO tidak ditemukan")
				return
			}
			journalLines = append(journalLines,
				service.Dr(receivable.ID.Bytes, deliveryFee).WithMemo("ongkir DO belum diterima dari platform"))
			net += deliveryFee
		}

		if net != 0 {
			suspense, err := qtx.GetSystemAccountByNumber(ctx, pgtype.Int4{Int32: service.SuspenseAccountNumber, Valid: true})
			if err != nil {
				tx.Rollback(ctx)
				respondError(w, http.StatusInternalServerError, "akun sementara tidak ditemukan")
				return
			}
			journalLines = append(journalLines,
				service.Dr(suspense.ID.Bytes, -net).WithMemo("pembulatan impor POS"))
		}

		// Claim the batch with the first date's transaction, so a failed first
		// date leaves it unconfirmed and a double submit gets no row back.
		if i == 0 && hasBatch {
			if _, err := qtx.ClaimPOSImportBatch(ctx, &db.ClaimPOSImportBatchParams{
				Submitted:   submittedJSON,
				ConfirmedBy: optionalUser(userID),
				ID:          batchID,
			}); err != nil {
				tx.Rollback(ctx)
				if errors.Is(err, pgx.ErrNoRows) {
					respondError(w, http.StatusConflict, "file ini sudah dikonfirmasi — unggah ulang file untuk mengimpor lagi")
					return
				}
				respondError(w, http.StatusInternalServerError, "gagal menyimpan data audit")
				return
			}
		}

		imp, err := qtx.InsertPOSImport(ctx, &db.InsertPOSImportParams{
			Description: pgtype.Text{String: description, Valid: true},
			Date:        pgtype.Date{Time: saleDate, Valid: true},
			SourceFile:  pgtype.Text{String: body.Filename, Valid: body.Filename != ""},
			TotalAmount: totalRevenue,
			CreatedBy:   pgtype.UUID{Bytes: userID, Valid: userID.String() != "00000000-0000-0000-0000-000000000000"},
			BatchID:     batchID,
		})
		if err != nil {
			tx.Rollback(ctx)
			respondError(w, http.StatusInternalServerError, "gagal menyimpan import")
			return
		}

		// Posted after the import row exists so the entry carries its source id.
		if _, err := service.Post(ctx, qtx, service.Entry{
			Date:        saleDate,
			SourceType:  service.SourcePOSImport,
			SourceID:    imp.ID.Bytes,
			Description: description,
			CreatedBy:   userID,
			Lines:       journalLines,
		}); err != nil {
			tx.Rollback(ctx)
			respondError(w, http.StatusInternalServerError, "gagal mencatat jurnal impor POS")
			return
		}

		// Insert lines for all four types.
		type lineInsert struct {
			mappings []confirmMapping
			lineType string
		}
		for _, group := range []lineInsert{
			{entry.RevenueMappings, "revenue"},
			{entry.DiscountMappings, "discount"},
			{entry.ExpenseMappings, "expense"},
			{entry.CashMappings, "cash"},
		} {
			for _, m := range group.mappings {
				accountID, err := parseUUID(m.AccountID)
				if err != nil {
					tx.Rollback(ctx)
					respondError(w, http.StatusBadRequest, "account_id tidak valid")
					return
				}
				if err := qtx.InsertPOSImportLine(ctx, &db.InsertPOSImportLineParams{
					ImportID:  imp.ID,
					AccountID: pgtype.UUID{Bytes: accountID, Valid: true},
					Label:     m.Label,
					Amount:    m.Amount,
					LineType:  group.lineType,
				}); err != nil {
					tx.Rollback(ctx)
					respondError(w, http.StatusInternalServerError, "gagal menyimpan baris import")
					return
				}
			}
		}

		if err := tx.Commit(ctx); err != nil {
			tx.Rollback(ctx)
			respondError(w, http.StatusInternalServerError, "gagal menyimpan import")
			return
		}

		_ = service.LogActivity(ctx, h.queries, service.LogParams{
			UserID:      userID,
			Username:    username,
			Action:      "CREATE",
			EntityType:  "POSImport",
			EntityID:    imp.ID.Bytes,
			Description: fmt.Sprintf("POS Import %s: %d (%d kategori, %d metode bayar) — %s", entry.Date, totalRevenue, len(entry.RevenueMappings), len(entry.CashMappings), auditNote),
		})

		savedImports = append(savedImports, savedImport{
			ID:          imp.ID,
			Description: pgtype.Text{String: description, Valid: true},
			Date:        pgtype.Date{Time: saleDate, Valid: true},
			SourceFile:  pgtype.Text{String: body.Filename, Valid: body.Filename != ""},
			TotalAmount: totalRevenue,
			CreatedAt:   imp.CreatedAt,
		})
	}

	if len(savedImports) == 1 {
		respondJSON(w, http.StatusCreated, savedImports[0])
	} else {
		respondJSON(w, http.StatusCreated, savedImports)
	}
}

// List — GET /api/pos-import
// Returns all imports with embedded lines, matching Node.js response shape.
func (h *POSImportHandler) List(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var fromDate, toDate pgtype.Date
	if s := r.URL.Query().Get("from"); s != "" {
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			respondError(w, http.StatusBadRequest, "format tanggal 'from' tidak valid")
			return
		}
		fromDate = pgtype.Date{Time: t, Valid: true}
	}
	if s := r.URL.Query().Get("to"); s != "" {
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			respondError(w, http.StatusBadRequest, "format tanggal 'to' tidak valid")
			return
		}
		toDate = pgtype.Date{Time: t, Valid: true}
	}

	imports, err := h.queries.ListPOSImports(ctx, &db.ListPOSImportsParams{
		Column1: fromDate,
		Column2: toDate,
	})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data import")
		return
	}
	if imports == nil {
		imports = []*db.ListPOSImportsRow{}
	}

	lines, err := h.queries.ListAllPOSImportLines(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil baris import")
		return
	}

	// Group lines by import_id.
	linesByImport := map[pgtype.UUID][]*db.ListAllPOSImportLinesRow{}
	for _, l := range lines {
		linesByImport[l.ImportID] = append(linesByImport[l.ImportID], l)
	}

	// Audit summary per uploaded file: how many figures were changed by hand.
	// Imports from before migration 098 have no batch and carry no summary.
	var batchIDs []pgtype.UUID
	seenBatch := map[pgtype.UUID]bool{}
	for _, imp := range imports {
		if imp.BatchID.Valid && !seenBatch[imp.BatchID] {
			seenBatch[imp.BatchID] = true
			batchIDs = append(batchIDs, imp.BatchID)
		}
	}
	summaries := map[pgtype.UUID]*posAuditSummary{}
	if len(batchIDs) > 0 {
		batches, err := h.queries.ListPOSImportBatchesByIDs(ctx, batchIDs)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "gagal mengambil data audit import")
			return
		}
		for _, b := range batches {
			if a, ok := comparePOSBatch(b.Parsed, b.Submitted); ok {
				summaries[b.ID] = &posAuditSummary{
					EditedCount:     a.EditedCount,
					CommissionCount: len(a.Commissions),
				}
			}
		}
	}

	type importWithLines struct {
		*db.ListPOSImportsRow
		Lines []*db.ListAllPOSImportLinesRow `json:"lines"`
		Audit *posAuditSummary               `json:"audit"`
	}

	result := make([]importWithLines, len(imports))
	for i, imp := range imports {
		lns := linesByImport[imp.ID]
		if lns == nil {
			lns = []*db.ListAllPOSImportLinesRow{}
		}
		result[i] = importWithLines{imp, lns, summaries[imp.BatchID]}
	}

	respondJSON(w, http.StatusOK, result)
}

// Delete — DELETE /api/pos-import/:id (admin only)
// Reverses all non-discount account balance changes, then deletes the import.
func (h *POSImportHandler) Delete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}

	userID := middleware.UserIDFromCtx(ctx)
	username := middleware.UsernameFromCtx(ctx)

	imp, err := h.queries.GetPOSImportByID(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "import tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil data import")
		return
	}

	lines, err := h.queries.GetPOSImportLinesForReversal(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil baris import")
		return
	}

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)

	qtx := h.queries.WithTx(tx)

	// Reverse the import: mirror of the confirm posting, with each line's
	// direction taken from its line_type. Rebuilt from pos_import_lines rather
	// than from the journal so that imports confirmed before the journal existed
	// still reverse correctly.
	var reversal []service.Line
	var net int64
	var deliveryFee int64
	for _, line := range lines {
		if line.LineType == "discount" {
			continue
		}
		var l service.Line
		switch line.LineType {
		case "cash":
			l = service.Cr(uuidFromPg(line.AccountID), line.Amount)
		case "expense":
			// The "Biaya Tambahan" delivery fee, credited to revenue on confirm
			// against a receivable — so reversing debits the revenue back and
			// releases the receivable below.
			l = service.Dr(uuidFromPg(line.AccountID), line.Amount)
			deliveryFee += line.Amount
		default: // revenue
			l = service.Dr(uuidFromPg(line.AccountID), line.Amount)
		}
		reversal = append(reversal, l)
		net += l.Amount
	}

	if deliveryFee != 0 {
		receivable, err := qtx.GetSystemAccountByNumber(ctx, pgtype.Int4{Int32: service.DeliveryFeeReceivableNumber, Valid: true})
		if err != nil {
			respondError(w, http.StatusInternalServerError, "akun piutang ongkir DO tidak ditemukan")
			return
		}
		l := service.Cr(receivable.ID.Bytes, deliveryFee)
		reversal = append(reversal, l)
		net += l.Amount
	}

	if net != 0 {
		suspense, err := qtx.GetSystemAccountByNumber(ctx, pgtype.Int4{Int32: service.SuspenseAccountNumber, Valid: true})
		if err != nil {
			respondError(w, http.StatusInternalServerError, "akun sementara tidak ditemukan")
			return
		}
		reversal = append(reversal,
			service.Dr(suspense.ID.Bytes, -net).WithMemo("selisih pembalikan impor POS"))
	}

	if _, err := service.Post(ctx, qtx, service.Entry{
		Date:        time.Now(),
		SourceType:  service.SourcePOSImport,
		SourceID:    id,
		Description: "Pembalikan impor POS (dihapus)",
		CreatedBy:   middleware.UserIDFromCtx(ctx),
		Lines:       reversal,
	}); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mencatat jurnal pembalikan impor POS")
		return
	}

	// Cascade delete via pos_imports (lines deleted by FK CASCADE).
	if err := qtx.DeletePOSImport(ctx, pgtype.UUID{Bytes: id, Valid: true}); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menghapus import")
		return
	}

	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menghapus import")
		return
	}

	desc := ""
	if imp.Description.Valid {
		desc = imp.Description.String
	}
	_ = service.LogActivity(ctx, h.queries, service.LogParams{
		UserID:     userID,
		Username:   username,
		Action:     "DELETE",
		EntityType: "POSImport",
		EntityID:   id,
		Description: fmt.Sprintf("Hapus POS Import %s (%s): %d — saldo akun dikembalikan",
			imp.Date.Time.Format("2006-01-02"), desc, imp.TotalAmount),
	})

	respondJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// posAuditSummary is the history list's one-glance audit of an import.
type posAuditSummary struct {
	EditedCount     int `json:"edited_count"`
	CommissionCount int `json:"commission_count"`
}

// comparePOSBatch decodes a confirmed batch and compares it. ok is false for a
// batch that was never confirmed or whose JSON cannot be read.
func comparePOSBatch(parsedJSON, submittedJSON []byte) (service.POSAudit, bool) {
	if len(submittedJSON) == 0 {
		return service.POSAudit{}, false
	}
	var p service.POSAuditParsed
	var s service.POSAuditSubmitted
	if json.Unmarshal(parsedJSON, &p) != nil || json.Unmarshal(submittedJSON, &s) != nil {
		return service.POSAudit{}, false
	}
	return service.ComparePOSImport(p, s), true
}

// Audit — GET /api/pos-import/batches/{id}
// What the POS file said next to what was saved, line by line, with the
// platform commission inputs. Works after the imports have been deleted: the
// batch keeps its own copy of what was confirmed.
func (h *POSImportHandler) Audit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	batchID := pgtype.UUID{Bytes: id, Valid: true}
	b, err := h.queries.GetPOSImportBatch(ctx, batchID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "data audit tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil data audit")
		return
	}
	audit, ok := comparePOSBatch(b.Parsed, b.Submitted)
	if !ok {
		respondError(w, http.StatusNotFound, "import ini belum dikonfirmasi")
		return
	}

	imports, err := h.queries.ListPOSImportsInBatch(ctx, batchID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data import")
		return
	}
	if imports == nil {
		imports = []*db.ListPOSImportsInBatchRow{}
	}

	accounts, err := h.queries.ListAccounts(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil akun")
		return
	}
	names := map[string]string{}
	for _, a := range accounts {
		label := a.Name
		if a.AccountNumber.Valid {
			label = fmt.Sprintf("%d · %s", a.AccountNumber.Int32, a.Name)
		}
		names[uuid.UUID(a.ID.Bytes).String()] = label
	}
	type row struct {
		service.POSAuditRow
		AccountName string `json:"account_name"`
	}
	rows := make([]row, len(audit.Rows))
	for i, r := range audit.Rows {
		rows[i] = row{r, names[r.AccountID]}
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"batch_id":          b.ID,
		"filename":          b.Filename,
		"parsed_at":         b.ParsedAt,
		"parsed_by_name":    b.ParsedByName,
		"confirmed_at":      b.ConfirmedAt,
		"confirmed_by_name": b.ConfirmedByName,
		"file_dates":        audit.FileDates,
		"saved_dates":       audit.SavedDates,
		"date_changed":      audit.DateChanged,
		"edited_count":      audit.EditedCount,
		"rows":              rows,
		"commissions":       audit.Commissions,
		"imports":           imports,
	})
}
