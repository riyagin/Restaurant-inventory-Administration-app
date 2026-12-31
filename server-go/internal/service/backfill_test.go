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

func TestBackfillKind(t *testing.T) {
	today := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	join := time.Date(2026, 9, 5, 0, 0, 0, 0, time.UTC)
	day := time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		st      service.BackfillDayState
		date    time.Time
		closed  bool
		want    string
	}{
		{"today is not history", service.BackfillDayState{}, today, false, service.BackfillFuture},
		{"before join", service.BackfillDayState{Exists: true, Status: "absent"}, join.AddDate(0, 0, -1), false, service.BackfillBeforeJoin},
		{"branch closed, no record", service.BackfillDayState{}, day, true, service.BackfillClosed},
		{"closed record", service.BackfillDayState{Exists: true, Status: "closed"}, day, false, service.BackfillClosed},
		{"no record", service.BackfillDayState{}, day, false, service.BackfillEmpty},
		{"punch wins over backfill", service.BackfillDayState{Exists: true, Status: "present", IsBackfill: true, HasPunch: true}, day, false, service.BackfillPunch},
		{"leave", service.BackfillDayState{Exists: true, Status: "leave"}, day, false, service.BackfillLeave},
		{"backfilled present", service.BackfillDayState{Exists: true, Status: "present", IsBackfill: true}, day, false, service.BackfillPresentSet},
		{"backfilled absent", service.BackfillDayState{Exists: true, Status: "absent", IsBackfill: true}, day, false, service.BackfillAbsentSet},
		{"reconciled Alpha", service.BackfillDayState{Exists: true, Status: "absent"}, day, false, service.BackfillAbsent},
		{"manual correction", service.BackfillDayState{Exists: true, Status: "present"}, day, false, service.BackfillManual},
	}
	for _, c := range cases {
		if got := service.BackfillKind(c.st, c.date, join, today, c.closed); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	for _, k := range []string{service.BackfillPunch, service.BackfillLeave, service.BackfillManual, service.BackfillFuture, service.BackfillBeforeJoin, service.BackfillClosed} {
		if service.BackfillEditable(k) {
			t.Errorf("%s must be locked", k)
		}
	}
}

