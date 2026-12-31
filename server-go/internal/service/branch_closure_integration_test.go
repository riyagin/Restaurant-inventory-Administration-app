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

// A public holiday is a normal work day (no punch → Alpa); a closed branch is
// what excuses a day: reconciliation writes 'closed', an Alpa already written
// becomes 'closed' with no violation, leave over it costs nothing, and
// reopening the day brings the Alpa back. Everything is rolled back.
func TestBranchClosures(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)

	var branchID, positionID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM branches LIMIT 1`).Scan(&branchID); err != nil {
		t.Skipf("no branch: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM positions LIMIT 1`).Scan(&positionID); err != nil {
		t.Skipf("no position: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE hr_settings SET absence_grace_days = 0 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO performance_policies (id, name, rule_type, points, is_active)
		SELECT gen_random_uuid(), 'Uji Alpa', 'absent_no_leave', 10, true
		WHERE NOT EXISTS (SELECT 1 FROM performance_policies WHERE rule_type = 'absent_no_leave' AND is_active)`); err != nil {
		t.Fatal(err)
	}
	// A live branch, so the day is judged.
	if _, err := tx.Exec(ctx, `UPDATE branches SET attendance_mode = 'live' WHERE id = $1`, branchID); err != nil {
		t.Fatal(err)
	}
	var empID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'Uji Hari Tutup', '2026-01-01', $2, $3) RETURNING id`,
		"TST-CLS-"+uuid.NewString()[:8], positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	emp := pgtype.UUID{Bytes: empID, Valid: true}
	branch := pgtype.UUID{Bytes: branchID, Valid: true}

	day := service.TodayWIB().AddDate(0, 0, -3)
	pgDay := pgtype.Date{Time: day, Valid: true}
	// Start from a day nobody closed, and make it a public holiday.
	if _, err := tx.Exec(ctx, `DELETE FROM branch_closures WHERE date = $1`, pgDay); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO public_holidays (date, name) VALUES ($1, 'Uji Libur') ON CONFLICT (date) DO NOTHING`, pgDay); err != nil {
		t.Fatal(err)
	}

	status := func() string {
		t.Helper()
		rec, err := q.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{EmployeeID: emp, Date: pgDay})
		if err != nil {
			return "none"
		}
		return rec.Status
	}
	violations := func() int {
		t.Helper()
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM performance_violations WHERE employee_id = $1 AND date = $2 AND source = 'auto'`, empID, pgDay).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Holiday, no punch: Alpa like any other day.
	if _, err := service.ReconcileAbsent(ctx, q, day); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "absent" {
		t.Fatalf("holiday without punch = %s, want absent", got)
	}

	// The branch is closed after the fact: the Alpa becomes 'closed', unscored.
	if _, err := q.CreateBranchClosure(ctx, &db.CreateBranchClosureParams{BranchID: branch, Date: pgDay, Reason: "uji"}); err != nil {
		t.Fatal(err)
	}
	if err := service.ApplyClosureChange(ctx, q, day); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "closed" {
		t.Fatalf("closed branch = %s, want closed", got)
	}
	if n := violations(); n != 0 {
		t.Fatalf("closed day carries %d violations, want 0", n)
	}
	// Leave over a closed day costs nothing; the day after is a work day.
	if n, err := service.ComputeLeaveDayCount(ctx, q, branch, day, day.AddDate(0, 0, 1)); err != nil || n != 1 {
		t.Fatalf("leave day count over closed+open day = %d (%v), want 1", n, err)
	}

	// Reopened: the day is Alpa again.
	closures, err := q.ListBranchClosuresInRange(ctx, &db.ListBranchClosuresInRangeParams{FromDate: pgDay, ToDate: pgDay})
	if err != nil || len(closures) != 1 {
		t.Fatalf("closures = %d (%v), want 1", len(closures), err)
	}
	if err := q.DeleteBranchClosure(ctx, closures[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := service.ApplyClosureChange(ctx, q, day); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "absent" {
		t.Fatalf("reopened day = %s, want absent", got)
	}
	if n := violations(); n == 0 {
		t.Fatal("reopened Alpa should be scored again")
	}

	// A company-wide closure (no branch) covers this branch too.
	if _, err := q.CreateBranchClosure(ctx, &db.CreateBranchClosureParams{Date: pgDay, Reason: "uji semua"}); err != nil {
		t.Fatal(err)
	}
	if err := service.ApplyClosureChange(ctx, q, day); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "closed" {
		t.Fatalf("company-wide closure = %s, want closed", got)
	}
}
