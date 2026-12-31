package service

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// ReconcileResult summarizes a reconciliation run.
type ReconcileResult struct {
	Date          string `json:"date"`
	AbsentCreated int    `json:"absent_created"`
	Skipped       int    `json:"skipped"`
}

// ScheduleFromRow converts a db.WorkSchedule into the pure Schedule used by the
// anomaly/reconcile logic. pgtype.Time stores microseconds since midnight.
func ScheduleFromRow(ws *db.WorkSchedule) Schedule {
	days := make([]int, 0, len(ws.WorkDays))
	for _, d := range ws.WorkDays {
		days = append(days, int(d))
	}
	return Schedule{
		WorkStartMinutes:  pgTimeToMinutes(ws.WorkStart),
		WorkEndMinutes:    pgTimeToMinutes(ws.WorkEnd),
		GraceMinutes:      int(ws.GraceMinutes),
		EarlyLeaveMinutes: int(ws.EarlyLeaveMinutes),
		WorkDays:          days,
	}
}

// DefaultSchedule is used when a branch has no configured work_schedule row.
// Employees work seven days a week; days off are paid leave (see leave.go).
func DefaultSchedule() Schedule {
	return Schedule{
		WorkStartMinutes:  8 * 60,
		WorkEndMinutes:    17 * 60,
		GraceMinutes:      15,
		EarlyLeaveMinutes: 30,
		WorkDays:          []int{1, 2, 3, 4, 5, 6, 7},
	}
}

// pgTimeToMinutes converts a pgtype.Time (microseconds since midnight) to whole
// minutes since midnight.
func pgTimeToMinutes(t pgtype.Time) int {
	if !t.Valid {
		return 0
	}
	return int(t.Microseconds / 1_000_000 / 60)
}

// ReconcileAbsent inserts 'absent' records for every active employee scheduled to
// work on `date` who has no existing record and whose branch counts that ISO
// weekday as a work day. A public holiday is a normal work day; a day the
// employee's branch is closed (branch_closures) gets a 'closed' record instead.
// It is shared by the nightly goroutine, the manual POST /reconcile endpoint
// and ReevaluateRange.
//
// The per-employee decision is delegated to the pure shouldMarkAbsent predicate
// so it stays unit-testable; this function only does the DB walking.
func ReconcileAbsent(ctx context.Context, q *db.Queries, date time.Time) (*ReconcileResult, error) {
	dateOnly := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
	pgDate := pgtype.Date{Time: dateOnly, Valid: true}
	res := &ReconcileResult{Date: dateOnly.Format("2006-01-02")}

	// Records first follow the day's closures (a closure added or removed after
	// the day was reconciled), then the missing days are written.
	if err := syncClosuresOnDate(ctx, q, dateOnly); err != nil {
		return nil, err
	}
	closures, err := LoadClosuresOnDate(ctx, q, dateOnly)
	if err != nil {
		return nil, err
	}

	employees, err := q.ListActiveEmployeesForReconcile(ctx)
	if err != nil {
		return nil, err
	}
	batch, err := LoadBatchAttendance(ctx, q)
	if err != nil {
		return nil, err
	}

	// Cache per-branch schedules to avoid repeated lookups. A branch with no
	// schedule row uses DefaultSchedule; any other read error aborts the run,
	// because judging a day against the wrong schedule marks people absent.
	schedCache := map[[16]byte]Schedule{}
	getSched := func(branchID pgtype.UUID) (Schedule, error) {
		if s, ok := schedCache[branchID.Bytes]; ok {
			return s, nil
		}
		s := DefaultSchedule()
		ws, err := q.GetWorkScheduleByBranch(ctx, branchID)
		switch {
		case err == nil && ws != nil:
			s = ScheduleFromRow(ws)
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			return Schedule{}, err
		}
		schedCache[branchID.Bytes] = s
		return s, nil
	}

	weekday := isoWeekday(dateOnly)

	for _, e := range employees {
		// Not yet employed: a day before the join date is never an absence.
		if e.JoinDate.Valid && dateOnly.Before(e.JoinDate.Time) {
			res.Skipped++
			continue
		}
		// Branch closed: the day is 'closed', never Alpa. A day that already has
		// a record (a punch, leave) keeps it.
		if closures.Closed(e.BranchID) {
			if err := q.InsertClosedRecord(ctx, &db.InsertClosedRecordParams{EmployeeID: e.ID, Date: pgDate}); err != nil {
				return nil, err
			}
			res.Skipped++
			continue
		}
		// Batch branch whose fingerprint file for this day has not been imported:
		// no punch is not evidence of absence yet.
		if batch.Pending(e.ID, dateOnly) {
			res.Skipped++
			continue
		}
		sched, err := getSched(e.BranchID)
		if err != nil {
			return nil, err
		}

		// Does a record already exist for this employee+date?
		hasRecord := true
		existingStatus := ""
		rec, err := q.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{
			EmployeeID: e.ID,
			Date:       pgDate,
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			hasRecord = false
		case err != nil:
			// A failed read is not evidence of absence.
			return nil, err
		default:
			existingStatus = rec.Status
		}

		if !shouldMarkAbsent(weekday, sched.WorkDays, hasRecord, existingStatus) {
			res.Skipped++
			continue
		}

		// An approved off-site permit (Dinas Luar) makes a punch-less day present.
		perms, err := q.ListApprovedPermissionTypes(ctx, &db.ListApprovedPermissionTypesParams{EmployeeID: e.ID, Date: pgDate})
		if err != nil {
			return nil, err
		}
		offSite := false
		for _, p := range perms {
			offSite = offSite || p == "off_site"
		}
		if offSite {
			if _, _, err := RebuildDay(ctx, q, e.ID, dateOnly, ScheduleWithShiftQ(ctx, q, sched, e.ID, dateOnly), RebuildOptions{}); err != nil {
				return nil, err
			}
			res.Skipped++
			continue
		}

		if err := q.InsertAbsentRecord(ctx, &db.InsertAbsentRecordParams{
			EmployeeID: e.ID,
			Date:       pgDate,
		}); err != nil {
			return nil, err
		}
		res.AbsentCreated++
	}

	return res, nil
}
