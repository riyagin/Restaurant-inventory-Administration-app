package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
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
// The performance grade is re-resolved too (refreshLineGrade): the caller has
// just re-evaluated the period's scores, and a grade left frozen would keep
// paying a D for violations a correction already removed. When the tier moves,
// the line's grade-linked components are re-priced from its wage structure, as
// generation prices them; Service Charge shares are re-resolved on every
// refresh, since a colleague's new grade moves everyone's share.
//
// Overtime hours follow the approved overtime requests by the change since the
// last sync (SyncedOvertimeHours, service/payroll_overtime.go), so a request
// approved or cancelled after generation reaches the line and the reviewer's
// correction stays.
//
// The other inputs are kept as they stand: reviewer-entered overtime days,
// holiday days, components the grade does not touch (and grade-linked
// ones while the tier holds), kasbon, and the frozen daily, hourly and holiday
// rates. The amounts derived from them (overtime, holiday uang makan, gross,
// net) are recomputed with CalcLine and the current multipliers, exactly as
// reviewing the line does — so a line also picks up a change to how CalcLine
// prices it. To rebuild a line from scratch (new wage structure), regenerate it.
//
// Reviewer overrides of a cut (payroll_line_adjustments) stay in force: the
// refresh updates their calculated figure only. Allowance days not taken
// (UnusedLeavePay) are re-derived too.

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
	// Allowance days not taken and their pay (an addition, not a cut).
	UnusedLeaveDays   int
	UnusedLeaveAmount int64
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
	// GradeBefore/GradeAfter are the tier labels ("" = no score, paid in full).
	GradeBefore string `json:"grade_before"`
	GradeAfter  string `json:"grade_after"`
	// Unreviewed: the line had been reviewed and its net pay moved, so the
	// review was opened again — the reviewer signed off on other numbers.
	Unreviewed bool `json:"unreviewed"`
}

// Changed reports whether net pay or the grade moved.
func (r LineRefreshResult) Changed() bool {
	return r.NetBefore != r.NetAfter || r.GradeBefore != r.GradeAfter
}

// gradeRefresh is a line's re-resolved grade and the component totals it moves.
type gradeRefresh struct {
	Score                                          pgtype.Int4
	Label                                          pgtype.Text
	PayPercent                                     pgtype.Int4
	AllowanceTotal, BonusTotal, ComponentDeduction int64
}

// sameTier reports whether a frozen grade (label, percent) is the tier given.
func sameTier(label pgtype.Text, pct pgtype.Int4, tier *GradeTier) bool {
	l, p := gradeSnapshot(tier)
	return label == l && pct == p
}

// refreshLineGrade re-reads the line's score, resolves its tier and, where the
// tier moved, re-prices the line's grade-linked component snapshots from its
// wage structure exactly as GenerateLines does (rate × present days for
// per_present_day, × the tier's percentage for that component). Service Charge
// shares are always re-resolved. Totals move by the change in each touched
// snapshot, so amounts the grade does not decide stay as the reviewer left them.
func refreshLineGrade(ctx context.Context, qtx *db.Queries, l *db.ListPayrollLinesForRefreshRow, period *db.PayrollPeriod, grades GradeScale, sc *ServiceChargeResolver) (gradeRefresh, error) {
	g := gradeRefresh{
		Score:              l.PerformanceScore,
		Label:              l.PerformanceGrade,
		PayPercent:         l.GradePayPercent,
		AllowanceTotal:     l.AllowanceTotal,
		BonusTotal:         l.BonusTotal,
		ComponentDeduction: l.ComponentDeductionTotal,
	}

	var score pgtype.Int4
	if s, err := qtx.GetPerformanceScore(ctx, &db.GetPerformanceScoreParams{
		EmployeeID: l.EmployeeID, PeriodMonth: period.PeriodMonth,
	}); err == nil && s != nil {
		score = pgtype.Int4{Int32: s.Score, Valid: true}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return g, err
	}
	tier := grades.Resolve(score)
	tierMoved := !sameTier(l.PerformanceGrade, l.GradePayPercent, tier)
	g.Score = score
	g.Label, g.PayPercent = gradeSnapshot(tier)

	wageComps, err := qtx.ListEmployeeWageComponents(ctx, l.WageStructureID)
	if err != nil {
		return g, err
	}
	byID := make(map[[16]byte]*db.ListEmployeeWageComponentsRow, len(wageComps))
	var presentDays int32
	if tierMoved && anyPerPresentDay(wageComps) {
		presentDays, err = qtx.CountPresentDays(ctx, &db.CountPresentDaysParams{
			EmployeeID: l.EmployeeID, Date: period.StartDate, Date_2: period.EndDate,
		})
		if err != nil {
			return g, err
		}
	}
	for _, c := range wageComps {
		byID[c.WageComponentID.Bytes] = c
	}

	snaps, err := qtx.ListPayrollLineComponents(ctx, l.ID)
	if err != nil {
		return g, err
	}
	for _, s := range snaps {
		c, ok := byID[s.WageComponentID.Bytes]
		if !ok {
			continue // not on the line's wage structure: nothing to re-derive from
		}
		amt := s.Amount
		share, isPool, err := sc.Amount(ctx, l.BranchID, l.EmployeeID, c.WageComponentID)
		if err != nil {
			return g, err
		}
		switch {
		case isPool:
			amt = share
		case c.ComponentGradeLinked && tierMoved:
			amt = GradedComponentAmount(EffectiveComponentAmount(c.ComponentCalcMethod, c.Amount, presentDays),
				true, tier, c.WageComponentID)
		default:
			continue
		}
		if amt == s.Amount {
			continue
		}
		if err := qtx.UpdatePayrollLineComponentAmount(ctx, &db.UpdatePayrollLineComponentAmountParams{
			Amount: amt, ID: s.ID,
		}); err != nil {
			return g, err
		}
		delta := amt - s.Amount
		switch s.Type {
		case ComponentTypeAllowance:
			g.AllowanceTotal += delta
		case ComponentTypeBonus:
			g.BonusTotal += delta
		case ComponentTypeDeduction:
			g.ComponentDeduction += delta
		}
		// daily_allowance: paid in cash outside payroll, snapshot only.
	}
	return g, nil
}

