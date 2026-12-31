package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// PayslipHandler renders PDF payslips on demand from immutable payroll snapshots
// and manages the singleton hr_settings used for the company header. Payslip
// endpoints reject periods that are still 'open' with a 409 (data is not final yet).
type PayslipHandler struct {
	pool       *pgxpool.Pool
	queries    *db.Queries
	uploadsDir string
}

func NewPayslipHandler(pool *pgxpool.Pool, queries *db.Queries) *PayslipHandler {
	return &PayslipHandler{pool: pool, queries: queries}
}

// SetUploadsDir injects the uploads directory (server/uploads) used for the logo.
func (h *PayslipHandler) SetUploadsDir(dir string) {
	h.uploadsDir = dir
}

func (h *PayslipHandler) resolveUploadsDir() string {
	if h.uploadsDir != "" {
		return h.uploadsDir
	}
	return filepath.Join("..", "server", "uploads")
}

// monthLabelID renders a month as "Mei 2026" (Indonesian month names).
var idMonths = [...]string{
	"", "Januari", "Februari", "Maret", "April", "Mei", "Juni",
	"Juli", "Agustus", "September", "Oktober", "November", "Desember",
}

func monthLabelID(t time.Time) string {
	return fmt.Sprintf("%s %d", idMonths[int(t.Month())], t.Year())
}

func dateLabelID(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	short := [...]string{"", "Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}
	return fmt.Sprintf("%02d %s %d", t.Day(), short[int(t.Month())], t.Year())
}

func numericFloat(n pgtype.Numeric) float64 {
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return 0
	}
	return f.Float64
}

// trimDays formats a NUMERIC(5,2) day count without trailing zeros (2.00 -> "2",
// 1.50 -> "1.5").
func trimDays(n pgtype.Numeric) string {
	f := numericFloat(n)
	s := strconv.FormatFloat(f, 'f', -1, 64)
	return s
}

// formatCutHours renders a minute count as hours with at most two decimals
// (45 → "0.75", 120 → "2").
func formatCutHours(minutes int32) string {
	return strconv.FormatFloat(float64(minutes)/60, 'f', -1, 64)
}

