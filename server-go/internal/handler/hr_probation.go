package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// ProbationHandler serves Masa Percobaan: the tracking page and the daily cash
// pay of probation employees (migration 099, service/probation.go).
type ProbationHandler struct {
	pool    *pgxpool.Pool
	queries *db.Queries
}

func NewProbationHandler(pool *pgxpool.Pool, queries *db.Queries) *ProbationHandler {
	return &ProbationHandler{pool: pool, queries: queries}
}

// probationDay is a business date as a comparable "YYYY-MM-DD".
func probationDay(t time.Time) string { return t.Format("2006-01-02") }

// Tracking — GET /api/hr/probation?branch_id=
// Everyone still on probation (with days left, attendance and cash paid so
// far) plus those who finished it in the last 30 days.
func (h *ProbationHandler) Tracking(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	todayT := service.TodayWIB()
	today := pgtype.Date{Time: todayT, Valid: true}

	branchID, err := optUUIDQuery(r, "branch_id")
	if err != nil {
		respondError(w, http.StatusBadRequest, "cabang tidak valid")
		return
	}
	rows, err := h.queries.ListProbationTracking(ctx, &db.ListProbationTrackingParams{
		Today: today, BranchID: branchID,
	})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data masa percobaan")
		return
	}
	ended, err := h.queries.ListProbationEndedRecently(ctx, pgtype.Date{Time: todayT.AddDate(0, 0, -30), Valid: true})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data masa percobaan")
		return
	}

	type trackingRow struct {
		*db.ListProbationTrackingRow
		TotalDays     int     `json:"total_days"`
		DaysElapsed   int     `json:"days_elapsed"`
		DaysRemaining int     `json:"days_remaining"` // negative = overdue
		ProgressPct   float64 `json:"progress_pct"`
		LastPaidDate  string  `json:"last_paid_date"` // "" = never paid
	}
	out := make([]trackingRow, 0, len(rows))
	for _, row := range rows {
		tr := trackingRow{ListProbationTrackingRow: row}
		if row.JoinDate.Valid && row.ProbationEndDate.Valid {
			join, end := row.JoinDate.Time, row.ProbationEndDate.Time
			tr.TotalDays = daysBetween(join, end) + 1
			tr.DaysElapsed = daysBetween(join, todayT) + 1
			if tr.DaysElapsed < 0 {
				tr.DaysElapsed = 0
			}
			tr.DaysRemaining = daysBetween(todayT, end)
			if tr.TotalDays > 0 {
				p := float64(tr.DaysElapsed) / float64(tr.TotalDays) * 100
				if p > 100 {
					p = 100
				}
				tr.ProgressPct = p
			}
		}
		if row.LastPaidDate.Valid && row.LastPaidDate.Time.Year() > 1 {
			tr.LastPaidDate = probationDay(row.LastPaidDate.Time)
		}
		out = append(out, tr)
	}
	if ended == nil {
		ended = []*db.ListProbationEndedRecentlyRow{}
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"today":          probationDay(todayT),
		"employees":      out,
		"ended_recently": ended,
	})
}

func daysBetween(from, to time.Time) int {
	f := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	t := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
	return int(t.Sub(f).Hours() / 24)
}

func optUUIDQuery(r *http.Request, key string) (pgtype.UUID, error) {
	s := strings.TrimSpace(r.URL.Query().Get(key))
	if s == "" {
		return pgtype.UUID{}, nil
	}
	id, err := parseUUID(s)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}

