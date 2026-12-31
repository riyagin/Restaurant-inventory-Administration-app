package service

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Hari tutup cabang (migration 107). Every day is a work day unless the
// employee is on leave or their branch is closed. A closure (branch_closures,
// branch NULL = every branch) is the only thing that excuses a day: the
// nightly reconciliation writes 'closed' instead of Alpa, and a leave over it
// costs nothing. Public holidays no longer excuse anyone; they only matter for
// pay (the holiday uang makan extra, hr_policy.go).

// ClosureSet is which branches are closed on one day.
type ClosureSet struct {
	all      bool
	branches map[[16]byte]bool
}

// Closed reports whether branchID is closed that day.
func (c ClosureSet) Closed(branchID pgtype.UUID) bool {
	if c.all {
		return true
	}
	return branchID.Valid && c.branches[branchID.Bytes]
}

// Any reports whether any branch is closed that day.
func (c ClosureSet) Any() bool { return c.all || len(c.branches) > 0 }

// LoadClosuresOnDate reads the closures of one day.
func LoadClosuresOnDate(ctx context.Context, q *db.Queries, date time.Time) (ClosureSet, error) {
	rows, err := q.ListClosedBranchesOnDate(ctx, pgtype.Date{Time: dateOnlyUTC(date), Valid: true})
	if err != nil {
		return ClosureSet{}, err
	}
	set := ClosureSet{branches: map[[16]byte]bool{}}
	for _, b := range rows {
		if !b.Valid {
			set.all = true
			continue
		}
		set.branches[b.Bytes] = true
	}
	return set, nil
}

// ClosedDaySetInRange returns the days in [start, end] the branch is closed,
// keyed "YYYY-MM-DD" — the days a leave request skips (they cost nothing).
func ClosedDaySetInRange(ctx context.Context, qtx *db.Queries, branchID pgtype.UUID, start, end time.Time) (map[string]bool, error) {
	rows, err := qtx.ListClosedDatesForBranch(ctx, &db.ListClosedDatesForBranchParams{
		FromDate: pgtype.Date{Time: dateOnlyUTC(start), Valid: true},
		ToDate:   pgtype.Date{Time: dateOnlyUTC(end), Valid: true},
		BranchID: branchID,
	})
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, d := range rows {
		if d.Valid {
			set[d.Time.Format("2006-01-02")] = true
		}
	}
	return set, nil
}

// syncClosuresOnDate brings the day's stored records in line with its
// closures before reconciliation: 'closed' rows of a branch no longer closed
// are removed (reconciliation then marks them Alpa), and automatic Alpa rows of
// a closed branch become 'closed'.
func syncClosuresOnDate(ctx context.Context, q *db.Queries, date time.Time) error {
	pgDate := pgtype.Date{Time: dateOnlyUTC(date), Valid: true}
	if _, err := q.DeleteStaleClosedRecords(ctx, pgDate); err != nil {
		return err
	}
	_, err := q.MarkClosedAbsences(ctx, pgDate)
	return err
}

// ApplyClosureChange re-judges a day whose closures changed. A day before today
// is re-evaluated with its whole points period (records synced, Alpa written or
// lifted, violations and scores recounted); today and later need nothing now —
// the nightly reconciliation reads the closure when the day is over, and the
// roster reads it live.
func ApplyClosureChange(ctx context.Context, qtx *db.Queries, date time.Time) error {
	date = dateOnlyUTC(date)
	yesterday := TodayWIB().AddDate(0, 0, -1)
	if date.After(yesterday) {
		return nil
	}
	cutoff, err := LeaveCutoffDay(ctx, qtx)
	if err != nil {
		return err
	}
	_, from, to := PointPeriod(date, cutoff)
	to = to.AddDate(0, 0, -1)
	if to.After(yesterday) {
		to = yesterday
	}
	return ReevaluateRange(ctx, qtx, from, to)
}
