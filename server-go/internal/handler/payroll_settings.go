package handler

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// Overtime multiplier (payroll_settings.overtime_multiplier, migration 012) and
// the per-employee overtime rate shown under the wage structure. The rate is
// built from the same helpers payroll generation uses (service.HourlyRateFromDaily
// over the branch schedule, service.LoadMultipliers), so the employee page shows
// what a payroll line generated today would carry.

// Bounds for the multiplier. NUMERIC(4,2) allows up to 99.99; anything outside
// this range is a typo, not a policy.
const (
	minOvertimeMultiplier = 1.0
	maxOvertimeMultiplier = 5.0
)

type payrollSettingsView struct {
	OvertimeMultiplier float64 `json:"overtime_multiplier"`
}

// GetPayrollSettings — GET /api/hr/payroll-settings
func (h *HRWagesHandler) GetPayrollSettings(w http.ResponseWriter, r *http.Request) {
	m, err := service.LoadMultipliers(r.Context(), h.queries)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat pengaturan lembur")
		return
	}
	respondJSON(w, http.StatusOK, payrollSettingsView{OvertimeMultiplier: m.Overtime})
}

type payrollSettingsBody struct {
	OvertimeMultiplier float64 `json:"overtime_multiplier"`
}

// SavePayrollSettings — PUT /api/hr/payroll-settings
//
// Only the overtime multiplier. The holiday multiplier in the same row stays
// as it is (Kebijakan HRD fixes it at 2).
func (h *HRWagesHandler) SavePayrollSettings(w http.ResponseWriter, r *http.Request) {
	var b payrollSettingsBody
	if err := parseBody(r, &b); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	// Two decimals, as the column stores them.
	v := math.Round(b.OvertimeMultiplier*100) / 100
	if v < minOvertimeMultiplier || v > maxOvertimeMultiplier {
		respondError(w, http.StatusBadRequest,
			fmt.Sprintf("pengali lembur harus antara %.1f dan %.1f", minOvertimeMultiplier, maxOvertimeMultiplier))
		return
	}

	ctx := r.Context()
	before, err := service.LoadMultipliers(ctx, h.queries)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat pengaturan lembur")
		return
	}
	if _, err := h.queries.UpdatePayrollOvertimeMultiplier(ctx, service.NumericFromFloat(v)); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan lembur")
		return
	}
	_ = service.LogActivity(ctx, h.queries, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "payroll_settings",
		Description: fmt.Sprintf("Mengubah pengali lembur: %s× → %s×", fmtMultiplier(before.Overtime), fmtMultiplier(v)),
	})
	respondJSON(w, http.StatusOK, payrollSettingsView{OvertimeMultiplier: v})
}

func fmtMultiplier(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// overtimePreview is the overtime rate of a wage structure, as payroll would
// price it today:
//
//	hourly_rate   = round(daily_rate ÷ standard_hours)   (branch work_start → work_end)
//	per_hour_pay  = hourly_rate × multiplier
//	per_day_pay   = daily_rate × multiplier
//
// A payroll line rounds once on its total (hours × hourly_rate × multiplier), so
// per_hour_pay is shown rounded only for reading.
type overtimePreview struct {
	DailyRate     int64   `json:"daily_rate"`
	StandardHours float64 `json:"standard_hours"`
	WorkStart     string  `json:"work_start"`
	WorkEnd       string  `json:"work_end"`
	BranchName    string  `json:"branch_name"`
	HourlyRate    int64   `json:"hourly_rate"`
	Multiplier    float64 `json:"multiplier"`
	PerHourPay    int64   `json:"per_hour_pay"`
	PerDayPay     int64   `json:"per_day_pay"`
}

func (h *HRWagesHandler) overtimeForStructure(ctx context.Context, emp *db.GetEmployeeByIDRow, ws *db.WageStructure) *overtimePreview {
	sched := service.DefaultSchedule()
	if row, err := h.queries.GetWorkScheduleByBranch(ctx, emp.BranchID); err == nil && row != nil {
		sched = service.ScheduleFromRow(row)
	}
	mult, err := service.LoadMultipliers(ctx, h.queries)
	if err != nil {
		return nil
	}
	hourly := service.HourlyRateFromDaily(ws.DailyRate, sched)
	p := &overtimePreview{
		DailyRate:     ws.DailyRate,
		StandardHours: service.StandardDailyHours(sched),
		WorkStart:     clockHHMM(sched.WorkStartMinutes),
		WorkEnd:       clockHHMM(sched.WorkEndMinutes),
		HourlyRate:    hourly,
		Multiplier:    mult.Overtime,
		PerHourPay:    int64(math.Round(float64(hourly) * mult.Overtime)),
		PerDayPay:     int64(math.Round(float64(ws.DailyRate) * mult.Overtime)),
	}
	if emp.BranchID.Valid {
		if b, err := h.queries.GetBranchByID(ctx, emp.BranchID); err == nil && b != nil {
			p.BranchName = b.Name
		}
	}
	return p
}

func clockHHMM(minutes int) string {
	return fmt.Sprintf("%02d:%02d", (minutes/60)%24, minutes%60)
}