// DeriveLineDeductions computes the attendance/leave deductions for one
// employee over [start, end] at the line's frozen rates, from the current
// records. GenerateLines and regenerateSingle compute the same figures inline.
func DeriveLineDeductions(ctx context.Context, qtx *db.Queries, employeeID, branchID pgtype.UUID, periodMonth, start, end pgtype.Date, dailyRate, hourlyRate int64) (LineDeductions, error) {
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

	d.UnusedLeaveDays, d.UnusedLeaveAmount, err = UnusedLeavePay(ctx, qtx, employeeID, periodMonth.Time, from, pw, dailyRate)
	if err != nil {
		return d, err
	}
	return d, nil
}

// RefreshPeriodDeductions re-derives the attendance/leave deductions and the
// performance grade of every line of an open period and writes the ones that
// changed. A reviewed line whose net pay moves is opened for review again.
// Requires a transaction; the caller checks the period is open and has run
// RefreshPeriodScores first, so the grade follows freshly evaluated scores.
func RefreshPeriodDeductions(ctx context.Context, qtx *db.Queries, period *db.PayrollPeriod) ([]LineRefreshResult, error) {
	lines, err := qtx.ListPayrollLinesForRefresh(ctx, period.ID)
	if err != nil {
		return nil, err
	}
	mult, err := LoadMultipliers(ctx, qtx)
	if err != nil {
		return nil, err
	}
	grades, err := LoadGradeScale(ctx, qtx)
	if err != nil {
		return nil, err
	}
	// Built after the scores were refreshed, so shares weigh the new grades.
	scPools, err := NewServiceChargeResolver(ctx, qtx, period)
	if err != nil {
		return nil, err
	}
	// Reviewer overrides of the cuts stay in force; only their calculated
	// figure follows the records (service/payroll_rules.go).
	adjRows, err := qtx.ListPayrollLineAdjustmentsForPeriod(ctx, period.ID)
	if err != nil {
		return nil, err
	}
	overridesBy := map[[16]byte]map[string]int64{}
	for _, a := range adjRows {
		m := overridesBy[a.PayrollLineID.Bytes]
		if m == nil {
			m = map[string]int64{}
			overridesBy[a.PayrollLineID.Bytes] = m
		}
		m[a.Kind] = a.Amount
	}

	out := make([]LineRefreshResult, 0, len(lines))
	for _, l := range lines {
		d, err := DeriveLineDeductions(ctx, qtx, l.EmployeeID, l.BranchID, period.PeriodMonth, period.StartDate, period.EndDate, l.DailyRate, l.OvertimeHourlyRate)
		if err != nil {
			return nil, err
		}
		overrides := overridesBy[l.ID.Bytes]
		for kind := range overrides {
			calc := LineCuts{Kasbon: l.KasbonDeduction, UnpaidLeave: d.UnpaidLeaveDeduction,
				HalfDay: d.HalfDayDeduction, AttendanceCut: d.AttendanceCutDeduction}.Get(kind)
			if kind == AdjustKasbon {
				continue // kasbon is not re-derived on refresh
			}
			if err := qtx.UpdatePayrollLineAdjustmentCalculated(ctx, &db.UpdatePayrollLineAdjustmentCalculatedParams{
				CalculatedAmount: calc, PayrollLineID: l.ID, Kind: kind,
			}); err != nil {
				return nil, err
			}
		}
		cuts := ApplyOverrides(LineCuts{Kasbon: l.KasbonDeduction, UnpaidLeave: d.UnpaidLeaveDeduction,
			HalfDay: d.HalfDayDeduction, AttendanceCut: d.AttendanceCutDeduction}, overrides)
		d.UnpaidLeaveDeduction = cuts.UnpaidLeave
		d.HalfDayDeduction = cuts.HalfDay
		d.AttendanceCutDeduction = cuts.AttendanceCut
		g, err := refreshLineGrade(ctx, qtx, l, period, grades, scPools)
		if err != nil {
			return nil, err
		}
		empMult, err := mult.ForEmployee(ctx, qtx, l.EmployeeID)
		if err != nil {
			return nil, err
		}
		approvedOT, err := ApprovedOvertimeHours(ctx, qtx, l.EmployeeID, period.StartDate.Time, period.EndDate.Time)
		if err != nil {
			return nil, err
		}
		prevHours := round2(numericToF(l.OvertimeHours))
		prevSynced := round2(numericToF(l.OvertimeRequestHours))
		otHours := SyncedOvertimeHours(prevHours, prevSynced, approvedOT)
		approvedOT = round2(approvedOT)
		calc := CalcLine(CalcLineInput{
			BaseSalary:              l.BaseSalary,
			DailyRate:               l.DailyRate,
			OvertimeDays:            numericToFloat(l.OvertimeDays),
			OvertimeHours:           otHours,
			OvertimeHourlyRate:      l.OvertimeHourlyRate,
			PublicHolidayDays:       numericToFloat(l.PublicHolidayDays),
			PublicHolidayRate:       l.PublicHolidayRate,
			OvertimeMultiplier:      empMult.Overtime,
			HolidayMultiplier:       mult.Holiday,
			AllowanceTotal:          g.AllowanceTotal,
			BonusTotal:              g.BonusTotal,
			ComponentDeductionTotal: g.ComponentDeduction,
			KasbonDeduction:         l.KasbonDeduction,
			UnpaidLeaveDeduction:    d.UnpaidLeaveDeduction,
			HalfDayDeduction:        d.HalfDayDeduction,
			AttendanceCutDeduction:  d.AttendanceCutDeduction,
			UnusedLeaveAmount:       d.UnusedLeaveAmount,
		})
		net := calc.NetPay
		res := LineRefreshResult{
			LineID: l.ID, EmployeeID: l.EmployeeID, EmployeeName: l.EmployeeName,
			NetBefore: l.NetPay, NetAfter: net,
			GradeBefore: l.PerformanceGrade.String, GradeAfter: g.Label.String,
		}

		same := prevHours == otHours && prevSynced == approvedOT &&
			l.AllowanceTotal == g.AllowanceTotal &&
			l.BonusTotal == g.BonusTotal &&
			l.ComponentDeductionTotal == g.ComponentDeduction &&
			l.PerformanceScore == g.Score &&
			l.PerformanceGrade == g.Label &&
			l.GradePayPercent == g.PayPercent &&
			l.OvertimeAmount == calc.OvertimeAmount &&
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
			l.UnusedLeaveDays == int32(d.UnusedLeaveDays) &&
			l.UnusedLeaveAmount == d.UnusedLeaveAmount &&
			l.NetPay == net
		if !same {
			if err := qtx.UpdatePayrollLineDeductions(ctx, &db.UpdatePayrollLineDeductionsParams{
				AllowanceTotal:          g.AllowanceTotal,
				OvertimeHours:           NumericFromFloat(otHours),
				OvertimeRequestHours:    NumericFromFloat(approvedOT),
				BonusTotal:              g.BonusTotal,
				ComponentDeductionTotal: g.ComponentDeduction,
				PerformanceScore:        g.Score,
				PerformanceGrade:        g.Label,
				GradePayPercent:         g.PayPercent,
				OvertimeAmount:          calc.OvertimeAmount,
				OvertimeHourlyAmount:    calc.OvertimeHourlyAmount,
				PublicHolidayAmount:     calc.PublicHolidayAmount,
				GrossPay:                calc.GrossPay,
				UnpaidLeaveDays:         int32(d.UnpaidLeaveDays),
				UnpaidLeaveDeduction:    d.UnpaidLeaveDeduction,
				AlphaUnpaidDays:         int32(d.AlphaUnpaidDays),
				AlphaDeduction:          d.AlphaDeduction,
				HalfDayHours:            NumericFromFloat(d.HalfDayHours),
				HalfDayDeduction:        d.HalfDayDeduction,
				AttendanceCutMinutes:    int32(d.AttendanceCutMinutes),
				AttendanceCutDeduction:  d.AttendanceCutDeduction,
				UnusedLeaveDays:         int32(d.UnusedLeaveDays),
				UnusedLeaveAmount:       d.UnusedLeaveAmount,
				NetPay:                  net,
				ID:                      l.ID,
			}); err != nil {
				return nil, err
			}
			if l.Reviewed && res.NetBefore != res.NetAfter {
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