// buildPayslipData assembles the DB-free PayslipData for a single line.
func (h *PayslipHandler) buildPayslipData(r *http.Request, lineID pgtype.UUID) (service.PayslipData, *db.GetPayrollLineForPayslipRow, error) {
	ctx := r.Context()
	var empty service.PayslipData

	line, err := h.queries.GetPayrollLineForPayslip(ctx, lineID)
	if err != nil {
		return empty, nil, err
	}

	components, _ := h.queries.ListPayrollLineComponents(ctx, lineID)

	settings, err := h.queries.GetHRSettings(ctx)
	if err != nil {
		return empty, line, err
	}

	logoPath := ""
	if settings.LogoPath.Valid && strings.TrimSpace(settings.LogoPath.String) != "" {
		p := filepath.Join(h.resolveUploadsDir(), settings.LogoPath.String)
		if _, statErr := os.Stat(p); statErr == nil {
			logoPath = p
		}
	}

	// Grade-linked components stay on the slip even when the grade pays them
	// nothing, so a forfeited Service Charge or Uang Kerajinan is visible
	// rather than silently missing.
	gradeLinked := map[[16]byte]bool{}
	if wcs, werr := h.queries.ListWageComponents(ctx); werr == nil {
		for _, wc := range wcs {
			gradeLinked[wc.ID.Bytes] = wc.GradeLinked
		}
	}
	anyGradeLinked := false

	// ── Earnings (PENDAPATAN) ──────────────────────────────────────────────────
	earnings := []service.PayslipLineItem{
		{Label: "Gaji Pokok", Amount: line.BaseSalary},
	}
	// daily_allowance components are collected separately: they were handed out in
	// cash during the month, so they belong on the slip but not in gross/net.
	var dailyPaid []service.PayslipLineItem
	for _, c := range components {
		switch c.Type {
		case service.ComponentTypeAllowance:
			earnings = append(earnings, service.PayslipLineItem{Label: c.Name, Amount: c.Amount})
			anyGradeLinked = anyGradeLinked || gradeLinked[c.WageComponentID.Bytes]
		case service.ComponentTypeBonus:
			if c.Amount != 0 || gradeLinked[c.WageComponentID.Bytes] {
				earnings = append(earnings, service.PayslipLineItem{Label: c.Name, Amount: c.Amount})
				anyGradeLinked = anyGradeLinked || gradeLinked[c.WageComponentID.Bytes]
			}
		case service.ComponentTypeDailyAllowance:
			if c.Amount != 0 {
				dailyPaid = append(dailyPaid, service.PayslipLineItem{
					Label: c.Name, Amount: c.Amount,
					Details: h.dailyAllowanceDetails(ctx, line, c),
				})
			}
		}
	}
	if line.OvertimeAmount != 0 {
		earnings = append(earnings, service.PayslipLineItem{
			Label:  fmt.Sprintf("Lembur (%s hari)", trimDays(line.OvertimeDays)),
			Amount: line.OvertimeAmount,
		})
	}
	if line.OvertimeHourlyAmount != 0 {
		earnings = append(earnings, service.PayslipLineItem{
			Label:  fmt.Sprintf("Lembur (%s jam)", trimDays(line.OvertimeHours)),
			Amount: line.OvertimeHourlyAmount,
		})
	}
	if line.UnusedLeaveAmount != 0 {
		earnings = append(earnings, service.PayslipLineItem{
			Label:  fmt.Sprintf("Jatah Libur Tidak Diambil (%d hari)", line.UnusedLeaveDays),
			Amount: line.UnusedLeaveAmount,
		})
	}
	// Holidays worked pay a normal day; their uang makan is doubled and the
	// extra is handed out in cash on the day, so it sits with the cash items.
	holidayDetails, weekendNote := h.holidayMealDetails(ctx, line)
	if line.PublicHolidayAmount != 0 {
		dailyPaid = append(dailyPaid, service.PayslipLineItem{
			Label:   fmt.Sprintf("Uang Makan Libur Nasional — tambahan (%s hari)", trimDays(line.PublicHolidayDays)),
			Amount:  line.PublicHolidayAmount,
			Details: holidayDetails,
		})
	} else if weekendNote != "" && len(dailyPaid) > 0 {
		// No weekday holiday worked, but a weekend one was: say why it earned
		// no extra, under the uang makan row.
		for i := range dailyPaid {
			if service.IsMealAllowanceName(dailyPaid[i].Label) {
				dailyPaid[i].Details = append(dailyPaid[i].Details, weekendNote)
				break
			}
		}
	}

	// ── Deductions (POTONGAN) ──────────────────────────────────────────────────
	var deductions []service.PayslipLineItem
	for _, c := range components {
		if c.Type == service.ComponentTypeDeduction && c.Amount != 0 {
			deductions = append(deductions, service.PayslipLineItem{Label: c.Name, Amount: c.Amount})
		}
	}
	// Kasbon: name the advance(s) and carry what is still owed. Read from the
	// installments themselves, so it works before the period is closed too.
	var kasbons []service.PayslipKasbon
	if line.KasbonDeduction != 0 {
		rows, kerr := h.queries.ListPayslipKasbons(ctx, &db.ListPayslipKasbonsParams{
			PayrollLineID: lineID,
			EmployeeID:    line.EmployeeID,
			DueMonth:      pgtype.Date{Time: service.FirstOfMonth(line.PeriodMonth.Time), Valid: true},
		})
		var nums []string
		if kerr == nil {
			for _, k := range rows {
				nums = append(nums, k.KasbonNumber)
				kasbons = append(kasbons, service.PayslipKasbon{
					Number: k.KasbonNumber, Amount: k.KasbonAmount, Deducted: k.Deducted, Remaining: k.Remaining,
				})
			}
		}
		label := "Kasbon"
		if len(nums) > 0 {
			label = "Kasbon (" + strings.Join(nums, ", ") + ")"
		}
		deductions = append(deductions, service.PayslipLineItem{Label: label, Amount: line.KasbonDeduction})
	}
	// unpaid_leave_* includes uncovered Alpha days; show that share on its own.
	var alphaDays int32
	var alphaAmount int64
	if a, aerr := h.queries.GetPayrollLineAlpha(ctx, lineID); aerr == nil {
		alphaDays, alphaAmount = a.AlphaUnpaidDays, a.AlphaDeduction
	}
	// Overridden in review: the leave/Alpha split no longer adds up, so the
	// cut in force is shown as one row.
	leaveOverridden := false
	if adj, aerr := h.queries.ListPayrollLineAdjustments(ctx, lineID); aerr == nil {
		for _, a := range adj {
			if a.Kind == service.AdjustUnpaidLeave {
				leaveOverridden = true
			}
		}
	}
	if leaveOverridden {
		if line.UnpaidLeaveDeduction != 0 {
			deductions = append(deductions, service.PayslipLineItem{
				Label:  fmt.Sprintf("Libur Tanpa Gaji / Alpha (%d hari, disesuaikan)", line.UnpaidLeaveDays),
				Amount: line.UnpaidLeaveDeduction,
			})
		}
		alphaAmount = 0
	} else if leave := line.UnpaidLeaveDeduction - alphaAmount; leave != 0 {
		deductions = append(deductions, service.PayslipLineItem{
			Label:  fmt.Sprintf("Libur Tanpa Gaji (%d hari)", line.UnpaidLeaveDays-alphaDays),
			Amount: leave,
		})
	}
	if alphaAmount != 0 {
		deductions = append(deductions, service.PayslipLineItem{
			Label:  fmt.Sprintf("Alpha, jatah libur habis (%d hari)", alphaDays),
			Amount: alphaAmount,
		})
	}
	if line.HalfDayDeduction != 0 {
		deductions = append(deductions, service.PayslipLineItem{
			Label:  fmt.Sprintf("Setengah Hari (%s jam)", trimDays(line.HalfDayHours)),
			Amount: line.HalfDayDeduction,
		})
	}
	if line.AttendanceCutDeduction != 0 {
		deductions = append(deductions, service.PayslipLineItem{
			Label:  fmt.Sprintf("Telat / Pulang Awal (%s jam)", formatCutHours(line.AttendanceCutMinutes)),
			Amount: line.AttendanceCutDeduction,
		})
	}

	totalDeduction := line.GrossPay - line.NetPay

	note := ""
	if line.ReviewNote.Valid {
		note = line.ReviewNote.String
	}

	data := service.PayslipData{
		CompanyName:    settings.CompanyName,
		Address:        settings.Address,
		LogoPath:       logoPath,
		PayslipFooter:  settings.PayslipFooter,
		EmployeeName:   line.EmployeeName,
		EmployeeCode:   line.EmployeeCode,
		Position:       textValue(line.PositionName),
		Branch:         textValue(line.BranchName),
		JoinDate:       dateLabelID(line.JoinDate.Time),
		PeriodLabel:    monthLabelID(line.PeriodMonth.Time),
		Earnings:       earnings,
		Deductions:     deductions,
		DailyPaid:      dailyPaid,
		TotalEarnings:  line.GrossPay,
		TotalDeduction: totalDeduction,
		NetPay:         line.NetPay,
		Note:           note,
		Kasbons:        kasbons,
		Performance:    h.payslipPerformance(ctx, lineID, line),
	}
	if data.Performance != nil {
		data.Performance.GradeLinked = anyGradeLinked
	}
	return data, line, nil
}

