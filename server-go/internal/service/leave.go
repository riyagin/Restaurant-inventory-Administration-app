package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// ErrQuotaExceeded is matched (errors.Is) by every *QuotaExceededError, which
// ApproveLeave returns when a quota leave type would overdraw a month's allowance.
var ErrQuotaExceeded = errors.New("quota libur tidak mencukupi")

// Days off draw on a monthly allowance; a Saturday or Sunday costs two. No carry-over.
const (
	DefaultMonthlyLeaveQuota = 4
	WeekendLeaveCost         = 2
)

// QuotaExceededError names the allowance period that would be overdrawn and by
// how much. Shortfalls lists every period short (the first is the one in the
// embedded fields). Overridable is true when every short period's payroll is
// still open, so HR may save the leave anyway (ApproveOptions.AllowOverQuota).
type QuotaExceededError struct {
	Month       time.Time
	Cutoff      int
	Quota       int
	Used        int
	Needed      int
	Shortfalls  []QuotaShortfall
	Overridable bool
}

func (e *QuotaExceededError) Error() string {
	from, to := LeavePeriodRange(e.Month, e.Cutoff)
	return fmt.Sprintf("jatah libur periode %s – %s tidak mencukupi: sisa %d hari, dibutuhkan %d hari",
		from.Format("02/01/2006"), to.AddDate(0, 0, -1).Format("02/01/2006"), max(e.Quota-e.Used, 0), e.Needed)
}

func (e *QuotaExceededError) Is(target error) bool { return target == ErrQuotaExceeded }

// ── Pure helpers (DB-free, testable) ─────────────────────────────────────────

// CountWorkingDays counts days in [start, end] on workDays that are not holidays.
func CountWorkingDays(start, end time.Time, workDays []int, holidays map[string]bool) int {
	start = dateOnlyUTC(start)
	end = dateOnlyUTC(end)
	if end.Before(start) {
		return 0
	}
	count := 0
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if !isWorkDay(isoWeekday(d), workDays) {
			continue
		}
		if holidays != nil && holidays[d.Format("2006-01-02")] {
			continue
		}
		count++
	}
	return count
}

// WorkingDaysInRange returns the actual list of working-day dates in [start, end]
// (inclusive) — used by the approve flow to decide which attendance rows to upsert.
func WorkingDaysInRange(start, end time.Time, workDays []int, holidays map[string]bool) []time.Time {
	start = dateOnlyUTC(start)
	end = dateOnlyUTC(end)
	var out []time.Time
	if end.Before(start) {
		return out
	}
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if !isWorkDay(isoWeekday(d), workDays) {
			continue
		}
		if holidays != nil && holidays[d.Format("2006-01-02")] {
			continue
		}
		out = append(out, d)
	}
	return out
}

// RangesOverlap reports whether [aStart, aEnd] intersects [bStart, bEnd]
// (inclusive). Pure predicate used by the create-time overlap check.
func RangesOverlap(aStart, aEnd, bStart, bEnd time.Time) bool {
	aStart = dateOnlyUTC(aStart)
	aEnd = dateOnlyUTC(aEnd)
	bStart = dateOnlyUTC(bStart)
	bEnd = dateOnlyUTC(bEnd)
	return !aStart.After(bEnd) && !bStart.After(aEnd)
}

// QuotaSufficient reports whether quota - used >= needed.
func QuotaSufficient(quota, used, needed int) bool {
	return quota-used >= needed
}

// LeaveDayCost is what one day off costs against the monthly allowance.
func LeaveDayCost(d time.Time) int {
	if wd := isoWeekday(d); wd == 6 || wd == 7 {
		return WeekendLeaveCost
	}
	return 1
}

// MonthStart returns the first day of t's month (UTC, date only).
func MonthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// Allowance periods follow the payroll cut-off C: period M runs C+1 of M-1 to C of M
// (0 = calendar month), labelled by the first of M (the leave_monthly_quotas key).

// LeavePeriodOf returns the allowance period (its month label) that d falls in.
func LeavePeriodOf(d time.Time, cutoff int) time.Time {
	m := MonthStart(d)
	if cutoff > 0 && d.Day() > cutoff {
		return m.AddDate(0, 1, 0)
	}
	return m
}

