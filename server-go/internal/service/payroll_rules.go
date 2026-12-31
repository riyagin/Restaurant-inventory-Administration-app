package service

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Payroll rules (Dec 2026, migration 103).
//
//   - A full month pays the base salary, whatever the period length. Every day
//     added or cut — unpaid leave, uncovered Alpha, overtime days, the pay of
//     the minutes lost to lateness, allowance days not taken — is priced at
//     base / 26 (StandardWorkingDays).
//   - The period's leave allowance (4, a Saturday/Sunday costing 2) that was not
//     used — by leave or by Alpha — is paid out at the daily wage, as part of
//     gross pay (UnusedLeavePay).
//   - Uang makan is paid in cash day by day and never enters gross / net.
//   - Every cut on a line can be overridden by hand during review, with a note
//     (payroll_line_adjustments). A kasbon cut lower than what is due moves the
//     rest to the next month's installment at close (SettleKasbonForLine).

// StandardWorkingDays divides the base salary into the daily wage.
const StandardWorkingDays = 26

// DailyRateFromBase is the daily wage: base / 26, half-up to the rupiah.
func DailyRateFromBase(base int64) int64 {
	return ComputeDailyRate(base, StandardWorkingDays)
}

// UnusedLeaveDays is what is left of the allowance after leave and Alpha.
func UnusedLeaveDays(quota, leaveUsed, alphaUsed int) int {
	return max(quota-leaveUsed-alphaUsed, 0)
}

// UnusedLeavePay returns the allowance days of the period labelled periodMonth
// that were not used, and their pay at dailyRate. Only an employee who worked
// the whole period under payroll is paid out: someone who joined during it, or
// spent part of it on probation (paid daily in cash), gets nothing, since their
// allowance was not theirs for the whole period.
func UnusedLeavePay(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, periodMonth, start time.Time, pw ProbationWindow, dailyRate int64) (int, int64, error) {
	if pw.ProbationDays > 0 {
		return 0, 0, nil
	}
	if row, err := qtx.GetEmployeeProbationWindow(ctx, employeeID); err == nil {
		if row.JoinDate.Valid && dateOnly(row.JoinDate.Time).After(dateOnly(start)) {
			return 0, 0, nil
		}
	} else if !isNoRows(err) {
		return 0, 0, err
	}
	am, err := AlphaForMonth(ctx, qtx, employeeID, periodMonth)
	if err != nil {
		return 0, 0, err
	}
	days := UnusedLeaveDays(am.Quota, am.LeaveUsed, am.AlphaUsed())
	return days, int64(days) * dailyRate, nil
}

// ── Cut overrides ────────────────────────────────────────────────────────────

// Kinds of cut a reviewer may override (payroll_line_adjustments.kind).
const (
	AdjustKasbon        = "kasbon"
	AdjustUnpaidLeave   = "unpaid_leave"
	AdjustHalfDay       = "half_day"
	AdjustAttendanceCut = "attendance_cut"
)

// ValidAdjustKind reports whether kind is one of the overridable cuts.
func ValidAdjustKind(kind string) bool {
	switch kind {
	case AdjustKasbon, AdjustUnpaidLeave, AdjustHalfDay, AdjustAttendanceCut:
		return true
	}
	return false
}

// ErrAdjustmentNote is returned when an override has no reason.
var ErrAdjustmentNote = errors.New("alasan perubahan potongan wajib diisi")

// ErrKasbonOverOutstanding is returned when a kasbon cut exceeds what is owed.
var ErrKasbonOverOutstanding = errors.New("potongan kasbon melebihi sisa kasbon karyawan")

// LineCuts are the four overridable cuts of a line.
type LineCuts struct {
	Kasbon, UnpaidLeave, HalfDay, AttendanceCut int64
}

// Get returns the cut of a kind.
func (c LineCuts) Get(kind string) int64 {
	switch kind {
	case AdjustKasbon:
		return c.Kasbon
	case AdjustUnpaidLeave:
		return c.UnpaidLeave
	case AdjustHalfDay:
		return c.HalfDay
	case AdjustAttendanceCut:
		return c.AttendanceCut
	}
	return 0
}

// Set replaces the cut of a kind.
func (c *LineCuts) Set(kind string, v int64) {
	switch kind {
	case AdjustKasbon:
		c.Kasbon = v
	case AdjustUnpaidLeave:
		c.UnpaidLeave = v
	case AdjustHalfDay:
		c.HalfDay = v
	case AdjustAttendanceCut:
		c.AttendanceCut = v
	}
}