// payslipPerformance assembles the KINERJA table: the score and grade frozen on
// the line, and one dated row per violation (calendar month of the score,
// Kebijakan HRD III.1) and per day that cost pay (the line's payroll window),
// each with the times that made it an offense. The per-day pay figures come from
// the same functions payroll sums, so the rows add up to the POTONGAN lines. A
// read failure drops the block rather than the slip.
func (h *PayslipHandler) payslipPerformance(ctx context.Context, lineID pgtype.UUID, line *db.GetPayrollLineForPayslipRow) *service.PayslipPerformance {
	perf := &service.PayslipPerformance{Score: -1}
	pl, err := h.queries.GetPayrollLineByID(ctx, lineID)
	if err != nil {
		return nil
	}
	if pl.PerformanceScore.Valid {
		perf.Score = int(pl.PerformanceScore.Int32)
	}
	if g, err := h.queries.GetPayrollLineGrade(ctx, lineID); err == nil && g.PerformanceGrade.Valid {
		perf.Grade = g.PerformanceGrade.String
	}
	period, err := h.queries.GetPayrollPeriodByID(ctx, pl.PayrollPeriodID)
	if err != nil {
		return nil
	}
	// Points follow the payroll cut-off, so the score's window is normally the
	// pay window. They differ only on the period that switched from calendar
	// months to the cut-off (it starts the day after the previous period ended).
	pFrom, pTo, err := service.PointPeriodRangeFor(ctx, h.queries, line.PeriodMonth.Time)
	if err != nil {
		return nil
	}
	monthStart, monthEnd := pFrom, pTo.AddDate(0, 0, -1)
	from, to := period.StartDate.Time, period.EndDate.Time
	if !from.Equal(monthStart) || !to.Equal(monthEnd) {
		perf.WindowNote = fmt.Sprintf("Poin dihitung %s – %s; potongan gaji periode %s – %s",
			dateLabelID(monthStart), dateLabelID(monthEnd), dateLabelID(from), dateLabelID(to))
	}
	emp := line.EmployeeID
	pgd := func(t time.Time) pgtype.Date { return pgtype.Date{Time: t, Valid: true} }

	// Violations (points).
	vrows, err := h.queries.ListViolationDetailsForRange(ctx, &db.ListViolationDetailsForRangeParams{
		EmployeeID: emp, Date: pgd(monthStart), Date_2: pgd(monthEnd),
	})
	if err != nil {
		return nil
	}
	tsPtr := func(t pgtype.Timestamptz) *time.Time {
		if !t.Valid {
			return nil
		}
		v := t.Time
		return &v
	}
	violations := make([]service.OffenseViolation, 0, len(vrows))
	for _, v := range vrows {
		violations = append(violations, service.OffenseViolation{
			Date: v.Date.Time, Label: v.Label, RuleType: v.RuleType, Points: int(v.Points),
			CheckIn: tsPtr(v.CheckIn), CheckOut: tsPtr(v.CheckOut),
			LateMin: int(v.LateMinutes), EarlyMin: int(v.EarlyLeaveMinutes), LostMin: int(v.HalfDayLostMinutes),
		})
	}

	// Per-day pay cuts, only where the line actually charged that kind.
	var cuts []service.DayPayCut
	if pl.AttendanceCutDeduction != 0 {
		sched := service.DefaultSchedule()
		if e, err := h.queries.GetEmployeeByID(ctx, emp); err == nil {
			if ws, err := h.queries.GetWorkScheduleByBranch(ctx, e.BranchID); err == nil && ws != nil {
				sched = service.ScheduleFromRow(ws)
			}
		}
		if sum, err := service.AttendanceCutsForPeriod(ctx, h.queries, emp, from, to, pl.DailyRate, sched); err == nil {
			for _, d := range sum.Days {
				if t, err := time.Parse("2006-01-02", d.Date); err == nil && d.Amount > 0 {
					cuts = append(cuts, service.DayPayCut{Date: t, Kind: service.PayCutAttendance, Amount: d.Amount})
				}
			}
		}
	}
	if pl.HalfDayDeduction != 0 {
		if hrows, err := h.queries.ListHalfDaysForRange(ctx, &db.ListHalfDaysForRangeParams{
			EmployeeID: emp, Date: pgd(from), Date_2: pgd(to),
		}); err == nil {
			for _, r := range hrows {
				amt := (int64(r.HalfDayLostMinutes)*pl.OvertimeHourlyRate + 30) / 60
				cuts = append(cuts, service.DayPayCut{Date: r.Date.Time, Kind: service.PayCutHalfDay, Amount: amt})
			}
		}
	}
	if pl.UnpaidLeaveDeduction != 0 {
		if days, err := service.LeavePayCutDays(ctx, h.queries, emp, from, to, pl.DailyRate); err == nil {
			for _, d := range days {
				note := ""
				if d.Weight > 1 {
					note = fmt.Sprintf("%s, %d× gaji harian", weekdayID(d.Date), d.Weight)
				}
				cuts = append(cuts, service.DayPayCut{Date: d.Date, Kind: service.PayCutLeave, Amount: d.Amount, Note: note})
			}
		}
		if days, err := service.AlphaPayCutDays(ctx, h.queries, emp, from, to); err == nil {
			for _, d := range days {
				note := ""
				if d.Cost > 1 {
					note = fmt.Sprintf("%s, %d× gaji harian", weekdayID(d.Date), d.Cost)
				}
				cuts = append(cuts, service.DayPayCut{Date: d.Date, Kind: service.PayCutAlpha, Amount: int64(d.Cost) * pl.DailyRate, Note: note})
			}
		}
	}
	perf.Rows = service.BuildPayslipOffenses(violations, cuts)
	return perf
}