// LeavePeriodRange returns the dates [from, to) of the allowance period
// labelled month.
func LeavePeriodRange(month time.Time, cutoff int) (time.Time, time.Time) {
	m := MonthStart(month)
	if cutoff <= 0 {
		return m, m.AddDate(0, 1, 0)
	}
	return m.AddDate(0, -1, cutoff), m.AddDate(0, 0, cutoff)
}

// LeaveCutoffDay is the configured cut-off the allowance periods follow.
func LeaveCutoffDay(ctx context.Context, q *db.Queries) (int, error) {
	s, err := LoadPolicySettings(ctx, q)
	if err != nil {
		return 0, err
	}
	return int(s.PayrollCutoffDay), nil
}

// MonthCost is the allowance a set of leave days draws from one period.
type MonthCost struct {
	Month time.Time
	Cost  int
}

// QuotaCostByMonth splits the cost of days (in ascending order) across the
// allowance periods they fall in — a leave spanning the cut-off draws on both.
func QuotaCostByMonth(days []time.Time, cutoff int) []MonthCost {
	var out []MonthCost
	for _, d := range days {
		m := LeavePeriodOf(d, cutoff)
		if n := len(out); n > 0 && out[n-1].Month.Equal(m) {
			out[n-1].Cost += LeaveDayCost(d)
			continue
		}
		out = append(out, MonthCost{Month: m, Cost: LeaveDayCost(d)})
	}
	return out
}

