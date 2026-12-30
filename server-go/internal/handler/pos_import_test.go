package handler_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/handler"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/testutil"
)

// posAccounts holds account IDs for POS import tests.
type posAccounts struct {
	revenueID  uuid.UUID
	cashID     uuid.UUID
	expenseID  uuid.UUID
	discountID uuid.UUID
}

func setupPOSAccounts(t *testing.T, pool *pgxpool.Pool) posAccounts {
	t.Helper()
	ctx := context.Background()
	q := db.New(pool)
	suffix := uuid.New().String()[:8]

	mk := func(name, typ string) uuid.UUID {
		a, err := q.CreateAccount(ctx, &db.CreateAccountParams{
			Name: name + "-" + suffix, AccountType: typ,
		})
		if err != nil {
			t.Fatalf("create account %s: %v", name, err)
		}
		return a.ID.Bytes
	}

	accts := posAccounts{
		revenueID: mk("POSRevenue", "revenue"),
		cashID:    mk("POSCash", "asset"),
		// The "expense_mappings" field carries the POS "Biaya Tambahan" column,
		// which is the delivery fee — revenue, not a cost. The field name is kept
		// for the client's payload shape; the account behind it is revenue.
		expenseID:  mk("POSDeliveryFee", "revenue"),
		discountID: mk("POSDiscount", "expense"),
	}

	t.Cleanup(func() {
		bCtx := context.Background()
		for _, id := range []uuid.UUID{accts.revenueID, accts.cashID, accts.expenseID, accts.discountID} {
			pool.Exec(bCtx, `DELETE FROM accounts WHERE id = $1`, id)
		}
	})
	return accts
}

func cleanupPOSImport(t *testing.T, pool *pgxpool.Pool, filename string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		pool.Exec(ctx,
			`DELETE FROM pos_import_lines WHERE import_id IN (SELECT id FROM pos_imports WHERE source_file = $1)`,
			filename)
		pool.Exec(ctx, `DELETE FROM pos_imports WHERE source_file = $1`, filename)
		pool.Exec(ctx, `DELETE FROM pos_import_batches WHERE filename = $1`, filename)
	})
}

// newPOSBatch stands in for POST /parse: a confirm must name the batch the
// parse stored. parsed is the stored parser snapshot (JSON object).
func newPOSBatch(t *testing.T, pool *pgxpool.Pool, filename, parsed string) string {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO pos_import_batches (filename, parsed) VALUES ($1, $2::jsonb) RETURNING id`,
		filename, parsed).Scan(&id); err != nil {
		t.Fatalf("insert pos_import_batch: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM pos_import_batches WHERE id = $1`, id)
	})
	return id.String()
}