// ApplyOverrides returns the cuts in force: an override replaces the
// calculated figure of its kind.
func ApplyOverrides(calc LineCuts, overrides map[string]int64) LineCuts {
	out := calc
	for k, v := range overrides {
		out.Set(k, v)
	}
	return out
}

// LineOverrides loads a line's overrides as kind → amount.
func LineOverrides(ctx context.Context, qtx *db.Queries, lineID pgtype.UUID) (map[string]int64, error) {
	rows, err := qtx.ListPayrollLineAdjustments(ctx, lineID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.Kind] = r.Amount
	}
	return out, nil
}

// SetLineAdjustmentInput is one reviewer override; Clear removes it instead.
type SetLineAdjustmentInput struct {
	Kind      string
	Amount    int64
	Note      string
	Clear     bool
	UpdatedBy pgtype.UUID
}

// SetLineAdjustment writes or clears an override on an open line and
// recomputes its net pay. calculated is the system's figure for the kind (the
// line's own value when no override exists yet). Clearing restores the
// calculated figure. A reviewed line whose net pay moves is opened for review
// again. Requires a transaction.
func SetLineAdjustment(ctx context.Context, qtx *db.Queries, line *db.PayrollLine, periodMonth time.Time, in SetLineAdjustmentInput) (*db.PayrollLine, error) {
	if !ValidAdjustKind(in.Kind) {
		return nil, errors.New("jenis potongan tidak dikenal")
	}
	cur := LineCuts{
		Kasbon: line.KasbonDeduction, UnpaidLeave: line.UnpaidLeaveDeduction,
		HalfDay: line.HalfDayDeduction, AttendanceCut: line.AttendanceCutDeduction,
	}
	// The system's figure: the stored calculated amount when already overridden.
	calculated := cur.Get(in.Kind)
	rows, err := qtx.ListPayrollLineAdjustments(ctx, line.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Kind == in.Kind {
			calculated = r.CalculatedAmount
		}
	}

	if in.Clear {
		if err := qtx.DeletePayrollLineAdjustment(ctx, &db.DeletePayrollLineAdjustmentParams{
			PayrollLineID: line.ID, Kind: in.Kind,
		}); err != nil {
			return nil, err
		}
		cur.Set(in.Kind, calculated)
	} else {
		if in.Amount < 0 {
			return nil, errors.New("potongan tidak boleh negatif")
		}
		if in.Note == "" {
			return nil, ErrAdjustmentNote
		}
		if in.Kind == AdjustKasbon {
			owed, err := qtx.SumOutstandingInstallmentsForEmployee(ctx, line.EmployeeID)
			if err != nil {
				return nil, err
			}
			if in.Amount > owed {
				return nil, ErrKasbonOverOutstanding
			}
		}
		if _, err := qtx.UpsertPayrollLineAdjustment(ctx, &db.UpsertPayrollLineAdjustmentParams{
			PayrollLineID: line.ID, Kind: in.Kind, CalculatedAmount: calculated,
			Amount: in.Amount, Note: in.Note, UpdatedBy: in.UpdatedBy,
		}); err != nil {
			return nil, err
		}
		cur.Set(in.Kind, in.Amount)
	}

	net := NetPay(line.GrossPay, line.ComponentDeductionTotal, cur.Kasbon, cur.UnpaidLeave, cur.HalfDay, cur.AttendanceCut)
	updated, err := qtx.SetPayrollLineCuts(ctx, &db.SetPayrollLineCutsParams{
		KasbonDeduction:        cur.Kasbon,
		UnpaidLeaveDeduction:   cur.UnpaidLeave,
		HalfDayDeduction:       cur.HalfDay,
		AttendanceCutDeduction: cur.AttendanceCut,
		NetPay:                 net,
		ID:                     line.ID,
	})
	if err != nil {
		return nil, err
	}
	if line.Reviewed && net != line.NetPay {
		return qtx.UnreviewPayrollLine(ctx, line.ID)
	}
	return updated, nil
}

// ── Kasbon settlement at close ───────────────────────────────────────────────

// KasbonSettleStep is one change SettleKasbonPlan makes to an installment.
type KasbonSettleStep struct {
	InstallmentID pgtype.UUID
	KasbonID      pgtype.UUID
	// Deducted is how much of the installment this line repays (0 = none).
	Deducted int64
	// Remaining is what stays owed of it (moved to next month when it was due).
	Remaining int64
	Due       bool // due on or before the period month
}

