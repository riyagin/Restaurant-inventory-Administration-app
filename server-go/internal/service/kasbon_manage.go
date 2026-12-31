package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Managing a kasbon after the fact (manager / superuser only, enforced by the
// routes). A pending or approved kasbon has moved no money, so editing it is
// the ordinary edit and cancelling it just changes the status. A processed
// kasbon has been disbursed and may be partly repaid:
//
//   - Editing it keeps every deducted installment as history. The new amount
//     must cover what was already repaid; the rest is the new schedule of
//     pending installments. A change of amount or fund source is booked as
//     one correcting entry (Dr old fund old amount, Cr new fund new amount,
//     Piutang Karyawan the difference), so the ledger reads as if the kasbon
//     had been disbursed right. Nothing left to repay → resolved.
//   - Cancelling it returns what is still owed to the fund source
//     (Dr fund source / Cr Piutang Karyawan) and drops the pending
//     installments; what payroll already deducted stays repaid.
//
// Either way, payroll lines of periods still open are brought in line
// (ResyncKasbonOnOpenLines), since they froze the kasbon cut at generation.

// CanManage reports whether a manager may still edit or cancel the kasbon.
func CanManage(status string) bool {
	return status == "pending" || status == "approved" || status == "processed"
}

// ErrKasbonReason is returned when a manager edit/cancel has no reason.
var ErrKasbonReason = errors.New("alasan wajib diisi")

// KasbonEdit is a manager's edit of a processed kasbon. Installments are the
// new pending schedule; it must sum to Amount minus what was already repaid.
type KasbonEdit struct {
	Amount              int64
	Details             string
	SendingMethod       string
	FundSourceAccountID pgtype.UUID
	Installments        []InstallmentInput
	Reason              string
	By                  pgtype.UUID
	Today               time.Time
}

// ValidateRescheduledInstallments checks a processed kasbon's new pending
// schedule: amounts > 0 summing to remaining, distinct months, none in a month
// already deducted, from the current month to MaxRepaymentMonths after it.
func ValidateRescheduledInstallments(remaining int64, today time.Time, deductedMonths []time.Time, ins []InstallmentInput) error {
	if remaining == 0 {
		if len(ins) != 0 {
			return errors.New("kasbon sudah lunas dengan nominal ini — cicilan tidak diperlukan")
		}
		return nil
	}
	if len(ins) < 1 || len(ins) > MaxRepaymentMonths {
		return fmt.Errorf("jumlah cicilan harus antara 1 dan %d", MaxRepaymentMonths)
	}
	taken := map[string]bool{}
	for _, m := range deductedMonths {
		taken[FirstOfMonth(m).Format("2006-01")] = true
	}
	cur := FirstOfMonth(today)
	var sum int64
	seen := map[string]bool{}
	for _, in := range ins {
		if in.Amount <= 0 {
			return errors.New("nominal cicilan harus lebih dari 0")
		}
		sum += in.Amount
		m := FirstOfMonth(in.DueMonth)
		key := m.Format("2006-01")
		if diff := monthsBetween(cur, m); diff < 0 || diff > MaxRepaymentMonths {
			return fmt.Errorf("bulan cicilan harus antara bulan ini dan %d bulan ke depan", MaxRepaymentMonths)
		}
		if seen[key] {
			return errors.New("bulan cicilan tidak boleh sama")
		}
		if taken[key] {
			return fmt.Errorf("cicilan %s sudah terpotong — pilih bulan lain", key)
		}
		seen[key] = true
	}
	if sum != remaining {
		return fmt.Errorf("total cicilan harus sama dengan sisa kasbon (%d)", remaining)
	}
	return nil
}

// CorrectionLines is the entry that turns a disbursement of oldAmount from
// oldFund into one of newAmount from newFund. Empty when nothing changed.
func CorrectionLines(oldFund, newFund, piutang uuid.UUID, oldAmount, newAmount int64) []Line {
	net := map[uuid.UUID]int64{}
	net[oldFund] += oldAmount  // Dr: the old disbursement is undone
	net[newFund] -= newAmount  // Cr: the right one is made
	net[piutang] += newAmount - oldAmount
	var out []Line
	for _, acc := range []uuid.UUID{oldFund, newFund, piutang} {
		if v, ok := net[acc]; ok && v != 0 {
			out = append(out, Line{AccountID: acc, Amount: v})
			delete(net, acc)
		}
	}
	return out
}

func piutangAccount(ctx context.Context, qtx *db.Queries) (uuid.UUID, error) {
	p, err := qtx.GetSystemAccountByNumber(ctx, pgtype.Int4{Int32: PiutangKaryawanAccountNumber, Valid: true})
	if err != nil || p == nil {
		return uuid.UUID{}, ErrPiutangAccountMissing
	}
	return p.ID.Bytes, nil
}

// EditProcessedKasbon applies a manager's edit to a processed kasbon.
// Requires a transaction.
func EditProcessedKasbon(ctx context.Context, qtx *db.Queries, k *db.Kasbon, in KasbonEdit) (*db.Kasbon, error) {
	if in.Reason == "" {
		return nil, ErrKasbonReason
	}
	sums, err := qtx.SumKasbonInstallmentsByStatus(ctx, k.ID)
	if err != nil {
		return nil, err
	}
	if in.Amount < sums.Deducted {
		return nil, fmt.Errorf("jumlah kasbon tidak boleh kurang dari yang sudah terpotong (%d)", sums.Deducted)
	}
	deductedMonths, err := qtx.ListDeductedInstallmentMonths(ctx, k.ID)
	if err != nil {
		return nil, err
	}
	months := make([]time.Time, 0, len(deductedMonths))
	for _, m := range deductedMonths {
		months = append(months, m.Time)
	}
	remaining := in.Amount - sums.Deducted
	if err := ValidateRescheduledInstallments(remaining, in.Today, months, in.Installments); err != nil {
		return nil, err
	}

	// Resolution month: the last installment, paid or not.
	resolution := FirstOfMonth(k.ResolutionMonth.Time)
	last := time.Time{}
	for _, m := range months {
		if m.After(last) {
			last = m
		}
	}
	for _, i := range in.Installments {
		if FirstOfMonth(i.DueMonth).After(last) {
			last = FirstOfMonth(i.DueMonth)
		}
	}
	if !last.IsZero() {
		resolution = FirstOfMonth(last)
	}

	updated, err := qtx.UpdateKasbon(ctx, &db.UpdateKasbonParams{
		Amount:              in.Amount,
		Details:             in.Details,
		SendingMethod:       in.SendingMethod,
		FundSourceAccountID: in.FundSourceAccountID,
		ResolutionMonth:     pgtype.Date{Time: resolution, Valid: true},
		ID:                  k.ID,
	})
	if err != nil {
		return nil, err
	}
	if err := qtx.DeletePendingKasbonInstallments(ctx, k.ID); err != nil {
		return nil, err
	}
	for _, i := range in.Installments {
		if _, err := qtx.CreateKasbonInstallment(ctx, &db.CreateKasbonInstallmentParams{
			KasbonID: k.ID, DueMonth: pgtype.Date{Time: FirstOfMonth(i.DueMonth), Valid: true}, Amount: i.Amount,
		}); err != nil {
			return nil, err
		}
	}

	piutang, err := piutangAccount(ctx, qtx)
	if err != nil {
		return nil, err
	}
	if lines := CorrectionLines(k.FundSourceAccountID.Bytes, in.FundSourceAccountID.Bytes, piutang, k.Amount, in.Amount); len(lines) > 0 {
		if _, err := Post(ctx, qtx, Entry{
			Date:        in.Today,
			SourceType:  SourceKasbon,
			SourceID:    k.ID.Bytes,
			Description: fmt.Sprintf("Koreksi kasbon %s: %s", k.KasbonNumber, in.Reason),
			CreatedBy:   in.By.Bytes,
			Lines:       lines,
		}); err != nil {
			return nil, err
		}
	}

	if remaining == 0 {
		if err := qtx.SetKasbonResolved(ctx, k.ID); err != nil {
			return nil, err
		}
		updated.Status = "resolved"
	}
	if err := ResyncKasbonOnOpenLines(ctx, qtx, k.EmployeeID); err != nil {
		return nil, err
	}
	return updated, nil
}

// CancelProcessedKasbon cancels a disbursed kasbon: the unpaid rest goes back
// to the fund source, the pending installments are dropped. Returns the amount
// returned. Requires a transaction.
func CancelProcessedKasbon(ctx context.Context, qtx *db.Queries, k *db.Kasbon, reason string, by pgtype.UUID, today time.Time) (*db.Kasbon, int64, error) {
	if reason == "" {
		return nil, 0, ErrKasbonReason
	}
	sums, err := qtx.SumKasbonInstallmentsByStatus(ctx, k.ID)
	if err != nil {
		return nil, 0, err
	}
	if sums.Pending > 0 {
		piutang, err := piutangAccount(ctx, qtx)
		if err != nil {
			return nil, 0, err
		}
		if _, err := Post(ctx, qtx, Entry{
			Date:        today,
			SourceType:  SourceKasbon,
			SourceID:    k.ID.Bytes,
			Description: fmt.Sprintf("Pembatalan kasbon %s: %s", k.KasbonNumber, reason),
			CreatedBy:   by.Bytes,
			Lines: []Line{
				Dr(k.FundSourceAccountID.Bytes, sums.Pending),
				Cr(piutang, sums.Pending),
			},
		}); err != nil {
			return nil, 0, err
		}
	}
	if err := qtx.DeletePendingKasbonInstallments(ctx, k.ID); err != nil {
		return nil, 0, err
	}
	updated, err := qtx.SetKasbonCancelled(ctx, k.ID)
	if err != nil {
		return nil, 0, err
	}
	if err := ResyncKasbonOnOpenLines(ctx, qtx, k.EmployeeID); err != nil {
		return nil, 0, err
	}
	return updated, sums.Pending, nil
}

// ResyncKasbonOnOpenLines re-derives the kasbon cut of the employee's lines in
// open periods from the installments now pending. A reviewer override stays in
// force, capped at what is still owed. Net pay follows; a reviewed line whose
// net moves is opened for review again. Requires a transaction.
func ResyncKasbonOnOpenLines(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID) error {
	lines, err := qtx.ListOpenPayrollLinesForEmployee(ctx, employeeID)
	if err != nil {
		return err
	}
	if len(lines) == 0 {
		return nil
	}
	owed, err := qtx.SumOutstandingInstallmentsForEmployee(ctx, employeeID)
	if err != nil {
		return err
	}
	for _, l := range lines {
		due, err := GetPendingInstallments(ctx, qtx, employeeID, l.PeriodMonth.Time)
		if err != nil {
			return err
		}
		var calc int64
		for _, i := range due {
			calc += i.Amount
		}
		kasbon := calc
		overrides, err := LineOverrides(ctx, qtx, l.ID)
		if err != nil {
			return err
		}
		if v, ok := overrides[AdjustKasbon]; ok {
			kasbon = min(v, owed)
			if kasbon != v {
				if _, err := qtx.UpsertPayrollLineAdjustment(ctx, &db.UpsertPayrollLineAdjustmentParams{
					PayrollLineID: l.ID, Kind: AdjustKasbon, CalculatedAmount: calc, Amount: kasbon,
					Note: adjustmentNote(ctx, qtx, l.ID) + " (dibatasi sisa kasbon)",
				}); err != nil {
					return err
				}
			} else if err := qtx.UpdatePayrollLineAdjustmentCalculated(ctx, &db.UpdatePayrollLineAdjustmentCalculatedParams{
				CalculatedAmount: calc, PayrollLineID: l.ID, Kind: AdjustKasbon,
			}); err != nil {
				return err
			}
		}
		if kasbon == l.KasbonDeduction {
			continue
		}
		net := NetPay(l.GrossPay, l.ComponentDeductionTotal, kasbon, l.UnpaidLeaveDeduction, l.HalfDayDeduction, l.AttendanceCutDeduction)
		if _, err := qtx.SetPayrollLineCuts(ctx, &db.SetPayrollLineCutsParams{
			KasbonDeduction: kasbon, UnpaidLeaveDeduction: l.UnpaidLeaveDeduction,
			HalfDayDeduction: l.HalfDayDeduction, AttendanceCutDeduction: l.AttendanceCutDeduction,
			NetPay: net, ID: l.ID,
		}); err != nil {
			return err
		}
		if l.Reviewed && net != l.NetPay {
			if _, err := qtx.UnreviewPayrollLine(ctx, l.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// adjustmentNote keeps an override's existing reason when only its figures move.
func adjustmentNote(ctx context.Context, qtx *db.Queries, lineID pgtype.UUID) string {
	rows, err := qtx.ListPayrollLineAdjustments(ctx, lineID)
	if err == nil {
		for _, r := range rows {
			if r.Kind == AdjustKasbon {
				return r.Note
			}
		}
	}
	return "kasbon diubah"
}