// TestPOSImportConfirm_RevenueAndCashUpdated is the primary account-binding
// test. After a confirm, revenue and cash accounts increase and discount stays 0.
func TestPOSImportConfirm_RevenueAndCashUpdated(t *testing.T) {
	pool := testutil.OpenDB(t)
	accts := setupPOSAccounts(t, pool)
	userID := createTestUser(t, pool)
	filename := "test-rev-" + uuid.New().String()[:8] + ".xlsx"
	cleanupPOSImport(t, pool, filename)

	h := handler.NewPOSImportHandler(pool, db.New(pool))
	authCtx := middleware.ContextWithClaims(context.Background(), testClaims(userID))

	rr := postJSON(t, h.Confirm, authCtx, map[string]any{
		"filename": filename,
		"batch_id": newPOSBatch(t, pool, filename, `{}`),
		"imports": []map[string]any{{
			"date": "2026-06-01", "description": "Test",
			"revenue_mappings":  []map[string]any{{"label": "F&B", "account_id": accts.revenueID.String(), "amount": 1000000}},
			"cash_mappings":     []map[string]any{{"label": "Cash", "account_id": accts.cashID.String(), "amount": 950000}},
			"discount_mappings": []map[string]any{{"label": "Disc", "account_id": accts.discountID.String(), "amount": 50000}},
			"expense_mappings":  []map[string]any{},
		}},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rr.Code, rr.Body.String())
	}

	if bal := getBalance(t, pool, accts.revenueID); bal != 1000000 {
		t.Errorf("revenue balance = %d, want 1000000", bal)
	}
	if bal := getBalance(t, pool, accts.cashID); bal != 950000 {
		t.Errorf("cash balance = %d, want 950000", bal)
	}
	if bal := getBalance(t, pool, accts.discountID); bal != 0 {
		t.Errorf("discount balance = %d, want 0 (discount must NOT touch balance)", bal)
	}

	var importCount int
	pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM pos_imports WHERE source_file = $1`, filename).Scan(&importCount)
	if importCount != 1 {
		t.Errorf("expected 1 pos_import row, got %d", importCount)
	}
}

// TestPOSImportConfirm_DeliveryFeeIsRevenue covers the POS "Biaya Tambahan"
// column (carried in expense_mappings): it is the delivery fee, which is revenue
// earned at the sale but excluded from the POS payment breakdown. So it credits
// the mapped revenue account and debits the delivery-fee receivable, rather than
// being debited as a cost with no counter-leg — which is how it used to leave
// the books short by its own value on every import.
func TestPOSImportConfirm_DeliveryFeeIsRevenue(t *testing.T) {
	pool := testutil.OpenDB(t)
	accts := setupPOSAccounts(t, pool)
	userID := createTestUser(t, pool)
	filename := "test-exp-" + uuid.New().String()[:8] + ".xlsx"
	cleanupPOSImport(t, pool, filename)

	h := handler.NewPOSImportHandler(pool, db.New(pool))
	authCtx := middleware.ContextWithClaims(context.Background(), testClaims(userID))

	rr := postJSON(t, h.Confirm, authCtx, map[string]any{
		"filename": filename,
		"batch_id": newPOSBatch(t, pool, filename, `{}`),
		"imports": []map[string]any{{
			"date": "2026-06-02", "description": "With expense",
			"revenue_mappings":  []map[string]any{{"label": "Rev", "account_id": accts.revenueID.String(), "amount": 500000}},
			"cash_mappings":     []map[string]any{{"label": "Cash", "account_id": accts.cashID.String(), "amount": 480000}},
			"discount_mappings": []map[string]any{},
			"expense_mappings":  []map[string]any{{"label": "Biaya Tambahan", "account_id": accts.expenseID.String(), "amount": 200000}},
		}},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rr.Code, rr.Body.String())
	}

	if bal := getBalance(t, pool, accts.revenueID); bal != 500000 {
		t.Errorf("revenue balance = %d, want 500000", bal)
	}
	if bal := getBalance(t, pool, accts.cashID); bal != 480000 {
		t.Errorf("cash balance = %d, want 480000", bal)
	}
	// Credited as revenue, not debited as a cost.
	if bal := getBalance(t, pool, accts.expenseID); bal != 200000 {
		t.Errorf("delivery fee revenue balance = %d, want 200000", bal)
	}

	// And the matching debit lands in the receivable, so the entry balances on
	// its own without falling through to the suspense account.
	// Scoped through pos_imports.source_file, which is unique per run — this
	// database keeps what the handler commits, so a description filter would
	// also pick up earlier runs of this same test.
	var receivable int64
	if err := pool.QueryRow(context.Background(),
		`SELECT COALESCE(SUM(jl.amount), 0) FROM journal_lines jl
		 JOIN journal_entries je ON je.id = jl.entry_id
		 JOIN accounts a ON a.id = jl.account_id
		 JOIN pos_imports p ON p.id = je.source_id
		 WHERE a.account_number = 10400 AND p.source_file = $1`, filename).Scan(&receivable); err != nil {
		t.Fatalf("read receivable lines: %v", err)
	}
	if receivable != 200000 {
		t.Errorf("delivery fee receivable = %d, want 200000", receivable)
	}
}

// TestPOSImportConfirm_MultiDateIndependent verifies two date entries in one
// confirm request each update balances independently (totals are additive).
func TestPOSImportConfirm_MultiDateIndependent(t *testing.T) {
	pool := testutil.OpenDB(t)
	accts := setupPOSAccounts(t, pool)
	userID := createTestUser(t, pool)
	filename := "test-multi-" + uuid.New().String()[:8] + ".xlsx"
	cleanupPOSImport(t, pool, filename)

	h := handler.NewPOSImportHandler(pool, db.New(pool))
	authCtx := middleware.ContextWithClaims(context.Background(), testClaims(userID))

	rr := postJSON(t, h.Confirm, authCtx, map[string]any{
		"filename": filename,
		"batch_id": newPOSBatch(t, pool, filename, `{}`),
		"imports": []map[string]any{
			{
				"date": "2026-06-01", "description": "Day 1",
				"revenue_mappings":  []map[string]any{{"label": "Rev", "account_id": accts.revenueID.String(), "amount": 300000}},
				"cash_mappings":     []map[string]any{{"label": "Cash", "account_id": accts.cashID.String(), "amount": 300000}},
				"discount_mappings": []map[string]any{},
				"expense_mappings":  []map[string]any{},
			},
			{
				"date": "2026-06-02", "description": "Day 2",
				"revenue_mappings":  []map[string]any{{"label": "Rev", "account_id": accts.revenueID.String(), "amount": 700000}},
				"cash_mappings":     []map[string]any{{"label": "Cash", "account_id": accts.cashID.String(), "amount": 700000}},
				"discount_mappings": []map[string]any{},
				"expense_mappings":  []map[string]any{},
			},
		},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rr.Code, rr.Body.String())
	}

	// 300 000 + 700 000 = 1 000 000 for both revenue and cash.
	if bal := getBalance(t, pool, accts.revenueID); bal != 1000000 {
		t.Errorf("revenue balance = %d, want 1000000", bal)
	}
	if bal := getBalance(t, pool, accts.cashID); bal != 1000000 {
		t.Errorf("cash balance = %d, want 1000000", bal)
	}

	// Two pos_import rows — one per date.
	var importCount int
	pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM pos_imports WHERE source_file = $1`, filename).Scan(&importCount)
	if importCount != 2 {
		t.Errorf("expected 2 pos_import rows, got %d", importCount)
	}
}