// weekdayID names a day in Indonesian ("Sabtu").
func weekdayID(t time.Time) string {
	return [...]string{"Minggu", "Senin", "Selasa", "Rabu", "Kamis", "Jumat", "Sabtu"}[t.Weekday()]
}

func textValue(t pgtype.Text) string {
	if t.Valid {
		return t.String
	}
	return ""
}

// RenderPayslipPDF renders one line's slip whatever its period status, through
// the same assembly as the download endpoints. For tools (cmd/sample-payslips);
// the HTTP endpoints keep refusing open periods.
func (h *PayslipHandler) RenderPayslipPDF(r *http.Request, lineID pgtype.UUID) ([]byte, error) {
	data, _, err := h.buildPayslipData(r, lineID)
	if err != nil {
		return nil, err
	}
	return service.BuildPayslipPDF(data)
}

// DownloadPayslip — GET /api/hr/payroll/lines/:id/payslip
func (h *PayslipHandler) DownloadPayslip(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	pgID := pgtype.UUID{Bytes: id, Valid: true}

	data, line, err := h.buildPayslipData(r, pgID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "baris penggajian tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal menyiapkan data slip gaji")
		return
	}
	if line.PeriodStatus == "open" {
		respondError(w, http.StatusConflict, "slip gaji hanya tersedia untuk periode yang sudah ditutup")
		return
	}

	pdfBytes, err := service.BuildPayslipPDF(data)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal membuat PDF slip gaji")
		return
	}

	filename := fmt.Sprintf("slip-gaji-%s-%s.pdf", line.EmployeeCode, line.PeriodMonth.Time.Format("2006-01"))
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	_, _ = w.Write(pdfBytes)
}

