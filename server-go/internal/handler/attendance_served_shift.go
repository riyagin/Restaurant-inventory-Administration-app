package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// Served shift ("Ganti Shift"): the employee worked a different shift than the
// roster says, agreed verbally with the manager / staff in charge, and did the
// whole of it. The correction stores the shift on attendance_records.
// served_shift_id. From then on the day is judged against that shift
// (service.ScheduleWithShift prefers it over the roster) and recorded as fine
// (service.ExcuseServedShift): present, no late / early / missing-punch / half-day
// mark, so no pay cut and no performance violation. The approved roster is left
// as it was planned. Past days cannot be re-rostered (see handler/shifts.go),
// and this is not a roster change: it is a record of what happened.

// loadCorrectableRecord reads the record named in the URL and checks the
// caller may correct it, writing the error response itself on failure.
func (h *AttendanceHandler) loadCorrectableRecord(w http.ResponseWriter, r *http.Request) (*db.AttendanceRecord, bool) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return nil, false
	}
	rec, err := h.queries.GetAttendanceRecordByID(r.Context(), pgtype.UUID{Bytes: id, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "data kehadiran tidak ditemukan")
			return nil, false
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil data kehadiran")
		return nil, false
	}
	if !requireEmployeeInScope(w, r, h.queries, rec.EmployeeID) {
		return nil, false
	}
	return rec, true
}

// rosteredShiftID is the shift the approved roster put the employee on that day
// ("" when not rostered).
func rosteredShiftID(ctx context.Context, q db.DBTX, rec *db.AttendanceRecord) (string, error) {
	var id string
	err := q.QueryRow(ctx,
		`SELECT shift_id::text FROM shift_assignments WHERE employee_id = $1 AND date = $2`,
		rec.EmployeeID, rec.Date).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ServedShiftOptions — GET /api/hr/attendance/:id/shift-options
// The shifts the employee could have served that day (active shifts of their
// branch; delivery-only ones only for delivery staff), the rostered one and the
// one already recorded as served.
func (h *AttendanceHandler) ServedShiftOptions(w http.ResponseWriter, r *http.Request) {
	rec, ok := h.loadCorrectableRecord(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	emp, err := h.queries.GetEmployeeByID(ctx, rec.EmployeeID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data karyawan")
		return
	}
	shifts := []*shiftDefinition{}
	if emp.BranchID.Valid {
		all, err := loadShiftDefinitions(ctx, h.pool, uuidToString(emp.BranchID), false)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "gagal mengambil daftar shift")
			return
		}
		for _, s := range all {
			if s.DeliveryOnly && !emp.IsDeliveryStaff {
				continue
			}
			shifts = append(shifts, s)
		}
	}
	rostered, err := rosteredShiftID(ctx, h.pool, rec)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil jadwal shift")
		return
	}
	var rosteredShift *shiftDefinition
	if rostered != "" {
		// Read on its own: the rostered shift may since have been deactivated.
		if s, err := scanShiftDefinition(h.pool.QueryRow(ctx, shiftDefinitionSelect+` WHERE sd.id = $1`, rostered)); err == nil {
			rosteredShift = s
		}
	}
	served := ""
	if rec.ServedShiftID.Valid {
		served = uuidToString(rec.ServedShiftID)
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"shifts":          shifts,
		"rostered_shift":  rosteredShift,
		"served_shift_id": served,
	})
}