// TestPOSImportConfirm_MissingAccountIDRejected confirms 400 when a revenue
// or cash mapping has an empty account_id.
func TestPOSImportConfirm_MissingAccountIDRejected(t *testing.T) {
	pool := testutil.OpenDB(t)
	userID := createTestUser(t, pool)

	h := handler.NewPOSImportHandler(pool, db.New(pool))
	authCtx := middleware.ContextWithClaims(context.Background(), testClaims(userID))

	rr := postJSON(t, h.Confirm, authCtx, map[string]any{
		"filename": "bad.xlsx",
		"imports": []map[string]any{{
			"date": "2026-06-01", "description": "Bad",
			"revenue_mappings":  []map[string]any{{"label": "Rev", "account_id": "", "amount": 100000}},
			"cash_mappings":     []map[string]any{},
			"discount_mappings": []map[string]any{},
			"expense_mappings":  []map[string]any{},
		}},
	})
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for missing account_id, got %d", rr.Code)
	}
}

// TestPOSImportConfirm_LinesCreated verifies that pos_import_lines rows are
// written for all four line types and that the discount line does NOT alter
// any account balance.
func TestPOSImportConfirm_LinesCreated(t *testing.T) {
	pool := testutil.OpenDB(t)
	accts := setupPOSAccounts(t, pool)
	userID := createTestUser(t, pool)
	filename := "test-lines-" + uuid.New().String()[:8] + ".xlsx"
	cleanupPOSImport(t, pool, filename)

	h := handler.NewPOSImportHandler(pool, db.New(pool))
	authCtx := middleware.ContextWithClaims(context.Background(), testClaims(userID))

	rr := postJSON(t, h.Confirm, authCtx, map[string]any{
		"filename": filename,
		"batch_id": newPOSBatch(t, pool, filename, `{}`),
		"imports": []map[string]any{{
			"date": "2026-06-10", "description": "Lines test",
			"revenue_mappings":  []map[string]any{{"label": "F&B", "account_id": accts.revenueID.String(), "amount": 800000}},
			"cash_mappings":     []map[string]any{{"label": "Cash", "account_id": accts.cashID.String(), "amount": 780000}},
			"discount_mappings": []map[string]any{{"label": "Disc", "account_id": accts.discountID.String(), "amount": 20000}},
			"expense_mappings":  []map[string]any{{"label": "COGS", "account_id": accts.expenseID.String(), "amount": 100000}},
		}},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rr.Code, rr.Body.String())
	}

	// Four lines (revenue, cash, discount, expense).
	var lineCount int
	pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM pos_import_lines
		 WHERE import_id IN (SELECT id FROM pos_imports WHERE source_file = $1)`,
		filename).Scan(&lineCount)
	if lineCount != 4 {
		t.Errorf("expected 4 pos_import_lines, got %d", lineCount)
	}

	// Discount line should exist but leave the account balance at 0.
	var discLines int
	pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM pos_import_lines pil
		 JOIN pos_imports pi ON pi.id = pil.import_id
		 WHERE pi.source_file = $1 AND pil.line_type = 'discount'`,
		filename).Scan(&discLines)
	if discLines != 1 {
		t.Errorf("expected 1 discount line, got %d", discLines)
	}
	if bal := getBalance(t, pool, accts.discountID); bal != 0 {
		t.Errorf("discount account balance = %d, want 0", bal)
	}
}