// DownloadPeriodPayslips — GET /api/hr/payroll/periods/:id/payslips
// Streams a single PDF holding every payslip in the period, two per A4-landscape
// page so each sheet cuts into two A5-portrait slips. Rejects open periods (409).
func (h *PayslipHandler) DownloadPeriodPayslips(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	ctx := r.Context()
	pgID := pgtype.UUID{Bytes: id, Valid: true}

	period, err := h.queries.GetPayrollPeriodByID(ctx, pgID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "periode penggajian tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil periode penggajian")
		return
	}
	if period.Status == "open" {
		respondError(w, http.StatusConflict, "slip gaji hanya tersedia untuk periode yang sudah ditutup")
		return
	}

	lines, err := h.queries.ListPayrollLinesForPeriod(ctx, &db.ListPayrollLinesForPeriodParams{
		PayrollPeriodID: pgID,
		Q:               "",
		Sort:            "name",
		Order:           "asc",
	})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil baris penggajian")
		return
	}
	if len(lines) == 0 {
		respondError(w, http.StatusNotFound, "tidak ada baris penggajian pada periode ini")
		return
	}

	monthStr := period.PeriodMonth.Time.Format("2006-01")
	slips := make([]service.PayslipData, 0, len(lines))
	for _, l := range lines {
		data, _, derr := h.buildPayslipData(r, l.ID)
		if derr != nil {
			continue
		}
		slips = append(slips, data)
	}
	if len(slips) == 0 {
		respondError(w, http.StatusInternalServerError, "gagal menyiapkan data slip gaji")
		return
	}

	pdfBytes, err := service.BuildPayslipSheetPDF(slips)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal membuat PDF slip gaji")
		return
	}

	filename := fmt.Sprintf("slip-gaji-periode-%s.pdf", monthStr)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	_, _ = w.Write(pdfBytes)
}

// ── HR Settings ───────────────────────────────────────────────────────────────

