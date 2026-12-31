package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/service"
	"inventory-app/server-go/internal/testutil"
)

// kasbonFixture creates an employee with one processed kasbon whose
// installments are amounts[i] due month+i, inside the rolled-back tx.
func kasbonFixture(t *testing.T, ctx context.Context, tx pgx.Tx, first time.Time, amounts ...int64) (pgtype.UUID, uuid.UUID) {
	t.Helper()
	var branchID, positionID, accountID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM branches LIMIT 1`).Scan(&branchID); err != nil {
		t.Skipf("no branch: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM positions LIMIT 1`).Scan(&positionID); err != nil {
		t.Skipf("no position: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM accounts WHERE account_type = 'asset' LIMIT 1`).Scan(&accountID); err != nil {
		t.Skipf("no account: %v", err)
	}
	var empID, kasbonID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'Uji Kasbon', '2026-01-01', $2, $3) RETURNING id`,
		"TST-KSB-"+uuid.NewString()[:8], positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	var total int64
	for _, a := range amounts {
		total += a
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO kasbons (kasbon_number, employee_id, amount, details, sending_method, fund_source_account_id, resolution_month, status)
		VALUES ($1, $2, $3, 'uji', 'tunai', $4, $5, 'processed') RETURNING id`,
		"TST-KSB-"+uuid.NewString()[:8], empID, total, accountID, first).Scan(&kasbonID); err != nil {
		t.Fatalf("kasbon: %v", err)
	}
	for i, a := range amounts {
		if _, err := tx.Exec(ctx, `INSERT INTO kasbon_installments (kasbon_id, due_month, amount) VALUES ($1, $2, $3)`,
			kasbonID, first.AddDate(0, i, 0), a); err != nil {
			t.Fatalf("installment: %v", err)
		}
	}
	return pgtype.UUID{Bytes: empID, Valid: true}, kasbonID
}

type instRow struct {
	month  string
	amount int64
	status string
}

func installments(t *testing.T, ctx context.Context, tx pgx.Tx, kasbonID uuid.UUID) []instRow {
	t.Helper()
	rows, err := tx.Query(ctx, `SELECT to_char(due_month, 'YYYY-MM'), amount, status FROM kasbon_installments WHERE kasbon_id = $1 ORDER BY due_month`, kasbonID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []instRow
	for rows.Next() {
		var r instRow
		if err := rows.Scan(&r.month, &r.amount, &r.status); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func sameRows(a, b []instRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSettleKasbonForLine(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	dec := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	line := pgtype.UUID{Bytes: uuid.New(), Valid: true}

	// Cut lower than due: the rest moves to next month.
	emp, k := kasbonFixture(t, ctx, tx, dec, 500_000, 500_000)
	if err := service.SettleKasbonForLine(ctx, q, emp, line, dec, 200_000); err != nil {
		t.Fatal(err)
	}
	want := []instRow{{"2026-12", 200_000, "deducted"}, {"2027-01", 800_000, "pending"}}
	if got := installments(t, ctx, tx, k); !sameRows(got, want) {
		t.Fatalf("partial: got %+v, want %+v", got, want)
	}
	// Nothing cut the next month: the whole installment moves on.
	jan := dec.AddDate(0, 1, 0)
	if err := service.SettleKasbonForLine(ctx, q, emp, line, jan, 0); err != nil {
		t.Fatal(err)
	}
	want = []instRow{{"2026-12", 200_000, "deducted"}, {"2027-02", 800_000, "pending"}}
	if got := installments(t, ctx, tx, k); !sameRows(got, want) {
		t.Fatalf("zero: got %+v, want %+v", got, want)
	}

	// Cut larger than due: future installments repaid early.
	emp2, k2 := kasbonFixture(t, ctx, tx, dec, 300_000, 300_000, 300_000)
	if err := service.SettleKasbonForLine(ctx, q, emp2, line, dec, 450_000); err != nil {
		t.Fatal(err)
	}
	want = []instRow{{"2026-12", 450_000, "deducted"}, {"2027-01", 150_000, "pending"}, {"2027-02", 300_000, "pending"}}
	if got := installments(t, ctx, tx, k2); !sameRows(got, want) {
		t.Fatalf("over: got %+v, want %+v", got, want)
	}
	// Paying off the rest resolves the kasbon.
	if err := service.SettleKasbonForLine(ctx, q, emp2, line, jan, 450_000); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM kasbons WHERE id = $1`, k2).Scan(&status); err != nil || status != "resolved" {
		t.Fatalf("kasbon status = %q (%v), want resolved", status, err)
	}
}
