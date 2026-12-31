package handler

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// Overtime multipliers. Each employee has their own (employees.overtime_multiplier,
// migration 105): overtime pay = hourly rate × that multiplier. The one in
// payroll_settings (migration 012) is only the default a new employee starts
// with (onboarding prefill, HR import). The rate shown under the wage
// structure is built from the same helpers payroll generation uses
// (service.HourlyRateFromDaily over the branch schedule, ForEmployee), so the
// employee page shows what a payroll line generated today would carry.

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
	v, err := validOvertimeMultiplier(b.OvertimeMultiplier)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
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
		Description: fmt.Sprintf("Mengubah pengali lembur default karyawan baru: %s× → %s×", fmtMultiplier(before.Overtime), fmtMultiplier(v)),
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
	if err == nil {
		mult, err = mult.ForEmployee(ctx, h.queries, emp.ID)
	}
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

// validOvertimeMultiplier rounds to the column's two decimals and checks the
// range shared by the default and every employee's own multiplier.
func validOvertimeMultiplier(v float64) (float64, error) {
	v = math.Round(v*100) / 100
	if v < minOvertimeMultiplier || v > maxOvertimeMultiplier {
		return 0, fmt.Errorf("pengali lembur harus antara %.1f dan %.1f", minOvertimeMultiplier, maxOvertimeMultiplier)
	}
	return v, nil
}

type employeeOvertimeBody struct {
	OvertimeMultiplier float64 `json:"overtime_multiplier"`
}

// SetEmployeeOvertime — PUT /api/hr/employees/{id}/overtime-rate
//
// The employee's own overtime multiplier (hourly rate × this). The employee's
// lines in open periods are re-priced in the same transaction; closed periods
// keep what they paid. The response says how many lines moved.
func (h *HRWagesHandler) SetEmployeeOvertime(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	var b employeeOvertimeBody
	if err := parseBody(r, &b); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	v, err := validOvertimeMultiplier(b.OvertimeMultiplier)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	empID := pgtype.UUID{Bytes: id, Valid: true}
	emp, err := h.queries.GetEmployeeByID(ctx, empID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "karyawan tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil data karyawan")
		return
	}
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)
	if err := qtx.SetEmployeeOvertimeMultiplier(ctx, &db.SetEmployeeOvertimeMultiplierParams{
		Multiplier: service.NumericFromFloat(v), ID: empID,
	}); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pengali lembur")
		return
	}
	repriced, err := service.ResyncOvertimeOnOpenLines(ctx, qtx, empID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memperbarui lembur di penggajian")
		return
	}
	before, _ := emp.OvertimeMultiplier.Float64Value()
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "hr_employee",
		EntityID:    id,
		Description: fmt.Sprintf("Mengubah pengali lembur %s (%s): %s× → %s×", emp.FullName, emp.EmployeeCode, fmtMultiplier(before.Float64), fmtMultiplier(v)),
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan data")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"overtime_multiplier": v, "repriced_lines": repriced})
}

func clockHHMM(minutes int) string {
	return fmt.Sprintf("%02d:%02d", (minutes/60)%24, minutes%60)
}