// GetSettings — GET /api/hr/settings
func (h *PayslipHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := h.queries.GetHRSettings(r.Context())
	if errors.Is(err, pgx.ErrNoRows) {
		// Singleton row missing (e.g. deleted). Return defaults instead of 500 so
		// the settings page loads; UpdateSettings will re-create the row on save.
		respondJSON(w, http.StatusOK, &db.HrSetting{
			ID:                 1,
			AbsenceGraceDays:   4,
			SignatoryPosition:  "Direktur",
			DocNumberFormat:    service.DefaultDocNumberFormat,
			DocNumberCounter:   1,
			DocProbationMonths: 3,
		})
		return
	}
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil pengaturan HR")
		return
	}
	respondJSON(w, http.StatusOK, settings)
}

type hrSettingsBody struct {
	CompanyName      string `json:"company_name"`
	Address          string `json:"address"`
	PayslipFooter    string `json:"payslip_footer"`
	AbsenceGraceDays *int32 `json:"absence_grace_days"`

	// Defaults for generated HR documents. All optional: a nil pointer keeps the
	// stored value, so a client that only knows about the payslip fields (or only
	// about the document fields) can PUT its own subset without clearing the rest.
	CompanyPhone        *string `json:"company_phone"`
	CompanyEmail        *string `json:"company_email"`
	CompanyCity         *string `json:"company_city"`
	SignatoryName       *string `json:"signatory_name"`
	SignatoryPosition   *string `json:"signatory_position"`
	SignatoryNationalID *string `json:"signatory_national_id"`
	DocNumberFormat     *string `json:"doc_number_format"`
	DocNumberCounter    *int32  `json:"doc_number_counter"`
	DocWorkingHours     *string `json:"doc_working_hours"`
	DocPaymentInfo      *string `json:"doc_payment_info"`
	DocProbationMonths  *int32  `json:"doc_probation_months"`
}

// UpdateSettings — PUT /api/hr/settings
func (h *PayslipHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body hrSettingsBody
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}

	// Start from whatever is stored (or the schema defaults when no row exists
	// yet) so every optional field left out of the request survives the write.
	params := db.UpdateHRSettingsParams{
		AbsenceGraceDays:   4,
		SignatoryPosition:  "Direktur",
		DocNumberFormat:    service.DefaultDocNumberFormat,
		DocNumberCounter:   1,
		DocProbationMonths: 3,
	}
	if current, err := h.queries.GetHRSettings(r.Context()); err == nil && current != nil {
		params = db.UpdateHRSettingsParams{
			AbsenceGraceDays:    current.AbsenceGraceDays,
			CompanyPhone:        current.CompanyPhone,
			CompanyEmail:        current.CompanyEmail,
			CompanyCity:         current.CompanyCity,
			SignatoryName:       current.SignatoryName,
			SignatoryPosition:   current.SignatoryPosition,
			SignatoryNationalID: current.SignatoryNationalID,
			DocNumberFormat:     current.DocNumberFormat,
			DocNumberCounter:    current.DocNumberCounter,
			DocWorkingHours:     current.DocWorkingHours,
			DocPaymentInfo:      current.DocPaymentInfo,
			DocProbationMonths:  current.DocProbationMonths,
		}
	}

	params.CompanyName = strings.TrimSpace(body.CompanyName)
	params.Address = strings.TrimSpace(body.Address)
	params.PayslipFooter = strings.TrimSpace(body.PayslipFooter)

	if body.AbsenceGraceDays != nil {
		if *body.AbsenceGraceDays < 0 {
			respondError(w, http.StatusBadRequest, "toleransi absen tidak boleh negatif")
			return
		}
		params.AbsenceGraceDays = *body.AbsenceGraceDays
	}

	assignText := func(dst *string, src *string) {
		if src != nil {
			*dst = strings.TrimSpace(*src)
		}
	}
	assignText(&params.CompanyPhone, body.CompanyPhone)
	assignText(&params.CompanyEmail, body.CompanyEmail)
	assignText(&params.CompanyCity, body.CompanyCity)
	assignText(&params.SignatoryName, body.SignatoryName)
	assignText(&params.SignatoryPosition, body.SignatoryPosition)
	assignText(&params.SignatoryNationalID, body.SignatoryNationalID)
	assignText(&params.DocNumberFormat, body.DocNumberFormat)
	assignText(&params.DocWorkingHours, body.DocWorkingHours)
	assignText(&params.DocPaymentInfo, body.DocPaymentInfo)

	if params.DocNumberFormat == "" {
		params.DocNumberFormat = service.DefaultDocNumberFormat
	}

	if body.DocNumberCounter != nil {
		if *body.DocNumberCounter < 1 {
			respondError(w, http.StatusBadRequest, "nomor urut dokumen minimal 1")
			return
		}
		params.DocNumberCounter = *body.DocNumberCounter
	}
	if body.DocProbationMonths != nil {
		if *body.DocProbationMonths < 0 || *body.DocProbationMonths > 3 {
			respondError(w, http.StatusBadRequest, "masa percobaan maksimal 3 bulan")
			return
		}
		params.DocProbationMonths = *body.DocProbationMonths
	}

	settings, err := h.queries.UpdateHRSettings(r.Context(), &params)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan HR")
		return
	}

	_ = service.LogActivity(r.Context(), h.queries, service.LogParams{
		UserID:      middleware.UserIDFromCtx(r.Context()),
		Username:    middleware.UsernameFromCtx(r.Context()),
		Action:      "UPDATE",
		EntityType:  "hr_settings",
		EntityID:    uuid.Nil,
		Description: "Memperbarui pengaturan slip gaji",
	})

	respondJSON(w, http.StatusOK, settings)
}