// dateOnlyUTC zeroes the time-of-day in UTC.
func dateOnlyUTC(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// ── DB-touching helpers ──────────────────────────────────────────────────────

// LeaveScheduleForBranch loads the branch work schedule (falling back to the
// default schedule when none exists) and returns its ISO work-day list.
func LeaveScheduleForBranch(ctx context.Context, qtx *db.Queries, branchID pgtype.UUID) []int {
	ws, err := qtx.GetWorkScheduleByBranch(ctx, branchID)
	if err != nil || ws == nil {
		return DefaultSchedule().WorkDays
	}
	return ScheduleFromRow(ws).WorkDays
}

// HolidaySetInRange loads public holidays in [start, end] into a lookup set keyed
// by "YYYY-MM-DD".
func HolidaySetInRange(ctx context.Context, qtx *db.Queries, start, end time.Time) (map[string]bool, error) {
	rows, err := qtx.ListHolidaysInRange(ctx, &db.ListHolidaysInRangeParams{
		Date:   pgtype.Date{Time: dateOnlyUTC(start), Valid: true},
		Date_2: pgtype.Date{Time: dateOnlyUTC(end), Valid: true},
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

// ComputeLeaveDayCount computes the working-day count for a leave request given
// the employee's branch and date range (skips non-work days and public holidays).
func ComputeLeaveDayCount(ctx context.Context, qtx *db.Queries, branchID pgtype.UUID, start, end time.Time) (int, error) {
	workDays := LeaveScheduleForBranch(ctx, qtx, branchID)
	holidays, err := HolidaySetInRange(ctx, qtx, start, end)
	if err != nil {
		return 0, err
	}
	return CountWorkingDays(start, end, workDays, holidays), nil
}

// ApproveResult summarizes an approval, listing the work days whose attendance
// rows were skipped because the employee already had a check-in.
type ApproveResult struct {
	Request     *db.LeaveRequest `json:"request"`
	CoveredDays int              `json:"covered_days"`
	SkippedDays []string         `json:"skipped_days"`
	// OverQuota lists the allowance periods this approval overdrew (only with
	// ApproveOptions.AllowOverQuota); empty when the allowance covered it.
	OverQuota []QuotaShortfall `json:"over_quota"`
}

// QuotaShortfall is one allowance period a quota leave does not fit in.
type QuotaShortfall struct {
	Month         string `json:"month"`        // YYYY-MM, the period's label
	PeriodStart   string `json:"period_start"` // YYYY-MM-DD
	PeriodEnd     string `json:"period_end"`   // YYYY-MM-DD, inclusive
	Quota         int    `json:"quota_days"`
	Used          int    `json:"used_days"` // leave + Alpha already drawn
	Needed        int    `json:"needed_days"`
	OverDays      int    `json:"over_days"` // how far the period ends up overdrawn
	PayrollClosed bool   `json:"payroll_closed"`
}

// ApproveOptions relaxes ApproveLeave for corrections keyed in by HR.
type ApproveOptions struct {
	// AllowOverQuota lets a quota leave overdraw an allowance period while that
	// period's payroll is still open: records are corrected to what happened on
	// the field, and the evaluation (attendance days, unused allowance paid out)
	// settles the consequences. A period whose payroll is closed or paid is
	// never overdrawn.
	AllowOverQuota bool
	// Historical: entering past data (superuser backfill), not a correction —
	// past days are not marked as Tukar Libur.
	Historical bool
}

// PayrollClosedForPeriod reports whether the payroll run for the allowance
// period labelled month is closed or paid (no run yet = open).
func PayrollClosedForPeriod(ctx context.Context, qtx *db.Queries, month time.Time) (bool, error) {
	p, err := qtx.GetPayrollPeriodByMonth(ctx, pgtype.Date{Time: MonthStart(month), Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return p.Status != "open", nil
}

// MonthlyLeaveQuota is the employee's allowance for month: the per-month
// override when one is set, otherwise DefaultMonthlyLeaveQuota.
func MonthlyLeaveQuota(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, month time.Time) (int, error) {
	q, err := qtx.GetLeaveMonthlyQuota(ctx, &db.GetLeaveMonthlyQuotaParams{
		EmployeeID: employeeID,
		Month:      pgtype.Date{Time: MonthStart(month), Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultMonthlyLeaveQuota, nil
	}
	if err != nil {
		return 0, err
	}
	return int(q), nil
}

// monthlyLeaveUsed sums the allowance already consumed in the period labelled month.
func monthlyLeaveUsed(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, month time.Time, cutoff int) (int, error) {
	from, to := LeavePeriodRange(month, cutoff)
	used, err := qtx.SumLeaveQuotaUsage(ctx, &db.SumLeaveQuotaUsageParams{
		EmployeeID: employeeID,
		FromDate:   pgtype.Date{Time: from, Valid: true},
		ToDate:     pgtype.Date{Time: to, Valid: true},
	})
	return int(used), err
}

// MonthlyLeaveBalance is one month of an employee's paid-leave allowance.
// UnusedDays is final once Closed (the month has ended) and provisional before.
type MonthlyLeaveBalance struct {
	Month       string `json:"month"`        // YYYY-MM, the period's label
	PeriodStart string `json:"period_start"` // YYYY-MM-DD, first day of the period
	PeriodEnd   string `json:"period_end"`   // YYYY-MM-DD, last day (inclusive)
	QuotaDays   int    `json:"quota_days"`
	UsedDays    int    `json:"used_days"` // leave + Alpha
	UnusedDays  int    `json:"unused_days"`
	// OverdrawnDays: how far used exceeds the allowance (leave saved over the
	// allowance by an HR correction); UnusedDays is then 0, never negative.
	OverdrawnDays int  `json:"overdrawn_days"`
	Closed        bool `json:"closed"`
	Overridden    bool `json:"overridden"`
	// Breakdown of UsedDays, and Alpha days the allowance could not cover
	// (those are cut from pay instead). See service/alpha.go.
	LeaveUsedDays   int `json:"leave_used_days"`
	AlphaUsedDays   int `json:"alpha_used_days"`
	AlphaDays       int `json:"alpha_days"`
	AlphaUnpaidDays int `json:"alpha_unpaid_days"`
}

// WithAlpha applies the month's Alpha dates to a balance built from leave
// usage alone.
func (b MonthlyLeaveBalance) WithAlpha(alphaDates []time.Time) MonthlyLeaveBalance {
	days := AllocateAlpha(b.QuotaDays-b.LeaveUsedDays, alphaDates)
	b.AlphaDays = len(days)
	b.AlphaUsedDays = AlphaQuotaUsed(days)
	b.AlphaUnpaidDays = AlphaUnpaidDays(days)
	b.UsedDays = b.LeaveUsedDays + b.AlphaUsedDays
	b.UnusedDays = max(b.QuotaDays-b.UsedDays, 0)
	b.OverdrawnDays = max(b.UsedDays-b.QuotaDays, 0)
	return b
}

// AbsentDatesByEmployeeMonth groups every employee's absent dates in
// [from, to) by employee id and allowance period — the input WithAlpha needs.
func AbsentDatesByEmployeeMonth(ctx context.Context, qtx *db.Queries, from, to time.Time, cutoff int) (map[[16]byte]map[time.Time][]time.Time, error) {
	rows, err := qtx.ListAbsentDatesInRange(ctx, &db.ListAbsentDatesInRangeParams{
		DateFrom: pgtype.Date{Time: dateOnlyUTC(from), Valid: true},
		DateTo:   pgtype.Date{Time: dateOnlyUTC(to), Valid: true},
	})
	if err != nil {
		return nil, err
	}
	out := map[[16]byte]map[time.Time][]time.Time{}
	for _, r := range rows {
		byMonth := out[r.EmployeeID.Bytes]
		if byMonth == nil {
			byMonth = map[time.Time][]time.Time{}
			out[r.EmployeeID.Bytes] = byMonth
		}
		m := LeavePeriodOf(r.Date.Time, cutoff)
		byMonth[m] = append(byMonth[m], r.Date.Time)
	}
	return out, nil
}

// NewMonthlyLeaveBalance derives the unused/closed fields for one period.
func NewMonthlyLeaveBalance(month time.Time, quota, used int, overridden bool, today time.Time, cutoff int) MonthlyLeaveBalance {
	m := MonthStart(month)
	from, to := LeavePeriodRange(m, cutoff)
	return MonthlyLeaveBalance{
		Month:         m.Format("2006-01"),
		PeriodStart:   from.Format("2006-01-02"),
		PeriodEnd:     to.AddDate(0, 0, -1).Format("2006-01-02"),
		QuotaDays:     quota,
		UsedDays:      used,
		UnusedDays:    max(quota-used, 0),
		OverdrawnDays: max(used-quota, 0),
		Closed:        m.Before(LeavePeriodOf(dateOnlyUTC(today), cutoff)),
		Overridden:    overridden,
		LeaveUsedDays: used,
	}
}

// MonthlyLeaveBalances returns the twelve allowance periods labelled January to
// December of year for the employee. today decides which periods are closed.
func MonthlyLeaveBalances(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, year int, today time.Time) ([]MonthlyLeaveBalance, error) {
	cutoff, err := LeaveCutoffDay(ctx, qtx)
	if err != nil {
		return nil, err
	}
	jan := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	from, _ := LeavePeriodRange(jan, cutoff)
	_, to := LeavePeriodRange(jan.AddDate(0, 11, 0), cutoff)

	// Overrides are keyed by the period label, so the calendar-year bounds apply.
	overrides, err := qtx.ListLeaveQuotaMonths(ctx, &db.ListLeaveQuotaMonthsParams{
		EmployeeID: employeeID,
		FromDate:   pgtype.Date{Time: jan, Valid: true},
		ToDate:     pgtype.Date{Time: jan.AddDate(1, 0, 0), Valid: true},
	})
	if err != nil {
		return nil, err
	}
	quotaBy := map[time.Time]int{}
	for _, r := range overrides {
		if r.QuotaDays.Valid {
			quotaBy[MonthStart(r.Month.Time)] = int(r.QuotaDays.Int32)
		}
	}
	usage, err := qtx.ListLeaveQuotaUsage(ctx, &db.ListLeaveQuotaUsageParams{
		EmployeeID: employeeID,
		FromDate:   pgtype.Date{Time: from, Valid: true},
		ToDate:     pgtype.Date{Time: to, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	usedBy := map[time.Time]int{}
	for _, u := range usage {
		usedBy[LeavePeriodOf(u.Date.Time, cutoff)] += int(u.Cost)
	}
	absent, err := qtx.ListAbsentDatesForEmployee(ctx, &db.ListAbsentDatesForEmployeeParams{
		EmployeeID: employeeID,
		DateFrom:   pgtype.Date{Time: from, Valid: true},
		DateTo:     pgtype.Date{Time: to, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	alphaBy := map[time.Time][]time.Time{}
	for _, d := range absent {
		m := LeavePeriodOf(d.Time, cutoff)
		alphaBy[m] = append(alphaBy[m], d.Time)
	}
	out := make([]MonthlyLeaveBalance, 12)
	for i := range out {
		m := jan.AddDate(0, i, 0)
		quota, overridden := DefaultMonthlyLeaveQuota, false
		if q, ok := quotaBy[m]; ok {
			quota, overridden = q, true
		}
		out[i] = NewMonthlyLeaveBalance(m, quota, usedBy[m], overridden, today, cutoff).WithAlpha(alphaBy[m])
	}
	return out, nil
}

// ApproveLeave writes leave attendance (skipping checked-in days) and, for quota
// types, checks and records the allowance per period. Requires a transaction.
func ApproveLeave(ctx context.Context, qtx *db.Queries, req *db.LeaveRequest, leaveType *db.LeaveType, deciderID pgtype.UUID, note pgtype.Text) (*ApproveResult, error) {
	return ApproveLeaveWith(ctx, qtx, req, leaveType, deciderID, note, ApproveOptions{})
}

// ApproveLeaveWith is ApproveLeave with options. Without AllowOverQuota a short
// allowance is refused with *QuotaExceededError; with it, the leave is saved
// and the overdraft reported, unless a short period's payroll is closed.
func ApproveLeaveWith(ctx context.Context, qtx *db.Queries, req *db.LeaveRequest, leaveType *db.LeaveType, deciderID pgtype.UUID, note pgtype.Text, opts ApproveOptions) (*ApproveResult, error) {
	start := req.StartDate.Time
	end := req.EndDate.Time

	workDays := LeaveScheduleForBranch(ctx, qtx, branchForEmployee(ctx, qtx, req.EmployeeID))
	holidays, err := HolidaySetInRange(ctx, qtx, start, end)
	if err != nil {
		return nil, err
	}

	res := &ApproveResult{SkippedDays: []string{}, OverQuota: []QuotaShortfall{}}
	var covered []time.Time
	for _, d := range WorkingDaysInRange(start, end, workDays, holidays) {
		hasCheckIn, err := qtx.HasCheckInOnDate(ctx, &db.HasCheckInOnDateParams{
			EmployeeID: req.EmployeeID,
			Date:       pgtype.Date{Time: d, Valid: true},
		})
		if err != nil {
			return nil, err
		}
		if hasCheckIn {
			res.SkippedDays = append(res.SkippedDays, d.Format("2006-01-02"))
			continue
		}
		covered = append(covered, d)
	}

	if leaveType.UsesQuota {
		cutoff, err := LeaveCutoffDay(ctx, qtx)
		if err != nil {
			return nil, err
		}
		var qe *QuotaExceededError
		for _, mc := range QuotaCostByMonth(covered, cutoff) {
			quota, err := MonthlyLeaveQuota(ctx, qtx, req.EmployeeID, mc.Month)
			if err != nil {
				return nil, err
			}
			// Allowance already gone to approved leave AND to Alpha days it
			// covered: leave may not push a paid-for Alpha day into unpaid.
			am, err := AlphaForMonth(ctx, qtx, req.EmployeeID, mc.Month, covered...)
			if err != nil {
				return nil, err
			}
			used := am.LeaveUsed + am.AlphaUsed()
			if QuotaSufficient(quota, used, mc.Cost) {
				continue
			}
			closed, err := PayrollClosedForPeriod(ctx, qtx, mc.Month)
			if err != nil {
				return nil, err
			}
			from, to := LeavePeriodRange(mc.Month, cutoff)
			sf := QuotaShortfall{
				Month: mc.Month.Format("2006-01"), PeriodStart: from.Format("2006-01-02"),
				PeriodEnd: to.AddDate(0, 0, -1).Format("2006-01-02"),
				Quota:     quota, Used: used, Needed: mc.Cost,
				OverDays: used + mc.Cost - max(quota, 0), PayrollClosed: closed,
			}
			if qe == nil {
				qe = &QuotaExceededError{Month: mc.Month, Cutoff: cutoff, Quota: quota, Used: used, Needed: mc.Cost, Overridable: true}
			}
			qe.Shortfalls = append(qe.Shortfalls, sf)
			qe.Overridable = qe.Overridable && !closed
		}
		if qe != nil {
			if !opts.AllowOverQuota || !qe.Overridable {
				return nil, qe
			}
			res.OverQuota = qe.Shortfalls
		}
	}

	updated, err := qtx.SetLeaveRequestStatus(ctx, &db.SetLeaveRequestStatusParams{
		Status:       "approved",
		DecidedBy:    deciderID,
		DecisionNote: note,
		ID:           req.ID,
	})
	if err != nil {
		return nil, err
	}
	res.Request = updated

	// A day already over when its leave is approved is a "Tukar Libur": leave
	// entered after the fact because plans changed on the field.
	today := TodayWIB()
	for _, d := range covered {
		pgDate := pgtype.Date{Time: d, Valid: true}
		if err := qtx.UpsertLeaveAttendance(ctx, &db.UpsertLeaveAttendanceParams{
			EmployeeID:  req.EmployeeID,
			Date:        pgDate,
			IsLeaveSwap: !opts.Historical && d.Before(today),
		}); err != nil {
			return nil, err
		}
		if leaveType.UsesQuota {
			if err := qtx.InsertLeaveQuotaUsage(ctx, &db.InsertLeaveQuotaUsageParams{
				LeaveRequestID: req.ID,
				EmployeeID:     req.EmployeeID,
				Date:           pgDate,
				Cost:           int32(LeaveDayCost(d)),
			}); err != nil {
				return nil, err
			}
		}
		res.CoveredDays++
	}

	// Re-judge days already scored as absent so leave rules replace the Alpha penalty.
	if err := ReevaluatePastDays(ctx, qtx, req.EmployeeID, covered); err != nil {
		return nil, err
	}

	return res, nil
}

// ReevaluatePastDays rebuilds violations for days before today (WIB).
func ReevaluatePastDays(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, days []time.Time) error {
	today := TodayWIB()
	for _, d := range days {
		if !dateOnlyUTC(d).Before(today) {
			continue
		}
		rec, err := qtx.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{
			EmployeeID: employeeID,
			Date:       pgtype.Date{Time: dateOnlyUTC(d), Valid: true},
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return err
		}
		if err := DeleteAutoViolationsForRecord(ctx, qtx, rec); err != nil {
			return err
		}
	}
	return nil
}

// ReevaluateLeaveRequest re-judges the past days of an approved leave request,
// e.g. after its doctor's note was recorded.
func ReevaluateLeaveRequest(ctx context.Context, qtx *db.Queries, req *db.LeaveRequest) error {
	workDays := LeaveScheduleForBranch(ctx, qtx, branchForEmployee(ctx, qtx, req.EmployeeID))
	holidays, err := HolidaySetInRange(ctx, qtx, req.StartDate.Time, req.EndDate.Time)
	if err != nil {
		return err
	}
	return ReevaluatePastDays(ctx, qtx, req.EmployeeID, WorkingDaysInRange(req.StartDate.Time, req.EndDate.Time, workDays, holidays))
}

// DefaultCancelFrom is the first day a cancellation releases when none is
// given: today for leave in progress, the start for leave not begun yet, and
// also the start for leave already over — cancelling it means it was never
// taken (a backdated cancellation, which the handler asks to confirm).
func DefaultCancelFrom(req *db.LeaveRequest, today time.Time) time.Time {
	today = dateOnlyUTC(today)
	start := dateOnlyUTC(req.StartDate.Time)
	if start.After(today) || dateOnlyUTC(req.EndDate.Time).Before(today) {
		return start
	}
	return today
}

// CancelResult says what a cancellation released.
type CancelResult struct {
	ReleasedDays int `json:"released_days"` // working days given back
	AbsentDays   int `json:"absent_days"`   // past released days with no punch, now Alpha
}

// CancelApprovedLeave releases every day of the leave from `from` (inclusive)
// on: the allowance is refunded and the attendance row stops being leave.
// `from` may be in the past — leave is often cancelled after the fact — in
// which case past days are rebuilt from their punches (present) or, with
// none, left absent. Days before `from` stay taken. Requires a transaction.
func CancelApprovedLeave(ctx context.Context, qtx *db.Queries, req *db.LeaveRequest, leaveType *db.LeaveType, from, today time.Time) (*CancelResult, error) {
	start := dateOnlyUTC(req.StartDate.Time)
	end := dateOnlyUTC(req.EndDate.Time)
	from = dateOnlyUTC(from)
	today = dateOnlyUTC(today)
	if from.Before(start) {
		from = start
	}
	res := &CancelResult{}
	if from.After(end) {
		return res, nil
	}

	if leaveType.UsesQuota {
		if err := qtx.DeleteLeaveQuotaUsageFrom(ctx, &db.DeleteLeaveQuotaUsageFromParams{
			LeaveRequestID: req.ID,
			FromDate:       pgtype.Date{Time: from, Valid: true},
		}); err != nil {
			return nil, err
		}
	}

	workDays := LeaveScheduleForBranch(ctx, qtx, branchForEmployee(ctx, qtx, req.EmployeeID))
	holidays, err := HolidaySetInRange(ctx, qtx, from, end)
	if err != nil {
		return nil, err
	}
	for _, d := range WorkingDaysInRange(from, end, workDays, holidays) {
		pgDate := pgtype.Date{Time: d, Valid: true}
		res.ReleasedDays++
		// Today and later: a day with no punch simply has no record yet.
		if !d.Before(today) {
			if err := qtx.DeleteLeaveAttendanceWithoutCheckIn(ctx, &db.DeleteLeaveAttendanceWithoutCheckInParams{
				EmployeeID: req.EmployeeID,
				Date:       pgDate,
			}); err != nil {
				return nil, err
			}
		}
		n, err := qtx.ReleaseLeaveAttendance(ctx, &db.ReleaseLeaveAttendanceParams{
			EmployeeID: req.EmployeeID,
			Date:       pgDate,
		})
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		// Rebuild from punches: present if any, else stays absent; past days
		// are re-judged so Alpha rules apply instead of the leave ones.
		if err := RecomputeDay(ctx, qtx, req.EmployeeID, d); err != nil {
			return nil, err
		}
		if d.Before(today) {
			rec, err := qtx.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{
				EmployeeID: req.EmployeeID,
				Date:       pgDate,
			})
			if err == nil && rec.Status == "absent" {
				res.AbsentDays++
			}
		}
	}
	return res, nil
}

// GetUnpaidLeaveDays counts approved unpaid-leave working days in [from, to].
func GetUnpaidLeaveDays(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, from, to time.Time) (int, error) {
	from = dateOnlyUTC(from)
	to = dateOnlyUTC(to)

	rows, err := qtx.ListApprovedUnpaidLeaveOverlapping(ctx, &db.ListApprovedUnpaidLeaveOverlappingParams{
		EmployeeID: employeeID,
		StartDate:  pgtype.Date{Time: from, Valid: true},
		EndDate:    pgtype.Date{Time: to, Valid: true},
	})
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}

	workDays := LeaveScheduleForBranch(ctx, qtx, branchForEmployee(ctx, qtx, employeeID))
	holidays, err := HolidaySetInRange(ctx, qtx, from, to)
	if err != nil {
		return 0, err
	}

	total := 0
	for _, r := range rows {
		// Clamp each request's range to the requested [from, to] window.
		s := dateOnlyUTC(r.StartDate.Time)
		e := dateOnlyUTC(r.EndDate.Time)
		if s.Before(from) {
			s = from
		}
		if e.After(to) {
			e = to
		}
		total += CountWorkingDays(s, e, workDays, holidays)
	}
	return total, nil
}

// branchForEmployee looks up an employee's branch_id (zero UUID on miss → default
// schedule downstream).
func branchForEmployee(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID) pgtype.UUID {
	emp, err := qtx.GetEmployeeByID(ctx, employeeID)
	if err != nil || emp == nil {
		return pgtype.UUID{}
	}
	return emp.BranchID
}
