package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Refreshing a line's deductions ("Perbarui Potongan").
//
// A payroll line freezes its attendance and leave deductions when it is
// generated. Corrections made afterwards on other pages — an early leave
// pardoned, a day turned into leave, a backdated permit, a leave cancelled —
// change the records but not the line, so the line keeps charging for what is
// no longer there. RefreshLineDeductions re-derives exactly those deductions
// from the current records, with the same functions GenerateLines uses:
//
//   - unpaid leave + sick without a note (LeavePayCut) and Alpha the allowance
//     could not cover (AlphaPayCut), folded together as on generation;
//   - half-day corrections (HalfDayDeductionForPeriod);
//   - late arrival / early departure (AttendanceCutsForPeriod).
//
// The line's inputs are kept as they stand: reviewer-entered overtime days and
// hours, holiday days and bonus/allowance amounts, components, grade, kasbon,
// and the frozen daily, hourly and holiday rates. The amounts derived from them
// (overtime, holiday uang makan, gross, net) are recomputed with CalcLine and
// the current multipliers, exactly as reviewing the line does — so a line also
// picks up a change to how CalcLine prices it. To rebuild a line from scratch
// (new wage structure, grade scale or Service Charge pot), regenerate it.

// LineDeductions are the attendance/leave-derived figures of a payroll line.
type LineDeductions struct {
	UnpaidLeaveDays        int
	UnpaidLeaveDeduction   int64 // includes the Alpha share, as on generation
	AlphaUnpaidDays        int
	AlphaDeduction         int64
	HalfDayHours           float64
	HalfDayDeduction       int64
	AttendanceCutMinutes   int
	AttendanceCutDeduction int64
}

// Total is what the deductions take off net pay.
func (d LineDeductions) Total() int64 {
	return d.UnpaidLeaveDeduction + d.HalfDayDeduction + d.AttendanceCutDeduction
}

// LineRefreshResult reports one line's refresh.
type LineRefreshResult struct {
	LineID       pgtype.UUID `json:"line_id"`
	EmployeeID   pgtype.UUID `json:"employee_id"`
	EmployeeName string      `json:"employee_name"`
	NetBefore    int64       `json:"net_before"`
	NetAfter     int64       `json:"net_after"`
	// Unreviewed: the line had been reviewed and its net pay moved, so the
	// review was opened again — the reviewer signed off on other numbers.
	Unreviewed bool `json:"unreviewed"`
}

// Changed reports whether net pay moved.
func (r LineRefreshResult) Changed() bool { return r.NetBefore != r.NetAfter }

// DeriveLineDeductions computes the attendance/leave deductions for one
// employee over [start, end] at the line's frozen rates, from the current
// records. GenerateLines and regenerateSingle compute the same figures inline.
func DeriveLineDeductions(ctx context.Context, qtx *db.Queries, employeeID, branchID pgtype.UUID, start, end pgtype.Date, dailyRate, hourlyRate int64) (LineDeductions, error) {
	var d LineDeductions
	from, to := start.Time, end.Time

	// Probation days are paid daily in cash; cuts look only at the days after.
	pw, err := ProbationWindowForPeriod(ctx, qtx, employeeID, from, to)
	if err != nil {
		return d, err
	}
	cutFrom := pw.PaidFrom

	unpaidDays, unpaidDeduction, err := LeavePayCut(ctx, qtx, employeeID, cutFrom, to, dailyRate)
	if err != nil {
		return d, err
	}
	alphaDays, alphaDeduction, err := AlphaPayCut(ctx, qtx, employeeID, cutFrom, to, dailyRate)
	if err != nil {
		return d, err
	}
	d.UnpaidLeaveDays = unpaidDays + alphaDays
	d.UnpaidLeaveDeduction = unpaidDeduction + alphaDeduction
	d.AlphaUnpaidDays = alphaDays
	d.AlphaDeduction = alphaDeduction

	d.HalfDayHours, d.HalfDayDeduction, err = HalfDayDeductionForPeriod(ctx, qtx, employeeID, cutFrom, to, hourlyRate)
	if err != nil {
		return d, err
	}

	sched := DefaultSchedule()
	if ws, err := qtx.GetWorkScheduleByBranch(ctx, branchID); err == nil && ws != nil {
		sched = ScheduleFromRow(ws)
	}
	cut, err := AttendanceCutsForPeriod(ctx, qtx, employeeID, cutFrom, to, dailyRate, sched)
	if err != nil {
		return d, err
	}
	d.AttendanceCutMinutes = cut.Minutes
	d.AttendanceCutDeduction = cut.Amount
	return d, nil
}