// UploadLogo — POST /api/hr/settings/logo
func (h *PayslipHandler) UploadLogo(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		respondError(w, http.StatusBadRequest, "gagal membaca form upload")
		return
	}
	file, header, err := r.FormFile("logo")
	if err != nil {
		respondError(w, http.StatusBadRequest, "field 'logo' tidak ditemukan")
		return
	}
	defer file.Close()

	ext := strings.ToLower(filepath.Ext(header.Filename))
	switch ext {
	case ".jpg", ".jpeg", ".png":
	default:
		respondError(w, http.StatusBadRequest, "format file tidak didukung (jpg, jpeg, png)")
		return
	}

	ctx := r.Context()
	current, err := h.queries.GetHRSettings(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil pengaturan HR")
		return
	}

	filename := fmt.Sprintf("hr-logo-%d%s", time.Now().Unix(), ext)
	uploadsDir := h.resolveUploadsDir()
	if err := os.MkdirAll(uploadsDir, 0755); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal membuat direktori upload")
		return
	}
	dst, err := os.Create(filepath.Join(uploadsDir, filename))
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan file")
		return
	}
	defer dst.Close()
	if _, err := io.Copy(dst, file); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menulis file")
		return
	}

	if current.LogoPath.Valid && current.LogoPath.String != "" {
		_ = os.Remove(filepath.Join(uploadsDir, current.LogoPath.String))
	}

	settings, err := h.queries.UpdateHRSettingsLogo(ctx, pgtype.Text{String: filename, Valid: true})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan path logo")
		return
	}

	_ = service.LogActivity(ctx, h.queries, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "hr_settings",
		EntityID:    uuid.Nil,
		Description: "Mengunggah logo perusahaan untuk slip gaji",
	})

	respondJSON(w, http.StatusOK, settings)
}

// ── Uang makan breakdown (cash block) ────────────────────────────────────────

var dayShortID = [...]string{"Min", "Sen", "Sel", "Rab", "Kam", "Jum", "Sab"}

