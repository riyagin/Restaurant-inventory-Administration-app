package service

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Overtime on payroll lines that are already generated.
//
// A line's overtime_hours starts as the employee's approved overtime-request
// hours in the period, and the reviewer may correct it. The line also keeps
// overtime_request_hours, the approved total it was last synced to (migration
// 108), so overtime_hours − overtime_request_hours is the reviewer's own
// correction. Syncing moves the hours by the change in approved hours only:
// a request approved after generation reaches the line, a cancelled one leaves
// it, and the correction stays.
//
// Triggers: approving (single or bulk), cancelling or deleting a request and
// changing an employee's overtime multiplier re-price the employee's open lines
// at once (ResyncOvertimeOnOpenLines); "Perbarui Potongan" syncs every line of
// the period (RefreshPeriodDeductions); regenerating a line keeps the overtime
// days and the hour correction (KeptOvertime). Closed periods never move.

// OvertimeAmounts prices day- and hour-based overtime, as CalcLine does.
func OvertimeAmounts(days, hours float64, dailyRate, hourlyRate int64, multiplier float64) (dayAmount, hourAmount int64) {
	return roundHalfUp(days * float64(dailyRate) * multiplier),
		roundHalfUp(hours * float64(hourlyRate) * multiplier)
}

// SyncedOvertimeHours applies a new approved total to a line's hours: the hours
// move by approved − synced, never below zero. Rounded to the column's two
// decimals so a sync that changes nothing compares equal.
func SyncedOvertimeHours(hours, synced, approved float64) float64 {
	return round2(math.Max(0, hours+approved-synced))
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// ApprovedOvertimeHours is the employee's approved overtime-request hours in
// [from, to], the figure a line's hours are seeded from.
func ApprovedOvertimeHours(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, from, to time.Time) (float64, error) {
	return qtx.SumOvertimeHoursForEmployee(ctx, &db.SumOvertimeHoursForEmployeeParams{
		EmployeeID: employeeID,
		Date:       pgtype.Date{Time: dateOnly(from), Valid: true},
		Date_2:     pgtype.Date{Time: dateOnly(to), Valid: true},
	})
}

// KeptOvertime is the reviewer's overtime input carried over when a line is
// regenerated: overtime days (entered by hand only) and the correction made
// to the request-seeded hours.
type KeptOvertime struct {
	Days            float64
	HoursCorrection float64
}

// KeptOvertimeFromLine reads the overtime input a regenerate must keep.
func KeptOvertimeFromLine(l *db.PayrollLine) KeptOvertime {
	return KeptOvertime{
		Days:            numericToF(l.OvertimeDays),
		HoursCorrection: round2(numericToF(l.OvertimeHours) - numericToF(l.OvertimeRequestHours)),
	}
}

// Hours is the regenerated line's hours: today's approved total plus the kept
// correction, never below zero.
func (k KeptOvertime) Hours(approved float64) float64 {
	return round2(math.Max(0, approved+k.HoursCorrection))
}

// ResyncOvertimeOnOpenLines re-prices the overtime of the employee's lines in
// open periods: hours synced to the approved requests, amounts at the
// employee's current multiplier and the line's frozen daily and hourly rates.
// Gross and net move by the change; a reviewed line whose net moves is opened
// for review again. Returns how many lines changed. Requires a transaction.
func ResyncOvertimeOnOpenLines(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID) (int, error) {
	lines, err := qtx.ListOpenPayrollLinesForEmployee(ctx, employeeID)
	if err != nil || len(lines) == 0 {
		return 0, err
	}
	mult, err := LoadMultipliers(ctx, qtx)
	if err != nil {
		return 0, err
	}
	if mult, err = mult.ForEmployee(ctx, qtx, employeeID); err != nil {
		return 0, err
	}
	changed := 0
	for _, l := range lines {
		approved, err := ApprovedOvertimeHours(ctx, qtx, employeeID, l.PeriodStart.Time, l.PeriodEnd.Time)
		if err != nil {
			return changed, err
		}
		synced := numericToF(l.OvertimeRequestHours)
		hours := SyncedOvertimeHours(numericToF(l.OvertimeHours), synced, approved)
		dayAmt, hourAmt := OvertimeAmounts(numericToF(l.OvertimeDays), hours, l.DailyRate, l.OvertimeHourlyRate, mult.Overtime)

		if hours == round2(numericToF(l.OvertimeHours)) && round2(approved) == round2(synced) &&
			dayAmt == l.OvertimeAmount && hourAmt == l.OvertimeHourlyAmount {
			continue
		}
		gross := l.GrossPay - l.OvertimeAmount - l.OvertimeHourlyAmount + dayAmt + hourAmt
		net := NetPay(gross, l.ComponentDeductionTotal, l.KasbonDeduction, l.UnpaidLeaveDeduction, l.HalfDayDeduction, l.AttendanceCutDeduction)
		if err := qtx.UpdatePayrollLineOvertime(ctx, &db.UpdatePayrollLineOvertimeParams{
			OvertimeHours:        NumericFromFloat(hours),
			OvertimeRequestHours: NumericFromFloat(approved),
			OvertimeAmount:       dayAmt,
			OvertimeHourlyAmount: hourAmt,
			GrossPay:             gross,
			NetPay:               net,
			ID:                   l.ID,
		}); err != nil {
			return changed, err
		}
		if l.Reviewed && net != l.NetPay {
			if _, err := qtx.UnreviewPayrollLine(ctx, l.ID); err != nil {
				return changed, err
			}
		}
		changed++
	}
	return changed, nil
}