func optDateQuery(r *http.Request, key string) (pgtype.Date, error) {
	s := strings.TrimSpace(r.URL.Query().Get(key))
	if s == "" {
		return pgtype.Date{}, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return pgtype.Date{}, err
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}

// ListPayments — GET /api/hr/probation/payments?employee_id=&branch_id=&from=&to=&include_cancelled=
func (h *ProbationHandler) ListPayments(w http.ResponseWriter, r *http.Request) {
	empID, err := optUUIDQuery(r, "employee_id")
	if err != nil {
		respondError(w, http.StatusBadRequest, "karyawan tidak valid")
		return
	}
	branchID, err := optUUIDQuery(r, "branch_id")
	if err != nil {
		respondError(w, http.StatusBadRequest, "cabang tidak valid")
		return
	}
	from, err := optDateQuery(r, "from")
	if err != nil {
		respondError(w, http.StatusBadRequest, "tanggal awal tidak valid")
		return
	}
	to, err := optDateQuery(r, "to")
	if err != nil {
		respondError(w, http.StatusBadRequest, "tanggal akhir tidak valid")
		return
	}
	rows, err := h.queries.ListProbationPayments(r.Context(), &db.ListProbationPaymentsParams{
		EmployeeID:       empID,
		BranchID:         branchID,
		FromDate:         from,
		ToDate:           to,
		IncludeCancelled: r.URL.Query().Get("include_cancelled") == "true",
	})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil pembayaran harian")
		return
	}
	if rows == nil {
		rows = []*db.ListProbationPaymentsRow{}
	}
	respondJSON(w, http.StatusOK, rows)
}