// SettleKasbonPlan splits a line's kasbon cut over the installments: due ones
// first, in due order, then — when the cut is larger than what is due — future
// ones, in due order. Pure, so the arithmetic is unit-tested.
func SettleKasbonPlan(cut int64, due, future []*db.KasbonInstallment) []KasbonSettleStep {
	left := cut
	var out []KasbonSettleStep
	take := func(ins *db.KasbonInstallment, isDue bool) {
		d := min(left, ins.Amount)
		left -= d
		out = append(out, KasbonSettleStep{
			InstallmentID: ins.ID, KasbonID: ins.KasbonID,
			Deducted: d, Remaining: ins.Amount - d, Due: isDue,
		})
	}
	for _, ins := range due {
		take(ins, true)
	}
	for _, ins := range future {
		if left <= 0 {
			break
		}
		take(ins, false)
	}
	return out
}

// SettleKasbonForLine marks the kasbon installments a closed line repaid:
//
//   - a due installment fully cut is marked deducted, as before;
//   - one cut in part keeps the cut part (deducted) and the rest is added to
//     the kasbon's installment for the next month;
//   - one not cut at all moves whole to the next month;
//   - a cut larger than what is due repays future installments early: the part
//     taken is booked on this month's installment of that kasbon (deducted)
//     and the future installment shrinks by it, or is marked deducted when
//     taken whole.
//
// Kasbons left with nothing pending are resolved. Requires a transaction.
func SettleKasbonForLine(ctx context.Context, qtx *db.Queries, employeeID, lineID pgtype.UUID, periodMonth time.Time, cut int64) error {
	month := FirstOfMonth(periodMonth)
	next := month.AddDate(0, 1, 0)
	due, err := GetPendingInstallments(ctx, qtx, employeeID, month)
	if err != nil {
		return err
	}
	var future []*db.KasbonInstallment
	var dueSum int64
	for _, ins := range due {
		dueSum += ins.Amount
	}
	if cut > dueSum {
		future, err = qtx.ListFuturePendingInstallmentsForEmployee(ctx, &db.ListFuturePendingInstallmentsForEmployeeParams{
			EmployeeID: employeeID, DueMonth: pgtype.Date{Time: month, Valid: true},
		})
		if err != nil {
			return err
		}
	}
	touched := map[[16]byte]pgtype.UUID{}
	for _, st := range SettleKasbonPlan(cut, due, future) {
		touched[st.KasbonID.Bytes] = st.KasbonID
		switch {
		case st.Remaining == 0:
			if err := MarkInstallmentDeducted(ctx, qtx, st.InstallmentID, lineID); err != nil {
				return err
			}
		case st.Due:
			// Carry the uncut part to next month, keep the cut part here.
			if err := qtx.AddToKasbonInstallment(ctx, &db.AddToKasbonInstallmentParams{
				KasbonID: st.KasbonID, DueMonth: pgtype.Date{Time: next, Valid: true},
				Amount: st.Remaining, Status: "pending",
			}); err != nil {
				return err
			}
			if st.Deducted == 0 {
				if err := qtx.DeleteKasbonInstallment(ctx, st.InstallmentID); err != nil {
					return err
				}
				continue
			}
			if err := qtx.UpdateKasbonInstallmentAmount(ctx, &db.UpdateKasbonInstallmentAmountParams{
				Amount: st.Deducted, ID: st.InstallmentID,
			}); err != nil {
				return err
			}
			if err := MarkInstallmentDeducted(ctx, qtx, st.InstallmentID, lineID); err != nil {
				return err
			}
		default:
			// Early repayment of part of a future installment.
			if st.Deducted == 0 {
				continue
			}
			if err := qtx.UpdateKasbonInstallmentAmount(ctx, &db.UpdateKasbonInstallmentAmountParams{
				Amount: st.Remaining, ID: st.InstallmentID,
			}); err != nil {
				return err
			}
			if err := qtx.AddToKasbonInstallment(ctx, &db.AddToKasbonInstallmentParams{
				KasbonID: st.KasbonID, DueMonth: pgtype.Date{Time: month, Valid: true},
				Amount: st.Deducted, PayrollLineID: lineID, Status: "deducted",
			}); err != nil {
				return err
			}
		}
	}
	for _, id := range touched {
		if err := ResolveKasbonIfComplete(ctx, qtx, id); err != nil {
			return err
		}
	}
	return nil
}

// mealAllowanceName matches a uang makan component (same pattern as migration 104).
var mealAllowanceName = regexp.MustCompile(`(?i)uang\s*makan`)

// IsMealAllowanceName reports whether a wage component name is uang makan,
// which must be a daily_allowance: paid in cash, never part of gross / net.
func IsMealAllowanceName(name string) bool { return mealAllowanceName.MatchString(name) }
