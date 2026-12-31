package service_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/service"
	"inventory-app/server-go/internal/testutil"
)

// Overtime reaching a generated, reviewed payroll line, against real rows in
// a rolled-back transaction. The line was generated with 4 approved hours and
// the reviewer added 2 (6 paid). Then:
//
//	a 3 h request is approved      → 9 h (7 approved + the reviewer's 2), unreviewed
//	the multiplier goes 2× → 3×    → same hours, re-priced
//	a closed period's line         → never touched
func TestResyncOvertimeOnOpenLines(t *testing.T) {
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
	var empID, wsID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id, overtime_multiplier)
		VALUES ($1, 'Uji Lembur', '2026-01-01', $2, $3, 2) RETURNING id`,
		"TST-OT-"+uuid.NewString()[:8], positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO wage_structures (employee_id, base_salary, working_days_per_month, daily_rate, effective_date)
		VALUES ($1, 2600000, 26, 100000, '2026-01-01') RETURNING id`, empID).Scan(&wsID); err != nil {
		t.Fatalf("wage structure: %v", err)
	}
	period := func(month, start, end, status string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO payroll_periods (period_month, start_date, end_date, status)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (period_month) DO UPDATE SET start_date = $2, end_date = $3, status = $4
			RETURNING id`, month, start, end, status).Scan(&id); err != nil {
			t.Fatalf("period %s: %v", month, err)
		}
		return id
	}
	openP := period("2031-03-01", "2031-02-26", "2031-03-25", "open")
	closedP := period("2031-02-01", "2031-01-26", "2031-02-25", "closed")

	// gross = base 2.6M + 6 h × 10.000 × 2 = 2.720.000; net = gross − 50.000 kasbon.
	line := func(periodID uuid.UUID) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO payroll_lines (payroll_period_id, employee_id, wage_structure_id, base_salary, daily_rate,
			    overtime_hours, overtime_request_hours, overtime_hourly_rate, overtime_hourly_amount,
			    kasbon_deduction, gross_pay, net_pay, reviewed)
			VALUES ($1, $2, $3, 2600000, 100000, 6, 4, 10000, 120000, 50000, 2720000, 2670000, true)
			RETURNING id`, periodID, empID, wsID).Scan(&id); err != nil {
			t.Fatalf("line: %v", err)
		}
		return id
	}
	openLine, closedLine := line(openP), line(closedP)
	request := func(date string, hours float64, status string) {
		t.Helper()
		if _, err := tx.Exec(ctx, `INSERT INTO overtime_requests (employee_id, date, hours, status) VALUES ($1, $2, $3, $4)`,
			empID, date, hours, status); err != nil {
			t.Fatalf("request %s: %v", date, err)
		}
	}
	request("2031-03-02", 4, "approved") // already on the line when generated
	request("2031-03-10", 3, "approved") // approved after generation
	request("2031-03-11", 5, "pending")  // not paid
	request("2031-02-10", 8, "approved") // closed period: must not move

	type state struct {
		hours, synced float64
		hourly, gross int64
		net           int64
		reviewed      bool
	}
	read := func(id uuid.UUID) state {
		t.Helper()
		var s state
		if err := tx.QueryRow(ctx, `
			SELECT overtime_hours::float8, overtime_request_hours::float8, overtime_hourly_amount, gross_pay, net_pay, reviewed
			FROM payroll_lines WHERE id = $1`, id).Scan(&s.hours, &s.synced, &s.hourly, &s.gross, &s.net, &s.reviewed); err != nil {
			t.Fatal(err)
		}
		return s
	}
	emp := pgtype.UUID{Bytes: empID, Valid: true}

	n, err := service.ResyncOvertimeOnOpenLines(ctx, q, emp)
	if err != nil {
		t.Fatal(err)
	}
	got := read(openLine)
	want := state{hours: 9, synced: 7, hourly: 180000, gross: 2780000, net: 2730000, reviewed: false}
	if n != 1 || got != want {
		t.Fatalf("after approval: %d lines, %+v, want 1, %+v", n, got, want)
	}

	// Nothing moved: a second sync changes nothing.
	if n, err := service.ResyncOvertimeOnOpenLines(ctx, q, emp); err != nil || n != 0 {
		t.Fatalf("idempotent resync: %d lines, err %v", n, err)
	}

	if _, err := tx.Exec(ctx, `UPDATE employees SET overtime_multiplier = 3 WHERE id = $1`, empID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ResyncOvertimeOnOpenLines(ctx, q, emp); err != nil {
		t.Fatal(err)
	}
	got = read(openLine)
	want = state{hours: 9, synced: 7, hourly: 270000, gross: 2870000, net: 2820000, reviewed: false}
	if got != want {
		t.Fatalf("after multiplier 3×: %+v, want %+v", got, want)
	}

	if c := read(closedLine); c.hours != 6 || c.hourly != 120000 || !c.reviewed {
		t.Fatalf("closed line moved: %+v", c)
	}

	// Regenerate keeps the reviewer's correction on top of today's approvals.
	l, err := q.GetPayrollLineByID(ctx, pgtype.UUID{Bytes: openLine, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	if k := service.KeptOvertimeFromLine(l); k.HoursCorrection != 2 || k.Hours(7) != 9 {
		t.Fatalf("kept overtime: %+v (hours %v), want correction 2 → 9", k, k.Hours(7))
	}
}