// CreatePayment — POST /api/hr/probation/payments
// {employee_id, pay_date?, amount?, note?}. pay_date defaults to today and the
// amount to the wage structure's daily rate on that date. A day is paid once.
func (h *ProbationHandler) CreatePayment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EmployeeID string `json:"employee_id"`
		PayDate    string `json:"pay_date"`
		Amount     int64  `json:"amount"`
		Note       string `json:"note"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	id, err := parseUUID(body.EmployeeID)
	if err != nil {
		respondError(w, http.StatusBadRequest, "karyawan tidak valid")
		return
	}
	todayT := service.TodayWIB()
	payDate := todayT
	if s := strings.TrimSpace(body.PayDate); s != "" {
		if payDate, err = time.Parse("2006-01-02", s); err != nil {
			respondError(w, http.StatusBadRequest, "tanggal pembayaran tidak valid")
			return
		}
	}
	if probationDay(payDate) > probationDay(todayT) {
		respondError(w, http.StatusBadRequest, "tanggal pembayaran tidak boleh di masa depan")
		return
	}
	if body.Amount < 0 {
		respondError(w, http.StatusBadRequest, "nominal tidak boleh negatif")
		return
	}

	ctx := r.Context()
	empID := pgtype.UUID{Bytes: id, Valid: true}
	emp, err := h.queries.GetEmployeeByID(ctx, empID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "karyawan tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil data karyawan")
		return
	}
	if emp.Status != "active" {
		respondError(w, http.StatusConflict, "karyawan tidak aktif")
		return
	}
	if err := probationCovers(emp, payDate); err != nil {
		respondError(w, http.StatusConflict, err.Error())
		return
	}

	var dailyRate int64
	if ws, err := service.GetCurrentWage(ctx, h.queries, empID, payDate); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil struktur gaji")
		return
	} else if ws != nil {
		dailyRate = ws.DailyRate
	}
	amount := body.Amount
	if amount == 0 {
		amount = dailyRate
	}
	if amount <= 0 {
		respondError(w, http.StatusBadRequest, "karyawan belum punya upah harian di struktur gaji: isi nominal pembayaran")
		return
	}

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	pdate := pgtype.Date{Time: payDate, Valid: true}
	if exists, err := qtx.ProbationPaymentExists(ctx, &db.ProbationPaymentExistsParams{EmployeeID: empID, PayDate: pdate}); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memeriksa pembayaran")
		return
	} else if exists {
		respondError(w, http.StatusConflict, fmt.Sprintf("%s sudah dibayar untuk tanggal %s", emp.FullName, probationDay(payDate)))
		return
	}

	actor := middleware.UserIDFromCtx(ctx)
	p, err := qtx.CreateProbationPayment(ctx, &db.CreateProbationPaymentParams{
		EmployeeID: empID,
		BranchID:   emp.BranchID,
		PayDate:    pdate,
		Amount:     amount,
		DailyRate:  dailyRate,
		Note:       strings.TrimSpace(body.Note),
		PaidBy:     pgUserID(ctx),
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			respondError(w, http.StatusConflict, fmt.Sprintf("%s sudah dibayar untuk tanggal %s", emp.FullName, probationDay(payDate)))
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}
	entryID, err := service.PostProbationPayment(ctx, qtx, p, emp.FullName, emp.BranchName, actor)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mencatat jurnal pembayaran")
		return
	}
	if err := qtx.SetProbationPaymentJournal(ctx, &db.SetProbationPaymentJournalParams{
		ID: p.ID, JournalEntryID: pgtype.UUID{Bytes: entryID, Valid: true},
	}); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      actor,
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "CREATE",
		EntityType:  "probation_payment",
		EntityID:    p.ID.Bytes,
		Description: fmt.Sprintf("Membayar upah harian masa percobaan %s tanggal %s: Rp %d", emp.FullName, probationDay(payDate), amount),
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}
	p.JournalEntryID = pgtype.UUID{Bytes: entryID, Valid: true}
	respondJSON(w, http.StatusCreated, p)
}

// probationCovers checks payDate lies inside the employee's probation: from
// the join date to the probation end — or to today while still on probation,
// so an overdue decision does not stop the daily pay.
func probationCovers(emp *db.GetEmployeeByIDRow, payDate time.Time) error {
	day := probationDay(payDate)
	if emp.JoinDate.Valid && day < probationDay(emp.JoinDate.Time) {
		return fmt.Errorf("tanggal sebelum tanggal bergabung %s", emp.FullName)
	}
	if emp.EmploymentType == service.EmploymentTypeProbation {
		return nil
	}
	if !emp.ProbationEndDate.Valid {
		return fmt.Errorf("%s tidak dalam masa percobaan", emp.FullName)
	}
	if day > probationDay(emp.ProbationEndDate.Time) {
		return fmt.Errorf("masa percobaan %s berakhir %s", emp.FullName, probationDay(emp.ProbationEndDate.Time))
	}
	return nil
}

// CancelPayment — POST /api/hr/probation/payments/{id}/cancel {reason}
// The row is kept and the entry is reversed, dated today.
func (h *ProbationHandler) CancelPayment(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = parseBody(r, &body)
	body.Reason = strings.TrimSpace(body.Reason)
	if body.Reason == "" {
		respondError(w, http.StatusBadRequest, "alasan pembatalan wajib diisi")
		return
	}

	ctx := r.Context()
	pgID := pgtype.UUID{Bytes: id, Valid: true}
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	if _, err := tx.Exec(ctx, `SELECT 1 FROM probation_daily_payments WHERE id = $1 FOR UPDATE`, pgID); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengunci pembayaran")
		return
	}
	p, err := qtx.GetProbationPayment(ctx, pgID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "pembayaran tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil pembayaran")
		return
	}
	if p.Status != "paid" {
		respondError(w, http.StatusConflict, "pembayaran ini sudah dibatalkan")
		return
	}
	emp, err := qtx.GetEmployeeByID(ctx, p.EmployeeID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data karyawan")
		return
	}
	branch, err := qtx.GetBranchByID(ctx, p.BranchID)
	branchName := ""
	if err == nil && branch != nil {
		branchName = branch.Name
	}

	actor := middleware.UserIDFromCtx(ctx)
	if _, err := service.ReverseProbationPayment(ctx, qtx, p, emp.FullName, branchName, actor); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mencatat jurnal pembatalan")
		return
	}
	if err := qtx.CancelProbationPayment(ctx, &db.CancelProbationPaymentParams{
		ID: pgID, CancelledBy: pgUserID(ctx), CancelReason: body.Reason,
	}); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal membatalkan pembayaran")
		return
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      actor,
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "CANCEL",
		EntityType:  "probation_payment",
		EntityID:    id,
		Description: fmt.Sprintf("Membatalkan upah harian masa percobaan %s tanggal %s: %s", emp.FullName, probationDay(p.PayDate.Time), body.Reason),
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pembatalan")
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"message": "pembayaran dibatalkan"})
}