// TestPOSImportAudit_EditsAndCommission covers the audit end to end: the
// parse snapshot, a confirm where the operator applies a GoFood commission and
// also hand-edits one category and one cash line, then the comparison. Only
// the hand edits count as edits; the commission's effect does not. A second
// confirm of the same parse is refused.
func TestPOSImportAudit_EditsAndCommission(t *testing.T) {
	pool := testutil.OpenDB(t)
	accts := setupPOSAccounts(t, pool)
	userID := createTestUser(t, pool)
	filename := "test-audit-" + uuid.New().String()[:8] + ".xlsx"
	cleanupPOSImport(t, pool, filename)

	parsed := `{
		"filename": "` + filename + `", "date": "2026-06-03",
		"dates": [{"date": "2026-06-03", "totalNet": 1000000, "totalGross": 1000000, "totalDisc": 0, "totalBiaya": 0}],
		"categories": [
			{"name": "Food", "gross": 600000, "disc": 0, "net": 600000, "byPayment": [
				{"payment": "Cash", "gross": 300000, "disc": 0},
				{"payment": "GoFood", "gross": 300000, "disc": 0}]},
			{"name": "Drink", "gross": 400000, "disc": 0, "net": 400000, "byPayment": [
				{"payment": "Cash", "gross": 400000, "disc": 0}]}
		],
		"payments": [
			{"name": "Cash", "gross": 700000, "disc": 0, "net": 700000},
			{"name": "GoFood", "gross": 300000, "disc": 0, "net": 300000}
		],
		"total": 1000000, "totalGross": 1000000, "totalDisc": 0, "totalBiaya": 0
	}`
	batchID := newPOSBatch(t, pool, filename, parsed)

	h := handler.NewPOSImportHandler(pool, db.New(pool))
	authCtx := middleware.ContextWithClaims(context.Background(), testClaims(userID))

	rev, cash := accts.revenueID.String(), accts.cashID.String()
	body := map[string]any{
		"filename": filename,
		"batch_id": batchID,
		// GoFood paid out 240.000 of 300.000: a 20% commission.
		"commissions": []map[string]any{{"payment_label": "GoFood", "pos_amount": 300000, "real_amount": 240000}},
		"imports": []map[string]any{{
			"date": "2026-06-03", "description": "Audit",
			"revenue_mappings": []map[string]any{
				{"label": "Food", "account_id": rev, "amount": 540000},  // 600.000 − 20% of GoFood's 300.000
				{"label": "Drink", "account_id": rev, "amount": 390000}, // hand-edited from 400.000
			},
			"cash_mappings": []map[string]any{
				{"label": "Cash", "account_id": cash, "amount": 690000}, // hand-edited from 700.000
				{"label": "GoFood", "account_id": cash, "amount": 240000},
			},
			"discount_mappings": []map[string]any{},
			"expense_mappings":  []map[string]any{},
		}},
	}
	rr := postJSON(t, h.Confirm, authCtx, body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("confirm: expected 201, got %d: %s", rr.Code, rr.Body.String())
	}

	if again := postJSON(t, h.Confirm, authCtx, body); again.Code != http.StatusConflict {
		t.Errorf("second confirm of the same parse: expected 409, got %d", again.Code)
	}
	// The audit never blocks a save: a missing or unknown batch imports without
	// one (and without a batch link), whatever the commission rows say.
	for name, id := range map[string]string{"without batch_id": "", "with an unknown batch_id": uuid.NewString()} {
		noBatch := map[string]any{"filename": filename, "batch_id": id, "imports": body["imports"],
			"commissions": []map[string]any{{"payment_label": "GoFood", "pos_amount": 0, "real_amount": 240000}}}
		rr := postJSON(t, h.Confirm, authCtx, noBatch)
		if rr.Code != http.StatusCreated {
			t.Errorf("confirm %s: expected 201, got %d: %s", name, rr.Code, rr.Body.String())
			continue
		}
		var saved struct{ ID string }
		decodeJSON(t, rr, &saved)
		var linked bool
		if err := pool.QueryRow(context.Background(),
			`SELECT batch_id IS NOT NULL FROM pos_imports WHERE id = $1`, saved.ID).Scan(&linked); err != nil || linked {
			t.Errorf("confirm %s: import linked to a batch = %v (err %v); want unlinked", name, linked, err)
		}
	}

	ar := callWithID(t, h.Audit, authCtx, http.MethodGet, batchID, nil)
	if ar.Code != http.StatusOK {
		t.Fatalf("audit: expected 200, got %d: %s", ar.Code, ar.Body.String())
	}
	var audit struct {
		EditedCount int  `json:"edited_count"`
		DateChanged bool `json:"date_changed"`
		Rows        []struct {
			Section       string `json:"section"`
			Label         string `json:"label"`
			FileAmount    int64  `json:"file_amount"`
			CommissionCut int64  `json:"commission_cut"`
			Saved         int64  `json:"saved"`
			Diff          int64  `json:"diff"`
			Edited        bool   `json:"edited"`
		} `json:"rows"`
		Commissions []struct {
			PaymentLabel string  `json:"payment_label"`
			RealAmount   int64   `json:"real_amount"`
			Commission   int64   `json:"commission"`
			Percent      float64 `json:"percent"`
		} `json:"commissions"`
		Imports []struct{ ID string } `json:"imports"`
	}
	decodeJSON(t, ar, &audit)

	if audit.EditedCount != 2 || audit.DateChanged {
		t.Errorf("edited_count = %d, date_changed = %v; want 2, false", audit.EditedCount, audit.DateChanged)
	}
	want := map[string]struct {
		cut, diff int64
		edited    bool
	}{
		"revenue/Food":  {60000, 0, false},
		"revenue/Drink": {0, -10000, true},
		"cash/Cash":     {0, -10000, true},
		"cash/GoFood":   {60000, 0, false},
	}
	if len(audit.Rows) != len(want) {
		t.Fatalf("rows = %d, want %d: %+v", len(audit.Rows), len(want), audit.Rows)
	}
	for _, r := range audit.Rows {
		w, ok := want[r.Section+"/"+r.Label]
		if !ok {
			t.Errorf("unexpected row %s/%s", r.Section, r.Label)
			continue
		}
		if r.CommissionCut != w.cut || r.Diff != w.diff || r.Edited != w.edited {
			t.Errorf("%s/%s: cut=%d diff=%d edited=%v; want cut=%d diff=%d edited=%v",
				r.Section, r.Label, r.CommissionCut, r.Diff, r.Edited, w.cut, w.diff, w.edited)
		}
	}
	if len(audit.Commissions) != 1 || audit.Commissions[0].Commission != 60000 ||
		audit.Commissions[0].RealAmount != 240000 || audit.Commissions[0].Percent != 20 {
		t.Errorf("commissions = %+v; want GoFood 240.000 received, 60.000 (20%%)", audit.Commissions)
	}
	if len(audit.Imports) != 1 {
		t.Errorf("imports in batch = %d, want 1", len(audit.Imports))
	}
}
