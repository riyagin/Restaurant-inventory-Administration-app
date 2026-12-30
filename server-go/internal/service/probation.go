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

// Masa percobaan is paid in cash every day (migration 099), outside payroll.
//
//   - Each payment is one probation_daily_payments row and one journal entry:
//     Dr Beban Gaji - <cabang> / Cr Kas. Cancelling appends a reversal.
//   - Payroll must not pay those days a second time, so the base salary of a
//     line is prorated by the calendar days of the period that fall outside
//     probation, and the attendance-based cuts (leave, Alpha, half day, late /
//     early) only look at the days after probation: a probation day that was
//     not worked was simply not paid at the counter.
//
// A day is "inside probation" from the join date to employees.probation_end_date
// inclusive; that column outlives the transition to tetap / kontrak.

// SourceProbationPay is the journal source of a daily probation payment;
// source_id = probation_daily_payments.id.
const SourceProbationPay = "probation_pay"

// ProbationWindow is how a payroll period overlaps an employee's probation.
type ProbationWindow struct {
	PeriodDays    int       // calendar days in the period
	ProbationDays int       // of those, days inside probation (paid in cash)
	PaidFrom      time.Time // first day of the period payroll pays; after End when Full
}

// Full reports whether the whole period was probation.
func (w ProbationWindow) Full() bool { return w.ProbationDays >= w.PeriodDays }

// ComputeProbationWindow is the pure core of ProbationWindowForPeriod. joinDate
// and probationEnd may be zero (never on probation → no days excluded).
func ComputeProbationWindow(joinDate, probationEnd, start, end time.Time) ProbationWindow {
	start, end = dateOnly(start), dateOnly(end)
	w := ProbationWindow{PeriodDays: daysInclusive(start, end), PaidFrom: start}
	if probationEnd.IsZero() || w.PeriodDays <= 0 {
		return w
	}
	probationEnd = dateOnly(probationEnd)
	from := start
	if !joinDate.IsZero() && dateOnly(joinDate).After(from) {
		from = dateOnly(joinDate)
	}
	to := end
	if probationEnd.Before(to) {
		to = probationEnd
	}
	if to.Before(from) {
		return w // probation lies wholly outside the period
	}
	w.ProbationDays = daysInclusive(from, to)
	if probationEnd.Add(24 * time.Hour).After(w.PaidFrom) {
		w.PaidFrom = probationEnd.AddDate(0, 0, 1)
	}
	return w
}

func daysInclusive(from, to time.Time) int {
	if to.Before(from) {
		return 0
	}
	return int(to.Sub(from).Hours()/24+0.5) + 1
}

// ProbationWindowForPeriod reads the employee's probation days and overlaps
// them with [start, end].
func ProbationWindowForPeriod(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, start, end time.Time) (ProbationWindow, error) {
	row, err := qtx.GetEmployeeProbationWindow(ctx, employeeID)
	if err != nil {
		if isNoRows(err) {
			return ComputeProbationWindow(time.Time{}, time.Time{}, start, end), nil
		}
		return ProbationWindow{}, err
	}
	var join, probEnd time.Time
	if row.JoinDate.Valid {
		join = row.JoinDate.Time
	}
	if row.ProbationEndDate.Valid {
		probEnd = row.ProbationEndDate.Time
	}
	// Still on probation (an overdue decision included): every day up to the
	// period end is still paid daily.
	if row.EmploymentType == EmploymentTypeProbation && probEnd.Before(end) {
		probEnd = end
	}
	return ComputeProbationWindow(join, probEnd, start, end), nil
}

// ProratedBaseSalary is the base salary for the days of the period outside
// probation: base × (period days − probation days) ÷ period days, half-up.
func ProratedBaseSalary(base int64, w ProbationWindow) int64 {
	if w.ProbationDays <= 0 || w.PeriodDays <= 0 {
		return base
	}
	if w.Full() {
		return 0
	}
	return roundHalfUp(float64(base) * float64(w.PeriodDays-w.ProbationDays) / float64(w.PeriodDays))
}

// ErrNotInProbation: the date is outside the employee's probation days.
var ErrNotInProbation = errors.New("tanggal di luar masa percobaan karyawan")

// ProbationPayEntryDescription is the journal description of one payment.
func ProbationPayEntryDescription(employeeName string, date time.Time) string {
	return fmt.Sprintf("Upah harian masa percobaan %s %s", employeeName, date.Format("2006-01-02"))
}

// PostProbationPayment books a payment: Dr Beban Gaji - <cabang> / Cr Kas.
// Requires a transaction.
func PostProbationPayment(ctx context.Context, qtx *db.Queries, p *db.ProbationDailyPayment, employeeName, branchName string, actor uuid.UUID) (uuid.UUID, error) {
	cash, err := qtx.GetSystemAccountByNumber(ctx, pgtype.Int4{Int32: CashAccountNumber, Valid: true})
	if err != nil {
		return uuid.Nil, fmt.Errorf("akun sistem 'Kas' (%d) tidak ditemukan: %w", CashAccountNumber, err)
	}
	memo := "upah harian masa percobaan - " + employeeName
	return Post(ctx, qtx, Entry{
		Date:        p.PayDate.Time,
		SourceType:  SourceProbationPay,
		SourceID:    p.ID.Bytes,
		Description: ProbationPayEntryDescription(employeeName, p.PayDate.Time),
		CreatedBy:   actor,
		Lines: []Line{
			Dr(resolveWageAccount(ctx, qtx, p.BranchID, branchName), p.Amount).WithMemo(memo),
			Cr(cash.ID.Bytes, p.Amount).WithMemo(memo),
		},
	})
}

// ReverseProbationPayment appends the mirror of a payment's entry, dated
// today so a cancellation never reaches back into a reported period.
func ReverseProbationPayment(ctx context.Context, qtx *db.Queries, p *db.ProbationDailyPayment, employeeName, branchName string, actor uuid.UUID) (uuid.UUID, error) {
	cash, err := qtx.GetSystemAccountByNumber(ctx, pgtype.Int4{Int32: CashAccountNumber, Valid: true})
	if err != nil {
		return uuid.Nil, fmt.Errorf("akun sistem 'Kas' (%d) tidak ditemukan: %w", CashAccountNumber, err)
	}
	var reverses uuid.UUID
	if p.JournalEntryID.Valid {
		reverses = p.JournalEntryID.Bytes
	}
	memo := "pembatalan upah harian masa percobaan - " + employeeName
	return Post(ctx, qtx, Entry{
		Date:        TodayWIB(),
		SourceType:  SourceProbationPay,
		SourceID:    p.ID.Bytes,
		Description: "Pembatalan " + ProbationPayEntryDescription(employeeName, p.PayDate.Time),
		CreatedBy:   actor,
		ReversesID:  reverses,
		Lines: []Line{
			Cr(resolveWageAccount(ctx, qtx, p.BranchID, branchName), p.Amount).WithMemo(memo),
			Dr(cash.ID.Bytes, p.Amount).WithMemo(memo),
		},
	})
}
