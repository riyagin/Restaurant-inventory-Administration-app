package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/service"
	"inventory-app/server-go/internal/testutil"
)

// Probation daily pay against the real schema, inside a rolled-back transaction:
// the trigger keeps probation_end_date, payroll's window follows it (and runs
// to the period end while still on probation), a payment posts a balanced
// entry and its cancellation reverses it, and both list queries scan.
func TestProbationDailyPayAgainstDB(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) // nothing here is ever committed
	q := db.New(tx)

	var branchID, positionID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM branches LIMIT 1`).Scan(&branchID); err != nil {
		t.Skipf("no branch: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM positions LIMIT 1`).Scan(&positionID); err != nil {
		t.Skipf("no position: %v", err)
	}
	var empID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id, employment_type, contract_end_date)
		VALUES ($1, 'Uji Percobaan', '2026-11-10', $2, $3, 'probation', '2026-12-10') RETURNING id`,
		"TST-PROB-"+uuid.NewString()[:8], positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	emp := pgtype.UUID{Bytes: empID, Valid: true}
	start, end := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

	// Still on probation: the whole period is daily-paid, even past the scheduled end.
	w, err := service.ProbationWindowForPeriod(ctx, q, emp, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Full() {
		t.Errorf("still on probation: want full window, got %+v", w)
	}

	// Made tetap from 11 Dec: probation was 26 Nov–10 Dec = 15 days of the period.
	if err := q.TransitionEmployeeToPermanent(ctx, &db.TransitionEmployeeToPermanentParams{ID: emp}); err != nil {
		t.Fatal(err)
	}
	if err := q.ClampProbationEnd(ctx, &db.ClampProbationEndParams{
		ID: emp, LastDay: pgtype.Date{Time: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	w, err = service.ProbationWindowForPeriod(ctx, q, emp, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if w.ProbationDays != 15 || w.PaidFrom.Format("2006-01-02") != "2026-12-11" {
		t.Errorf("after transition: got %+v", w)
	}
	if got := service.ProratedBaseSalary(3_000_000, w); got != 1_500_000 {
		t.Errorf("prorated base: got %d", got)
	}

	// A payment and its cancellation.
	p, err := q.CreateProbationPayment(ctx, &db.CreateProbationPaymentParams{
		EmployeeID: emp, BranchID: pgtype.UUID{Bytes: branchID, Valid: true},
		PayDate: pgtype.Date{Time: time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC), Valid: true},
		Amount:  100_000, DailyRate: 100_000,
	})
	if err != nil {
		t.Fatalf("payment: %v", err)
	}
	entry, err := service.PostProbationPayment(ctx, q, p, "Uji Percobaan", "", uuid.Nil)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	p.JournalEntryID = pgtype.UUID{Bytes: entry, Valid: true}
	if _, err := service.ReverseProbationPayment(ctx, q, p, "Uji Percobaan", "", uuid.Nil); err != nil {
		t.Fatalf("reverse: %v", err)
	}
	var net, n int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(l.amount), 0), COUNT(*) FROM journal_lines l
		JOIN journal_entries e ON e.id = l.entry_id
		WHERE e.source_type = $1 AND e.source_id = $2`, service.SourceProbationPay, p.ID).Scan(&net, &n); err != nil {
		t.Fatal(err)
	}
	if n != 4 || net != 0 {
		t.Errorf("journal: %d lines, net %d; want 4 lines netting to 0", n, net)
	}

	// The second payment of the same day is refused by the partial unique index.
	if _, err := q.CreateProbationPayment(ctx, &db.CreateProbationPaymentParams{
		EmployeeID: emp, BranchID: pgtype.UUID{Bytes: branchID, Valid: true},
		PayDate: p.PayDate, Amount: 1,
	}); err == nil {
		t.Error("duplicate payment for the same day was accepted")
	}
}

func TestProbationListQueriesScan(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx := context.Background()
	q := db.New(pool)
	today := pgtype.Date{Time: service.TodayWIB(), Valid: true}
	if _, err := q.ListProbationTracking(ctx, &db.ListProbationTrackingParams{Today: today}); err != nil {
		t.Fatalf("tracking: %v", err)
	}
	if _, err := q.ListProbationEndedRecently(ctx, today); err != nil {
		t.Fatalf("ended: %v", err)
	}
	if _, err := q.ListProbationPayments(ctx, &db.ListProbationPaymentsParams{IncludeCancelled: true}); err != nil {
		t.Fatalf("payments: %v", err)
	}
}
