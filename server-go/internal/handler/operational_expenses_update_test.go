package handler_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/handler"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/testutil"
)

// TestOperationalExpenseUpdate: a monthly bill moved to another category and
// amount is reversed on its old date and reposted, so the old account nets to
// zero and the new one carries the new figure; a text-only edit posts nothing;
// a cancelled row refuses edits.
func TestOperationalExpenseUpdate(t *testing.T) {
	pool := testutil.OpenDB(t)
	f := setupAnnualRentFixture(t, pool)
	userID := createTestUser(t, pool)
	ctx := context.Background()
	h := handler.NewOperationalExpensesHandler(pool, db.New(pool))
	authCtx := middleware.ContextWithClaims(ctx, testClaims(userID))
	balance := func(id uuid.UUID) int64 { return getBalance(t, pool, id) }

	today := time.Now().Format("2006-01-02")
	rr := postJSON(t, h.Create, authCtx, map[string]any{
		"date": today, "period_month": today[:7],
		"category_id": f.listrikCategoryID.String(), "credit_account_id": f.cashAccountID.String(),
		"amount": 500_000,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	decodeJSON(t, rr, &created)

	entries := func() int {
		var n int
		pool.QueryRow(ctx, `SELECT COUNT(*) FROM journal_entries WHERE source_id = $1`, created.ID).Scan(&n)
		return n
	}

	// Text only: no ledger movement.
	rr = callWithID(t, h.Update, authCtx, http.MethodPut, created.ID, map[string]any{
		"date": today, "period_month": today[:7],
		"category_id": f.listrikCategoryID.String(), "credit_account_id": f.cashAccountID.String(),
		"amount": 500_000, "reference": "PLN-123", "notes": "meteran depan",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("text edit: %d %s", rr.Code, rr.Body.String())
	}
	if n := entries(); n != 1 {
		t.Errorf("entries after text edit = %d, want 1", n)
	}

	// Money edit: category and amount change.
	rr = callWithID(t, h.Update, authCtx, http.MethodPut, created.ID, map[string]any{
		"date": today, "period_month": today[:7],
		"category_id": f.sewaCategoryID.String(), "credit_account_id": f.cashAccountID.String(),
		"amount": 750_000, "reference": "PLN-123",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("money edit: %d %s", rr.Code, rr.Body.String())
	}
	if n := entries(); n != 3 {
		t.Errorf("entries after money edit = %d, want 3 (original, reversal, repost)", n)
	}
	var listrikAcct uuid.UUID
	pool.QueryRow(ctx, `SELECT account_id FROM operational_expense_categories WHERE id = $1`, f.listrikCategoryID).Scan(&listrikAcct)
	if got := balance(listrikAcct); got != 0 {
		t.Errorf("listrik = %d, want 0 after moving the bill away", got)
	}
	if got := balance(f.sewaAccountID); got != 750_000 {
		t.Errorf("sewa = %d, want 750 000", got)
	}
	if got := balance(f.cashAccountID); got != -750_000 {
		t.Errorf("cash = %d, want -750 000", got)
	}
	var amount int64
	var catID string
	pool.QueryRow(ctx, `SELECT amount, category_id::text FROM operational_expenses WHERE id = $1`, created.ID).Scan(&amount, &catID)
	if amount != 750_000 || catID != f.sewaCategoryID.String() {
		t.Errorf("row = %d / %s, want 750000 / sewa", amount, catID)
	}

	// Cancelled rows are frozen.
	if rr := callWithID(t, h.Cancel, authCtx, http.MethodPost, created.ID, map[string]any{"reason": "uji"}); rr.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rr.Code, rr.Body.String())
	}
	rr = callWithID(t, h.Update, authCtx, http.MethodPut, created.ID, map[string]any{
		"date": today, "period_month": today[:7],
		"category_id": f.sewaCategoryID.String(), "credit_account_id": f.cashAccountID.String(), "amount": 1,
	})
	if rr.Code != http.StatusConflict {
		t.Errorf("edit cancelled: expected 409, got %d", rr.Code)
	}
	if got := balance(f.sewaAccountID); got != 0 {
		t.Errorf("sewa after cancel = %d, want 0", got)
	}
}
