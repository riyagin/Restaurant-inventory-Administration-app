package service

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// ReleaseDayResult says what releasing one leave day did to its request.
type ReleaseDayResult struct {
	// Outcome: "cancelled" (the request had no other day), "trimmed" (the day
	// was at an edge, or the rest of one side has no working day) or "split"
	// (the day was in the middle: the request now ends before it and Tail
	// holds the days after it).
	Outcome string           `json:"outcome"`
	Request *db.LeaveRequest `json:"request"`
	Tail    *db.LeaveRequest `json:"tail,omitempty"`
	// Status of the day's attendance after it was rebuilt from its punches:
	// present (punched), absent (no punch on a past day: Alpha) or "" when the
	// day is today or later and has no record yet.
	DayStatus string `json:"day_status"`
}

// ReleaseLeaveDay gives back exactly one day of an approved leave because the
// employee came in after all (plans changed). Unlike CancelApprovedLeave, the
// days on either side stay taken: the request is cut to the days before the
// released one, and the days after it become a second approved request that
// inherits the original's type, reason, doctor's note, backdated flag and
// decision — and the allowance those days already drew, moved over rather than
// re-charged. Manpower planning, payroll and balances all read leave_requests,
// so they follow the new shape without a change of their own.
//
// The released day's allowance is refunded and its attendance is rebuilt from
// its punches (present, or Alpha on a past day with none). Requires a
// transaction.
func ReleaseLeaveDay(ctx context.Context, qtx *db.Queries, req *db.LeaveRequest, leaveType *db.LeaveType, day, today time.Time) (*ReleaseDayResult, error) {
	start := dateOnlyUTC(req.StartDate.Time)
	end := dateOnlyUTC(req.EndDate.Time)
	day = dateOnlyUTC(day)
	today = dateOnlyUTC(today)
	if req.Status != "approved" {
		return nil, fmt.Errorf("leave request is %s, not approved", req.Status)
	}
	if day.Before(start) || day.After(end) {
		return nil, fmt.Errorf("day %s is outside the leave %s – %s", day.Format("2006-01-02"),
			start.Format("2006-01-02"), end.Format("2006-01-02"))
	}
	pgDay := pgtype.Date{Time: day, Valid: true}

	// 1. The day itself: refund the allowance, stop being leave, rebuild.
	if leaveType.UsesQuota {
		if err := qtx.DeleteLeaveQuotaUsageOnDate(ctx, &db.DeleteLeaveQuotaUsageOnDateParams{
			LeaveRequestID: req.ID, Day: pgDay,
		}); err != nil {
			return nil, err
		}
	}
	res := &ReleaseDayResult{}
	if !day.Before(today) {
		if err := qtx.DeleteLeaveAttendanceWithoutCheckIn(ctx, &db.DeleteLeaveAttendanceWithoutCheckInParams{
			EmployeeID: req.EmployeeID, Date: pgDay,
		}); err != nil {
			return nil, err
		}
	}
	n, err := qtx.ReleaseLeaveAttendance(ctx, &db.ReleaseLeaveAttendanceParams{EmployeeID: req.EmployeeID, Date: pgDay})
	if err != nil {
		return nil, err
	}
	if n > 0 {
		if err := RecomputeDay(ctx, qtx, req.EmployeeID, day); err != nil {
			return nil, err
		}
	}
	if rec, err := qtx.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{
		EmployeeID: req.EmployeeID, Date: pgDay,
	}); err == nil {
		res.DayStatus = rec.Status
	}

	// 2. The request: keep the working days on each side of the released day.
	branch := branchForEmployee(ctx, qtx, req.EmployeeID)
	count := func(s, e time.Time) (int, error) {
		if e.Before(s) {
			return 0, nil
		}
		return ComputeLeaveDayCount(ctx, qtx, branch, s, e)
	}
	headStart, headEnd := start, day.AddDate(0, 0, -1)
	tailStart, tailEnd := day.AddDate(0, 0, 1), end
	headDays, err := count(headStart, headEnd)
	if err != nil {
		return nil, err
	}
	tailDays, err := count(tailStart, tailEnd)
	if err != nil {
		return nil, err
	}

	resize := func(s, e time.Time, days int) (*db.LeaveRequest, error) {
		return qtx.ResizeLeaveRequest(ctx, &db.ResizeLeaveRequestParams{
			StartDate: pgtype.Date{Time: s, Valid: true},
			EndDate:   pgtype.Date{Time: e, Valid: true},
			DayCount:  int32(days),
			ID:        req.ID,
		})
	}

	switch {
	case headDays == 0 && tailDays == 0:
		res.Outcome = "cancelled"
		res.Request, err = qtx.SetLeaveRequestStatus(ctx, &db.SetLeaveRequestStatusParams{
			Status:       "cancelled",
			DecidedBy:    req.DecidedBy,
			DecisionNote: req.DecisionNote,
			ID:           req.ID,
		})
		if err != nil {
			return nil, err
		}
	case headDays == 0:
		res.Outcome = "trimmed"
		if res.Request, err = resize(tailStart, tailEnd, tailDays); err != nil {
			return nil, err
		}
	case tailDays == 0:
		res.Outcome = "trimmed"
		if res.Request, err = resize(headStart, headEnd, headDays); err != nil {
			return nil, err
		}
	default:
		res.Outcome = "split"
		if res.Request, err = resize(headStart, headEnd, headDays); err != nil {
			return nil, err
		}
		tail, err := qtx.CreateLeaveRequest(ctx, &db.CreateLeaveRequestParams{
			EmployeeID:  req.EmployeeID,
			LeaveTypeID: req.LeaveTypeID,
			StartDate:   pgtype.Date{Time: tailStart, Valid: true},
			EndDate:     pgtype.Date{Time: tailEnd, Valid: true},
			DayCount:    int32(tailDays),
			Reason:      req.Reason,
			CreatedBy:   req.CreatedBy,
			IsBackdated: req.IsBackdated,
		})
		if err != nil {
			return nil, err
		}
		if req.HasDoctorNote {
			if err := qtx.SetLeaveRequestDoctorNote(ctx, &db.SetLeaveRequestDoctorNoteParams{ID: tail.ID, HasDoctorNote: true}); err != nil {
				return nil, err
			}
		}
		// Already approved once: carry the decision, do not re-run approval
		// (that would re-check the allowance and skip days punched since).
		tail, err = qtx.SetLeaveRequestStatus(ctx, &db.SetLeaveRequestStatusParams{
			Status:       "approved",
			DecidedBy:    req.DecidedBy,
			DecisionNote: req.DecisionNote,
			ID:           tail.ID,
		})
		if err != nil {
			return nil, err
		}
		tail.HasDoctorNote = req.HasDoctorNote
		if leaveType.UsesQuota {
			if err := qtx.MoveLeaveQuotaUsageAfter(ctx, &db.MoveLeaveQuotaUsageAfterParams{
				ToRequestID: tail.ID, FromRequestID: req.ID, AfterDate: pgDay,
			}); err != nil {
				return nil, err
			}
		}
		res.Tail = tail
	}
	return res, nil
}