// A month of reconciled Alpha (scores at 0) is backfilled as present: the
// absences before the join date disappear, the punch day is left alone, the
// score returns to 100, a later rebuild of the day keeps it clean, and a
// score override wins over the points. Everything is rolled back.
func TestBackfillMonth(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) // never committed: re-evaluation touches the whole month
	q := db.New(tx)

	var branchID, positionID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM branches LIMIT 1`).Scan(&branchID); err != nil {
		t.Skipf("no branch: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM positions LIMIT 1`).Scan(&positionID); err != nil {
		t.Skipf("no position: %v", err)
	}
	month := service.MonthStart(service.TodayWIB()).AddDate(0, -2, 0)
	join := month.AddDate(0, 0, 4) // the 5th
	last := month.AddDate(0, 1, -1)

	var empID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'Uji Data Historis', $2, $3, $4) RETURNING id`,
		"TST-BF-"+uuid.NewString()[:8], join, positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	emp := pgtype.UUID{Bytes: empID, Valid: true}

	// What the old reconcile left: Alpha every day, before the join date too.
	for d := month; !d.After(last); d = d.AddDate(0, 0, 1) {
		if _, err := tx.Exec(ctx, `INSERT INTO attendance_records (employee_id, date, status) VALUES ($1, $2, 'absent')
			ON CONFLICT DO NOTHING`, empID, d); err != nil {
			t.Fatal(err)
		}
	}
	// One real punch day: the 10th.
	punchDay := month.AddDate(0, 0, 9)
	if _, err := tx.Exec(ctx, `UPDATE attendance_records SET status = 'present', check_in = $3, check_in_source = 'manual'
		WHERE employee_id = $1 AND date = $2`, empID, punchDay, punchDay.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := service.EvaluateRange(ctx, q, month, last); err != nil {
		t.Fatal(err)
	}

	in := service.BackfillInput{Month: month.Format("2006-01")}
	for d := month; !d.After(last); d = d.AddDate(0, 0, 1) {
		in.Days = append(in.Days, service.BackfillDayChange{EmployeeID: empID.String(), Date: d.Format("2006-01-02"), Set: service.BackfillSetPresent})
	}
	res, err := service.RunBackfillTx(ctx, tx, q, in, pgtype.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	daysInMonth := last.Day()
	// 4 days before the join date and the punch day are skipped.
	if res.Present != daysInMonth-5 || len(res.Skipped) != 5 {
		t.Fatalf("present=%d skipped=%d (%+v), want %d / 5", res.Present, len(res.Skipped), res.Skipped, daysInMonth-5)
	}

	var beforeJoin int
	tx.QueryRow(ctx, `SELECT count(*) FROM attendance_records WHERE employee_id = $1 AND date < $2`, empID, join).Scan(&beforeJoin)
	if beforeJoin != 0 {
		t.Errorf("%d absences before the join date remain", beforeJoin)
	}
	var backfilled, noPunch int
	tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE is_backfill AND status = 'present'), count(*) FILTER (WHERE is_no_punch)
		FROM attendance_records WHERE employee_id = $1`, empID).Scan(&backfilled, &noPunch)
	if backfilled != daysInMonth-5 || noPunch != 0 {
		t.Errorf("backfilled=%d no_punch=%d, want %d / 0", backfilled, noPunch, daysInMonth-5)
	}
	var autoViolations int
	tx.QueryRow(ctx, `SELECT count(*) FROM performance_violations WHERE employee_id = $1 AND source = 'auto'
		AND date <> $2`, empID, punchDay).Scan(&autoViolations)
	if autoViolations != 0 {
		t.Errorf("%d automatic violations left on backfilled days", autoViolations)
	}

	// A rebuild of a backfilled day (e.g. a permit decided later) keeps it clean.
	day := month.AddDate(0, 0, 14)
	if err := service.RecomputeDay(ctx, q, emp, day); err != nil {
		t.Fatal(err)
	}
	var st string
	var np bool
	tx.QueryRow(ctx, `SELECT status, is_no_punch FROM attendance_records WHERE employee_id = $1 AND date = $2`, empID, day).Scan(&st, &np)
	if st != "present" || np {
		t.Errorf("after rebuild: status=%s no_punch=%v, want present / false", st, np)
	}

	// Override: the score is what the superuser set, and stays so on recompute.
	score := 85
	if _, err := service.RunBackfillTx(ctx, tx, q, service.BackfillInput{
		Month:     in.Month,
		Overrides: []service.BackfillOverrideChange{{EmployeeID: empID.String(), Score: &score, Note: "rapor kertas"}},
	}, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	if err := service.RecomputeScore(ctx, q, emp, month); err != nil {
		t.Fatal(err)
	}
	s, err := q.GetPerformanceScore(ctx, &db.GetPerformanceScoreParams{EmployeeID: emp, PeriodMonth: pgtype.Date{Time: month, Valid: true}})
	if err != nil || s.Score != 85 {
		t.Fatalf("score with override: %v %v, want 85", s, err)
	}
	// Removing it returns to the points.
	if _, err := service.RunBackfillTx(ctx, tx, q, service.BackfillInput{
		Month:     in.Month,
		Overrides: []service.BackfillOverrideChange{{EmployeeID: empID.String(), Score: nil}},
	}, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	// The month's score covers its points period (the payroll cut-off window).
	pFrom, pTo, err := service.PointPeriodRangeFor(ctx, q, month)
	if err != nil {
		t.Fatal(err)
	}
	var pts int
	tx.QueryRow(ctx, `SELECT COALESCE(SUM(points), 0) FROM performance_violations
		WHERE employee_id = $1 AND date >= $2 AND date < $3`, empID, pFrom, pTo).Scan(&pts)
	s, _ = q.GetPerformanceScore(ctx, &db.GetPerformanceScoreParams{EmployeeID: emp, PeriodMonth: pgtype.Date{Time: month, Valid: true}})
	if int(s.Score) != service.ComputeScore(pts) {
		t.Errorf("score without override: %d, want %d", s.Score, service.ComputeScore(pts))
	}

	// Clearing a backfilled day hands it back to the reconcile: Alpha again.
	if _, err := service.RunBackfillTx(ctx, tx, q, service.BackfillInput{Month: in.Month, Days: []service.BackfillDayChange{
		{EmployeeID: empID.String(), Date: day.Format("2006-01-02"), Set: service.BackfillSetClear},
	}}, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	var backfill bool
	tx.QueryRow(ctx, `SELECT status, is_backfill FROM attendance_records WHERE employee_id = $1 AND date = $2`, empID, day).Scan(&st, &backfill)
	if st != "absent" || backfill {
		t.Errorf("after clear: status=%s backfill=%v, want absent / false", st, backfill)
	}

	// Libur: a one-day leave request approved through ApproveLeave.
	var leaveTypeID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM leave_types WHERE is_active AND uses_quota LIMIT 1`).Scan(&leaveTypeID); err != nil {
		t.Logf("no active quota leave type: Libur not exercised")
	} else {
		leaveDay := month.AddDate(0, 0, 19)
		for leaveDay.Weekday() == time.Saturday || leaveDay.Weekday() == time.Sunday {
			leaveDay = leaveDay.AddDate(0, 0, 1)
		}
		r, err := service.RunBackfillTx(ctx, tx, q, service.BackfillInput{Month: in.Month, LeaveTypeID: leaveTypeID.String(),
			Days: []service.BackfillDayChange{{EmployeeID: empID.String(), Date: leaveDay.Format("2006-01-02"), Set: service.BackfillSetLeave}}},
			pgtype.UUID{})
		if err != nil {
			t.Fatal(err)
		}
		tx.QueryRow(ctx, `SELECT status FROM attendance_records WHERE employee_id = $1 AND date = $2`, empID, leaveDay).Scan(&st)
		if r.Leave != 1 || st != "leave" {
			t.Errorf("leave: recorded=%d status=%s skipped=%+v", r.Leave, st, r.Skipped)
		}
	}

	// Bad input is refused before anything is written.
	if _, err := service.RunBackfillTx(ctx, tx, q, service.BackfillInput{Month: in.Month, Days: []service.BackfillDayChange{
		{EmployeeID: empID.String(), Date: month.AddDate(0, 1, 0).Format("2006-01-02"), Set: service.BackfillSetPresent},
	}}, pgtype.UUID{}); err == nil {
		t.Error("a date outside the month was accepted")
	}
}