// holidayDateLabel renders a holiday as "Jum 25 Des — Hari Raya Natal".
func holidayDateLabel(h *db.ListPresentHolidaysRow) string {
	t := h.Date.Time
	short := [...]string{"", "Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}
	return fmt.Sprintf("%s %d %s — %s", dayShortID[t.Weekday()], t.Day(), short[int(t.Month())], h.Name)
}

func formatFactor(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// dailyAllowanceDetails explains a daily_allowance row: present days × the
// per-day rate of the line's wage structure (and the grade share when it pays
// less). It prints nothing when the frozen amount no longer matches today's
// attendance or rate, so the slip never shows a formula that does not add up.
func (h *PayslipHandler) dailyAllowanceDetails(ctx context.Context, line *db.GetPayrollLineForPayslipRow, c *db.PayrollLineComponent) []string {
	comps, err := h.queries.ListEmployeeWageComponents(ctx, line.WageStructureID)
	if err != nil {
		return nil
	}
	var wc *db.ListEmployeeWageComponentsRow
	for _, x := range comps {
		if x.WageComponentID == c.WageComponentID {
			wc = x
			break
		}
	}
	if wc == nil {
		return nil
	}
	if wc.ComponentCalcMethod != service.CalcMethodPerPresentDay {
		if wc.Amount == c.Amount {
			return []string{"Jumlah tetap per bulan."}
		}
		return nil
	}
	days, err := h.queries.CountPresentDays(ctx, &db.CountPresentDaysParams{
		EmployeeID: line.EmployeeID, Date: line.PeriodStart, Date_2: line.PeriodEnd,
	})
	if err != nil || days <= 0 {
		return nil
	}
	full := wc.Amount * int64(days)
	// "26 hari hadir (26 Nov – 25 Des, termasuk 1 hari libur nasional)".
	short := func(t time.Time) string { return strings.TrimSuffix(dateLabelID(t), fmt.Sprintf(" %d", t.Year())) }
	window := short(line.PeriodStart.Time) + " – " + short(line.PeriodEnd.Time)
	if service.IsMealAllowanceName(c.Name) {
		if hol, herr := h.queries.ListPresentHolidays(ctx, &db.ListPresentHolidaysParams{
			EmployeeID: line.EmployeeID, DateFrom: line.PeriodStart, DateTo: line.PeriodEnd,
		}); herr == nil && len(hol) > 0 {
			window += fmt.Sprintf(", termasuk %d hari libur nasional", len(hol))
		}
	}
	base := fmt.Sprintf("%d hari hadir (%s) × %s", days, window, service.FormatRupiah(wc.Amount))
	switch {
	case full == c.Amount:
		return []string{base + " = " + service.FormatRupiah(c.Amount)}
	case wc.ComponentGradeLinked && c.Amount < full:
		return []string{fmt.Sprintf("%s = %s, dibayar %d%% sesuai grade = %s",
			base, service.FormatRupiah(full), c.Amount*100/full, service.FormatRupiah(c.Amount))}
	}
	return nil
}

// holidayMealDetails explains the holiday extra: days × daily uang makan ×
// (multiplier − 1), with the holidays worked. weekendNote names holidays
// worked on a Saturday/Sunday, which earn no extra (Kebijakan HRD: Monday–
// Friday only); it is "" when there were none.
func (h *PayslipHandler) holidayMealDetails(ctx context.Context, line *db.GetPayrollLineForPayslipRow) (details []string, weekendNote string) {
	hol, err := h.queries.ListPresentHolidays(ctx, &db.ListPresentHolidaysParams{
		EmployeeID: line.EmployeeID, DateFrom: line.PeriodStart, DateTo: line.PeriodEnd,
	})
	if err != nil {
		hol = nil
	}
	var weekday, weekend []string
	for _, x := range hol {
		if x.IsWeekday {
			weekday = append(weekday, holidayDateLabel(x))
		} else {
			weekend = append(weekend, holidayDateLabel(x))
		}
	}
	if len(weekend) > 0 {
		weekendNote = "Libur Sabtu/Minggu tidak mendapat tambahan: " + strings.Join(weekend, "; ") + "."
	}
	if line.PublicHolidayAmount == 0 {
		return nil, weekendNote
	}

	days := numericFloat(line.PublicHolidayDays)
	rate := line.PublicHolidayRate
	if days > 0 && rate > 0 {
		// The extra factor (multiplier − 1) as it was frozen on the line.
		extra := float64(line.PublicHolidayAmount) / (days * float64(rate))
		extra = float64(int64(extra*100+0.5)) / 100
		formula := fmt.Sprintf("%s hari × %s × %s = %s",
			trimDays(line.PublicHolidayDays), service.FormatRupiah(rate), formatFactor(extra), service.FormatRupiah(line.PublicHolidayAmount))
		// Dates only when they still match the frozen day count.
		if len(weekday) > 0 && float64(len(weekday)) == days {
			formula += " · " + strings.Join(weekday, "; ")
		}
		details = append(details, formula, fmt.Sprintf(
			"Libur nasional Senin–Jumat yang dikerjakan: gaji hari biasa, uang makan harian %s× (1× di Uang Makan, %s× di sini).",
			formatFactor(extra+1), formatFactor(extra)))
	}
	if weekendNote != "" {
		details = append(details, weekendNote)
	}
	return details, ""
}
