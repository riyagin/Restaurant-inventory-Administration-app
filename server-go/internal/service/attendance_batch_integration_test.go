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

// A fingerprint-import branch: days with no file yet are neither marked Alpa
// nor penalised; switching an existing branch over removes the nightly Alpa
// already written; an import judges the days it covers. Everything is rolled back.
func TestBatchBranchAttendance(t *testing.T) {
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
	// An absence always costs points here, so a missed Alpa would show.
	if _, err := tx.Exec(ctx, `UPDATE hr_settings SET absence_grace_days = 0 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO performance_policies (id, name, rule_type, points, is_active)
		SELECT gen_random_uuid(), 'Uji Alpa', 'absent_no_leave', 10, true
		WHERE NOT EXISTS (SELECT 1 FROM performance_policies WHERE rule_type = 'absent_no_leave' AND is_active)`); err != nil {
		t.Fatal(err)
	}
	var empID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'Uji Sidik Jari Berkala', '2026-01-01', $2, $3) RETURNING id`,
		"TST-FPB-"+uuid.NewString()[:8], positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	emp := pgtype.UUID{Bytes: empID, Valid: true}
	branch := pgtype.UUID{Bytes: branchID, Valid: true}

	// A past day no branch was closed (a fresh branch has only company-wide
	// closures; a public holiday is an ordinary work day).
	day := service.TodayWIB().AddDate(0, 0, -3)
	for i := 0; i < 30; i++ {
		closed, err := q.ListClosedBranchesOnDate(ctx, pgtype.Date{Time: day, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(closed) == 0 {
			break
		}
		day = day.AddDate(0, 0, -1)
	}
	pgDay := pgtype.Date{Time: day, Valid: true}

	status := func() string {
		t.Helper()
		rec, err := q.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{EmployeeID: emp, Date: pgDay})
		if err != nil {
			return "none"
		}
		return rec.Status
	}
	points := func() int {
		t.Helper()
		var n int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(points),0) FROM performance_violations WHERE employee_id = $1 AND date = $2`, empID, day).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	nightly := func() {
		t.Helper()
		if _, err := service.ReconcileAbsent(ctx, q, day); err != nil {
			t.Fatal(err)
		}
		if err := service.EvaluateDay(ctx, q, day); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Live branch (today's behaviour): the nightly job marks Alpa and penalises.
	if err := q.SetBranchAttendanceMode(ctx, &db.SetBranchAttendanceModeParams{ID: branch, AttendanceMode: "live"}); err != nil {
		t.Fatal(err)
	}
	nightly()
	if status() != "absent" || points() == 0 {
		t.Fatalf("live branch: status %s, points %d — want absent with a penalty", status(), points())
	}

	// 2. Switch the branch to batch with no import yet and re-evaluate (what the
	// settings endpoint does): the nightly Alpa and its penalty are gone.
	if err := q.SetBranchAttendanceMode(ctx, &db.SetBranchAttendanceModeParams{ID: branch, AttendanceMode: "batch"}); err != nil {
		t.Fatal(err)
	}
	if err := service.ReevaluateRange(ctx, q, day, day); err != nil {
		t.Fatal(err)
	}
	if status() != "none" || points() != 0 {
		t.Fatalf("after switching to batch: status %s, points %d — want no record, no penalty", status(), points())
	}

	// 3. Further nightly runs leave the pending day alone.
	nightly()
	if status() != "none" || points() != 0 {
		t.Fatalf("pending day after nightly: status %s, points %d", status(), points())
	}

	// 4. The import brings a punch for the day: present, no penalty, and the
	// branch is now judged through that day.
	sched := service.DefaultSchedule()
	at := time.Date(day.Year(), day.Month(), day.Day(), 8, 0, 0, 0, service.WIB)
	logged, sched, err := service.LogPunch(ctx, q, emp, service.Punch{At: at, Source: "fingerprint"}, sched, pgtype.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	out := time.Date(day.Year(), day.Month(), day.Day(), 17, 0, 0, 0, service.WIB)
	if _, _, err := service.LogPunch(ctx, q, emp, service.Punch{At: out, Source: "fingerprint"}, service.DefaultSchedule(), pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.RebuildDay(ctx, q, emp, logged, sched, service.RebuildOptions{}); err != nil {
		t.Fatal(err)
	}
	through, err := service.ApplyBatchImport(ctx, q, branch, logged, logged)
	if err != nil {
		t.Fatal(err)
	}
	if !through.Equal(day) {
		t.Fatalf("data through = %s, want %s", through.Format("2006-01-02"), day.Format("2006-01-02"))
	}
	if status() != "present" || points() != 0 {
		var rules string
		_ = tx.QueryRow(ctx, `SELECT string_agg(p.rule_type, ',') FROM performance_violations v JOIN performance_policies p ON p.id = v.policy_id WHERE v.employee_id = $1`, empID).Scan(&rules)
		t.Fatalf("after import: status %s, points %d (%s) — want present, no penalty", status(), points(), rules)
	}

	// 5. A covered day with no punch in the file is a real Alpa again.
	if _, err := tx.Exec(ctx, `DELETE FROM attendance_punches WHERE employee_id = $1`, empID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM performance_violations WHERE employee_id = $1`, empID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM attendance_records WHERE employee_id = $1`, empID); err != nil {
		t.Fatal(err)
	}
	nightly()
	if status() != "absent" || points() == 0 {
		t.Fatalf("covered day without punch: status %s, points %d — want absent with a penalty", status(), points())
	}
}
