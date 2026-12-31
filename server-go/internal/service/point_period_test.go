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

func ymd(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

// The points period is the payroll period: cut-off C → C+1 of M-1 to C of M.
func TestPointPeriod(t *testing.T) {
	cases := []struct {
		day       string
		cutoff    int
		label     string
		from, end string // end inclusive
	}{
		{"2026-12-25", 25, "2026-12-01", "2026-11-26", "2026-12-25"},
		{"2026-12-26", 25, "2027-01-01", "2026-12-26", "2027-01-25"},
		{"2026-12-31", 25, "2027-01-01", "2026-12-26", "2027-01-25"},
		{"2026-11-26", 25, "2026-12-01", "2026-11-26", "2026-12-25"},
		{"2026-12-01", 25, "2026-12-01", "2026-11-26", "2026-12-25"}, // a label is inside its own period
		{"2026-12-31", 0, "2026-12-01", "2026-12-01", "2026-12-31"},  // 0 = calendar month
	}
	for _, c := range cases {
		label, from, to := service.PointPeriod(ymd(c.day), c.cutoff)
		if label != ymd(c.label) || from != ymd(c.from) || to.AddDate(0, 0, -1) != ymd(c.end) {
			t.Errorf("%s (cut-off %d): got %s %s→%s, want %s %s→%s", c.day, c.cutoff,
				label.Format("2006-01-02"), from.Format("2006-01-02"), to.AddDate(0, 0, -1).Format("2006-01-02"),
				c.label, c.from, c.end)
		}
		if f, e := service.PointPeriodRange(label, c.cutoff); f != from || e != to {
			t.Errorf("%s: PointPeriodRange(label) disagrees with PointPeriod", c.day)
		}
	}
}

// A violation after the cut-off counts towards next month's score, not this
// month's — the score payroll reads covers the same days as the pay cuts.
// Everything is rolled back.
func TestScoreFollowsCutoff(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)

	if _, err := tx.Exec(ctx, `UPDATE hr_policy_settings SET payroll_cutoff_day = 25 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	var branchID, positionID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM branches LIMIT 1`).Scan(&branchID); err != nil {
		t.Skipf("no branch: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM positions LIMIT 1`).Scan(&positionID); err != nil {
		t.Skipf("no position: %v", err)
	}
	var empID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'Uji Periode Poin', '2026-01-01', $2, $3) RETURNING id`,
		"TST-PP-"+uuid.NewString()[:8], positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	emp := pgtype.UUID{Bytes: empID, Valid: true}

	add := func(day string, points int32) {
		t.Helper()
		if _, err := q.InsertManualViolation(ctx, &db.InsertManualViolationParams{
			EmployeeID: emp, Date: pgtype.Date{Time: ymd(day), Valid: true}, Points: points,
		}); err != nil {
			t.Fatal(err)
		}
		if err := service.RecomputeScore(ctx, q, emp, ymd(day)); err != nil {
			t.Fatal(err)
		}
	}
	score := func(label string) int32 {
		t.Helper()
		s, err := q.GetPerformanceScore(ctx, &db.GetPerformanceScoreParams{EmployeeID: emp, PeriodMonth: pgtype.Date{Time: ymd(label), Valid: true}})
		if err != nil {
			return 100
		}
		return s.Score
	}

	add("2026-10-26", 5) // first day of the November period
	add("2026-11-25", 7) // last day of the November period
	add("2026-11-28", 9) // December period

	if got := score("2026-10-01"); got != 100 {
		t.Errorf("October score = %d, want 100 (26 Oct belongs to November)", got)
	}
	if got := score("2026-11-01"); got != 88 {
		t.Errorf("November score = %d, want 88 (26 Oct + 25 Nov)", got)
	}
	if got := score("2026-12-01"); got != 91 {
		t.Errorf("December score = %d, want 91 (28 Nov)", got)
	}
	// Recomputing from the label gives the same figure.
	if err := service.RecomputeScore(ctx, q, emp, ymd("2026-11-01")); err != nil {
		t.Fatal(err)
	}
	if got := score("2026-11-01"); got != 88 {
		t.Errorf("November score after recompute from label = %d, want 88", got)
	}
	if got, err := service.CurrentMonthScore(ctx, q, emp, ymd("2026-11-30")); err != nil || got != 91 {
		t.Errorf("running score on 30 Nov = %d (%v), want 91 (December period)", got, err)
	}
}