// RefreshPeriodDeductions re-derives the attendance/leave deductions of every
// line of an open period and writes the ones that changed. A reviewed line
// whose net pay moves is opened for review again. Requires a transaction; the
// caller checks the period is open.
func RefreshPeriodDeductions(ctx context.Context, qtx *db.Queries, period *db.PayrollPeriod) ([]LineRefreshResult, error) {
	lines, err := qtx.ListPayrollLinesForRefresh(ctx, period.ID)
	if err != nil {
		return nil, err
	}
	mult, err := LoadMultipliers(ctx, qtx)
	if err != nil {
		return nil, err
	}
	out := make([]LineRefreshResult, 0, len(lines))
	for _, l := range lines {
		d, err := DeriveLineDeductions(ctx, qtx, l.EmployeeID, l.BranchID, period.StartDate, period.EndDate, l.DailyRate, l.OvertimeHourlyRate)
		if err != nil {
			return nil, err
		}
		calc := CalcLine(CalcLineInput{
			BaseSalary:              l.BaseSalary,
			DailyRate:               l.DailyRate,
			OvertimeDays:            numericToFloat(l.OvertimeDays),
			OvertimeHours:           numericToFloat(l.OvertimeHours),
			OvertimeHourlyRate:      l.OvertimeHourlyRate,
			PublicHolidayDays:       numericToFloat(l.PublicHolidayDays),
			PublicHolidayRate:       l.PublicHolidayRate,
			OvertimeMultiplier:      mult.Overtime,
			HolidayMultiplier:       mult.Holiday,
			AllowanceTotal:          l.AllowanceTotal,
			BonusTotal:              l.BonusTotal,
			ComponentDeductionTotal: l.ComponentDeductionTotal,
			KasbonDeduction:         l.KasbonDeduction,
			UnpaidLeaveDeduction:    d.UnpaidLeaveDeduction,
			HalfDayDeduction:        d.HalfDayDeduction,
			AttendanceCutDeduction:  d.AttendanceCutDeduction,
		})
		net := calc.NetPay
		res := LineRefreshResult{
			LineID: l.ID, EmployeeID: l.EmployeeID, EmployeeName: l.EmployeeName,
			NetBefore: l.NetPay, NetAfter: net,
		}

		same := l.OvertimeAmount == calc.OvertimeAmount &&
			l.OvertimeHourlyAmount == calc.OvertimeHourlyAmount &&
			l.PublicHolidayAmount == calc.PublicHolidayAmount &&
			l.GrossPay == calc.GrossPay &&
			l.UnpaidLeaveDays == int32(d.UnpaidLeaveDays) &&
			l.UnpaidLeaveDeduction == d.UnpaidLeaveDeduction &&
			l.AlphaUnpaidDays == int32(d.AlphaUnpaidDays) &&
			l.AlphaDeduction == d.AlphaDeduction &&
			l.HalfDayDeduction == d.HalfDayDeduction &&
			l.AttendanceCutMinutes == int32(d.AttendanceCutMinutes) &&
			l.AttendanceCutDeduction == d.AttendanceCutDeduction &&
			l.NetPay == net
		if !same {
			if err := qtx.UpdatePayrollLineDeductions(ctx, &db.UpdatePayrollLineDeductionsParams{
				OvertimeAmount:         calc.OvertimeAmount,
				OvertimeHourlyAmount:   calc.OvertimeHourlyAmount,
				PublicHolidayAmount:    calc.PublicHolidayAmount,
				GrossPay:               calc.GrossPay,
				UnpaidLeaveDays:        int32(d.UnpaidLeaveDays),
				UnpaidLeaveDeduction:   d.UnpaidLeaveDeduction,
				AlphaUnpaidDays:        int32(d.AlphaUnpaidDays),
				AlphaDeduction:         d.AlphaDeduction,
				HalfDayHours:           NumericFromFloat(d.HalfDayHours),
				HalfDayDeduction:       d.HalfDayDeduction,
				AttendanceCutMinutes:   int32(d.AttendanceCutMinutes),
				AttendanceCutDeduction: d.AttendanceCutDeduction,
				NetPay:                 net,
				ID:                     l.ID,
			}); err != nil {
				return nil, err
			}
			if l.Reviewed && res.Changed() {
				if _, err := qtx.UnreviewPayrollLine(ctx, l.ID); err != nil {
					return nil, err
				}
				res.Unreviewed = true
			}
		}
		out = append(out, res)
	}
	return out, nil
}
