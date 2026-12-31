package service

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Batch attendance (migration 102).
//
// Some branches have no kiosk: their attendance is a fingerprint file imported
// once a month. Judged nightly like a kiosk branch, every day before the import
// looks punch-less, so everyone is marked Alpa, penalised, and the branch's
// score sits at 0 until the file lands (and stays wrong if anything is missed).
//
// A branch in 'batch' mode therefore carries attendance_data_through: the date
// its punches are complete through, advanced by each import. A later day is
// *pending*: ReconcileAbsent does not mark it Alpa and evaluateRecord does not
// judge it. When the import advances the date, the newly covered days are
// reconciled and evaluated in one pass (ApplyBatchImport).

const (
	AttendanceModeLive  = "live"
	AttendanceModeBatch = "batch"
)

// BatchAttendance answers "has this employee's data for this day arrived yet?".
// Employees of live branches are absent from the map and never pending.
type BatchAttendance struct {
	through map[[16]byte]*time.Time // nil value = batch branch with no import yet
}

// LoadBatchAttendance reads every batch-branch employee with their branch's
// data-through date (one query).
func LoadBatchAttendance(ctx context.Context, q *db.Queries) (BatchAttendance, error) {
	rows, err := q.ListBatchAttendanceEmployees(ctx)
	if err != nil {
		return BatchAttendance{}, err
	}
	b := BatchAttendance{through: make(map[[16]byte]*time.Time, len(rows))}
	for _, r := range rows {
		if r.AttendanceDataThrough.Valid {
			t := dateOnly(r.AttendanceDataThrough.Time)
			b.through[r.EmployeeID.Bytes] = &t
		} else {
			b.through[r.EmployeeID.Bytes] = nil
		}
	}
	return b, nil
}

// Pending reports whether the employee's attendance for day has not been
// imported yet (batch branch, day after its data-through date).
func (b BatchAttendance) Pending(employeeID pgtype.UUID, day time.Time) bool {
	if b.through == nil {
		return false
	}
	through, isBatch := b.through[employeeID.Bytes]
	if !isBatch {
		return false
	}
	return BatchDayPending(through, day)
}

// BatchDayPending is the pure rule: with no import yet every day is pending,
// otherwise only days after the data-through date.
func BatchDayPending(through *time.Time, day time.Time) bool {
	if through == nil {
		return true
	}
	return dateOnly(day).After(dateOnly(*through))
}

// ApplyBatchImport advances a batch branch's data-through date to `through`
// (never backwards, never past yesterday) and re-evaluates from the start of
// the points period holding `from` up to the new date, so the absence grace and
// streak rules are recounted over the whole period with the imported punches.
// Live branches are left alone. Returns the date applied (zero when nothing
// was done).
func ApplyBatchImport(ctx context.Context, qtx *db.Queries, branchID pgtype.UUID, from, through time.Time) (time.Time, error) {
	br, err := qtx.GetBranchAttendanceMode(ctx, branchID)
	if err != nil {
		return time.Time{}, err
	}
	if br.AttendanceMode != AttendanceModeBatch {
		return time.Time{}, nil
	}
	if y := TodayWIB().AddDate(0, 0, -1); through.After(y) {
		through = y
	}
	if br.AttendanceDataThrough.Valid && !through.After(br.AttendanceDataThrough.Time) {
		through = dateOnly(br.AttendanceDataThrough.Time)
	} else if err := qtx.AdvanceBranchDataThrough(ctx, &db.AdvanceBranchDataThroughParams{
		ID: branchID, DataThrough: pgtype.Date{Time: through, Valid: true},
	}); err != nil {
		return time.Time{}, err
	}
	// Days between the old date and the earliest punch were pending too.
	if br.AttendanceDataThrough.Valid {
		if next := dateOnly(br.AttendanceDataThrough.Time).AddDate(0, 0, 1); next.Before(from) {
			from = next
		}
	}
	if from.After(through) {
		return through, nil
	}
	cutoff, err := LeaveCutoffDay(ctx, qtx)
	if err != nil {
		return time.Time{}, err
	}
	_, periodStart, _ := PointPeriod(from, cutoff)
	return through, ReevaluateRange(ctx, qtx, periodStart, through)
}