// SetServedShift — POST /api/hr/attendance/:id/served-shift {shift_id, note}
func (h *AttendanceHandler) SetServedShift(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ShiftID string `json:"shift_id"`
		Note    string `json:"note"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	body.Note = strings.TrimSpace(body.Note)
	if body.Note == "" {
		respondError(w, http.StatusBadRequest, "catatan koreksi wajib diisi")
		return
	}
	shiftUUID, err := parseUUID(strings.TrimSpace(body.ShiftID))
	if err != nil {
		respondError(w, http.StatusBadRequest, "pilih shift yang dijalani")
		return
	}

	rec, ok := h.loadCorrectableRecord(w, r)
	if !ok {
		return
	}
	if rec.Status != "present" && rec.Status != "absent" {
		respondError(w, http.StatusConflict, "hanya hari hadir atau absen yang bisa ditandai ganti shift")
		return
	}
	ctx := r.Context()

	emp, err := h.queries.GetEmployeeByID(ctx, rec.EmployeeID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data karyawan")
		return
	}
	shift, err := scanShiftDefinition(h.pool.QueryRow(ctx, shiftDefinitionSelect+` WHERE sd.id = $1`, shiftUUID.String()))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusBadRequest, "shift tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil shift")
		return
	}
	switch {
	case !emp.BranchID.Valid || shift.BranchID != uuidToString(emp.BranchID):
		respondError(w, http.StatusBadRequest, "shift harus milik cabang karyawan")
		return
	case !shift.IsActive:
		respondError(w, http.StatusBadRequest, "shift sudah tidak aktif")
		return
	case shift.DeliveryOnly && !emp.IsDeliveryStaff:
		respondError(w, http.StatusBadRequest, "shift khusus DO hanya untuk karyawan DO")
		return
	}
	rostered, err := rosteredShiftID(ctx, h.pool, rec)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil jadwal shift")
		return
	}
	if rostered == shift.ID {
		respondError(w, http.StatusBadRequest, "shift yang dipilih sama dengan shift terjadwal")
		return
	}

	updated, err := h.applyServedShift(ctx, rec, pgtype.UUID{Bytes: shiftUUID, Valid: true}, body.Note,
		fmt.Sprintf("Koreksi ganti shift: menjalani %s (%s), kehadiran dinyatakan sesuai: %s", shift.Name, shift.Code, body.Note))
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan koreksi ganti shift")
		return
	}
	respondJSON(w, http.StatusOK, updated)
}

// ClearServedShift — DELETE /api/hr/attendance/:id/served-shift
// Back to the rostered shift: the day is judged against the roster again.
func (h *AttendanceHandler) ClearServedShift(w http.ResponseWriter, r *http.Request) {
	rec, ok := h.loadCorrectableRecord(w, r)
	if !ok {
		return
	}
	if !rec.ServedShiftID.Valid {
		respondJSON(w, http.StatusOK, rec)
		return
	}
	updated, err := h.applyServedShift(r.Context(), rec, pgtype.UUID{}, textOrEmpty(rec.Note),
		"Membatalkan koreksi ganti shift (kembali ke shift terjadwal)")
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal membatalkan koreksi ganti shift")
		return
	}
	respondJSON(w, http.StatusOK, updated)
}

// applyServedShift stores the served shift (invalid = none) and rebuilds the day
// from the punch log against the resulting schedule, so check-in / check-out are
// re-read for the shift actually worked, then re-evaluates violations and the
// month's score. All in one transaction.
func (h *AttendanceHandler) applyServedShift(ctx context.Context, rec *db.AttendanceRecord, shiftID pgtype.UUID, note, logDesc string) (*db.AttendanceRecord, error) {
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	if err := qtx.SetAttendanceServedShift(ctx, &db.SetAttendanceServedShiftParams{ServedShiftID: shiftID, ID: rec.ID}); err != nil {
		return nil, err
	}
	sched := service.ScheduleForEmployee(ctx, qtx, rec.EmployeeID, rec.Date.Time)
	_, updated, err := service.RebuildDay(ctx, qtx, rec.EmployeeID, rec.Date.Time, sched, service.RebuildOptions{Note: note})
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, errors.New("attendance record vanished during rebuild")
	}
	if err := service.DeleteAutoViolationsForRecord(ctx, qtx, updated); err != nil {
		return nil, err
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "hr_attendance_correction",
		EntityID:    rec.ID.Bytes,
		Description: logDesc,
	})
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return updated, nil
}
