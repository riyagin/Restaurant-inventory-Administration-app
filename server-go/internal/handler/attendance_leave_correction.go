package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// Leave changes keyed in after the fact, from Koreksi Kehadiran.
//
// Plans change after manpower planning: someone takes a day off that was never
// recorded, or comes in on a day planned as leave. Flipping attendance_records
// .status alone would leave the leave request, the allowance (leave_quota_usage)
// and manpower planning (which reads leave_requests) telling the old story, so
// both corrections go through the leave request instead:
//
//   - Alpa → Libur (POST …/:id/to-leave): a one-day leave request for that date,
//     approved through service.ApproveLeave exactly as the leave page would —
//     cuti auto-approved (refused when the allowance is short), other types
//     approved at once only when the corrector may approve, else left pending.
//   - Libur → Masuk (POST …/:id/release-leave): service.ReleaseLeaveDay gives
//     back that one day and keeps the rest of the leave, splitting it if needed.

// leaveCorrectionView is what the correction dialogs need about a day.
type leaveCorrectionView struct {
	Status     string                 `json:"status"`
	HasPunch   bool                   `json:"has_punch"`
	CanApprove bool                   `json:"can_approve"`
	Request    *leaveCorrectionReqRef `json:"request"` // active request covering the day, if any
}

type leaveCorrectionReqRef struct {
	ID            string `json:"id"`
	LeaveTypeID   string `json:"leave_type_id"`
	LeaveTypeName string `json:"leave_type_name"`
	UsesQuota     bool   `json:"uses_quota"`
	StartDate     string `json:"start_date"`
	EndDate       string `json:"end_date"`
	DayCount      int32  `json:"day_count"`
	Status        string `json:"status"`
	Reason        string `json:"reason"`
}

// loadCorrectionRecord reads the attendance record named in the URL and checks
// the caller may correct it, writing the error response when not.
func (h *AttendanceHandler) loadCorrectionRecord(w http.ResponseWriter, r *http.Request) (*db.AttendanceRecord, bool) {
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

// coveringLeave returns the active (pending/approved) leave request covering
// the record's day, preferring an approved one; nil when there is none.
func coveringLeave(ctx context.Context, q *db.Queries, rec *db.AttendanceRecord) (*db.LeaveRequest, error) {
	rows, err := q.ListOverlappingRequests(ctx, &db.ListOverlappingRequestsParams{
		EmployeeID: rec.EmployeeID,
		StartDate:  rec.Date,
		EndDate:    rec.Date,
	})
	if err != nil {
		return nil, err
	}
	var found *db.LeaveRequest
	for _, lr := range rows {
		if lr.Status == "approved" {
			return lr, nil
		}
		if found == nil {
			found = lr
		}
	}
	return found, nil
}

// LeaveCorrectionInfo — GET /api/hr/attendance/:id/leave
func (h *AttendanceHandler) LeaveCorrectionInfo(w http.ResponseWriter, r *http.Request) {
	rec, ok := h.loadCorrectionRecord(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	view := leaveCorrectionView{
		Status:     rec.Status,
		HasPunch:   rec.CheckIn.Valid || rec.CheckOut.Valid,
		CanApprove: middleware.HasRole(ctx, middleware.RoleManager),
	}
	lr, err := coveringLeave(ctx, h.queries, rec)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data libur")
		return
	}
	if lr != nil {
		lt, err := h.queries.GetLeaveTypeByID(ctx, lr.LeaveTypeID)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "gagal mengambil jenis libur")
			return
		}
		view.Request = &leaveCorrectionReqRef{
			ID:            uuid.UUID(lr.ID.Bytes).String(),
			LeaveTypeID:   uuid.UUID(lr.LeaveTypeID.Bytes).String(),
			LeaveTypeName: lt.Name,
			UsesQuota:     lt.UsesQuota,
			StartDate:     lr.StartDate.Time.Format("2006-01-02"),
			EndDate:       lr.EndDate.Time.Format("2006-01-02"),
			DayCount:      lr.DayCount,
			Status:        lr.Status,
			Reason:        textOrEmpty(lr.Reason),
		}
	}
	respondJSON(w, http.StatusOK, view)
}

// MarkAsLeave — POST /api/hr/attendance/:id/to-leave {leave_type_id, note, has_doctor_note?}
// An Alpha (absent, unpunched) day turns out to have been a day off.
func (h *AttendanceHandler) MarkAsLeave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LeaveTypeID   string `json:"leave_type_id"`
		Note          string `json:"note"`
		HasDoctorNote bool   `json:"has_doctor_note"`
		// ConfirmOverQuota: save the cuti even though the allowance is used up
		// (the field changed; evaluation settles it). Not once payroll is closed.
		ConfirmOverQuota bool `json:"confirm_over_quota"`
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
	typeID, err := parseUUID(strings.TrimSpace(body.LeaveTypeID))
	if err != nil {
		respondError(w, http.StatusBadRequest, "pilih jenis libur")
		return
	}
	rec, ok := h.loadCorrectionRecord(w, r)
	if !ok {
		return
	}
	if rec.Status != "absent" {
		respondError(w, http.StatusBadRequest, "hanya hari berstatus Alpa yang dapat diubah menjadi libur")
		return
	}
	if rec.CheckIn.Valid || rec.CheckOut.Valid {
		respondError(w, http.StatusBadRequest, "hari ini memiliki absen masuk/pulang — karyawan tercatat bekerja, tidak dapat diubah menjadi libur")
		return
	}
	if rec.ServedShiftID.Valid {
		respondError(w, http.StatusBadRequest, "batalkan koreksi ganti shift terlebih dahulu")
		return
	}

	ctx := r.Context()
	day := rec.Date.Time
	dayStr := day.Format("2006-01-02")
	leaveType, err := h.queries.GetLeaveTypeByID(ctx, pgtype.UUID{Bytes: typeID, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "jenis libur tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil jenis libur")
		return
	}
	emp, err := h.queries.GetEmployeeByID(ctx, rec.EmployeeID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data karyawan")
		return
	}
	if existing, err := coveringLeave(ctx, h.queries, rec); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memeriksa tumpang tindih libur")
		return
	} else if existing != nil {
		msg := "sudah ada pengajuan libur aktif pada tanggal ini"
		if existing.Status == "pending" {
			msg = "sudah ada pengajuan libur pada tanggal ini yang menunggu persetujuan — setujui pengajuan itu di Persetujuan"
		}
		respondError(w, http.StatusConflict, msg)
		return
	}
	dayCount, err := service.ComputeLeaveDayCount(ctx, h.queries, emp.BranchID, day, day)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menghitung jumlah hari kerja")
		return
	}
	if dayCount <= 0 {
		respondError(w, http.StatusBadRequest, "tanggal ini bukan hari kerja (libur nasional)")
		return
	}

	userID := middleware.UserIDFromCtx(ctx)
	pgUser := pgtype.UUID{Bytes: userID, Valid: userID != [16]byte{}}
	isBackdated := day.Before(service.TodayWIB())
	canApprove := middleware.HasRole(ctx, middleware.RoleManager)

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	req, err := qtx.CreateLeaveRequest(ctx, &db.CreateLeaveRequestParams{
		EmployeeID:  rec.EmployeeID,
		LeaveTypeID: leaveType.ID,
		StartDate:   rec.Date,
		EndDate:     rec.Date,
		DayCount:    int32(dayCount),
		Reason:      pgtype.Text{String: "Koreksi kehadiran: " + body.Note, Valid: true},
		CreatedBy:   pgUser,
		IsBackdated: isBackdated,
	})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pengajuan libur")
		return
	}
	if body.HasDoctorNote {
		if err := qtx.SetLeaveRequestDoctorNote(ctx, &db.SetLeaveRequestDoctorNoteParams{ID: req.ID, HasDoctorNote: true}); err != nil {
			respondError(w, http.StatusInternalServerError, "gagal menyimpan pengajuan libur")
			return
		}
	}

	// Cuti is approved on creation for everyone (as on the leave page); other
	// types only when the corrector holds the approval right — otherwise the
	// request waits in Persetujuan and the day stays Alpa until it is decided.
	approved := leaveType.UsesQuota || canApprove
	var overQuota []service.QuotaShortfall
	if approved {
		decision := "Disetujui otomatis (jatah libur bulanan) — koreksi kehadiran"
		if !leaveType.UsesQuota {
			decision = "Disetujui dari koreksi kehadiran"
		}
		res, err := service.ApproveLeaveWith(ctx, qtx, req, leaveType, pgUser, pgtype.Text{String: decision, Valid: true},
			service.ApproveOptions{AllowOverQuota: body.ConfirmOverQuota})
		if err != nil {
			if respondQuotaExceeded(w, err) {
				return
			}
			respondError(w, http.StatusInternalServerError, "gagal menyetujui libur")
			return
		}
		req = res.Request
		overQuota = res.OverQuota
	}

	desc := fmt.Sprintf("Koreksi kehadiran %s %s: Alpa → Libur (%s)", emp.FullName, dayStr, leaveType.Name)
	if approved {
		desc += " — disetujui"
	} else {
		desc += " — menunggu persetujuan manajer"
	}
	if isBackdated {
		desc += " — MUNDUR TANGGAL (Tukar Libur)"
	}
	desc += overQuotaDescription(overQuota)
	desc += ": " + body.Note
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      userID,
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "CREATE",
		EntityType:  "leave_request",
		EntityID:    req.ID.Bytes,
		Description: desc,
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan koreksi")
		return
	}
	if overQuota == nil {
		overQuota = []service.QuotaShortfall{}
	}
	respondJSON(w, http.StatusOK, map[string]any{"request": req, "approved": approved, "over_quota": overQuota})
}

// ReleaseLeave — POST /api/hr/attendance/:id/release-leave {note}
// A day planned as leave on which the employee came in after all.
func (h *AttendanceHandler) ReleaseLeave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note string `json:"note"`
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
	rec, ok := h.loadCorrectionRecord(w, r)
	if !ok {
		return
	}
	if rec.Status != "leave" {
		respondError(w, http.StatusBadRequest, "hari ini tidak berstatus libur")
		return
	}

	ctx := r.Context()
	day := rec.Date.Time
	dayStr := day.Format("2006-01-02")
	today := service.TodayWIB()
	emp, err := h.queries.GetEmployeeByID(ctx, rec.EmployeeID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data karyawan")
		return
	}
	lr, err := coveringLeave(ctx, h.queries, rec)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data libur")
		return
	}
	if lr != nil && lr.Status != "approved" {
		lr = nil // a pending request never made the day leave
	}

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	desc := fmt.Sprintf("Koreksi kehadiran %s %s: Libur → Masuk kerja", emp.FullName, dayStr)
	var result *service.ReleaseDayResult
	if lr != nil {
		leaveType, err := qtx.GetLeaveTypeByID(ctx, lr.LeaveTypeID)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "gagal mengambil jenis libur")
			return
		}
		result, err = service.ReleaseLeaveDay(ctx, qtx, lr, leaveType, day, today)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "gagal mengembalikan hari libur")
			return
		}
		desc += fmt.Sprintf(" (%s %s s/d %s", leaveType.Name,
			lr.StartDate.Time.Format("2006-01-02"), lr.EndDate.Time.Format("2006-01-02"))
		switch result.Outcome {
		case "cancelled":
			desc += " dibatalkan)"
		case "trimmed":
			desc += fmt.Sprintf(" kini %s s/d %s)", result.Request.StartDate.Time.Format("2006-01-02"),
				result.Request.EndDate.Time.Format("2006-01-02"))
		case "split":
			desc += fmt.Sprintf(" dipisah: %s s/d %s dan %s s/d %s)",
				result.Request.StartDate.Time.Format("2006-01-02"), result.Request.EndDate.Time.Format("2006-01-02"),
				result.Tail.StartDate.Time.Format("2006-01-02"), result.Tail.EndDate.Time.Format("2006-01-02"))
		}
		if leaveType.UsesQuota {
			desc += " — 1 hari jatah dikembalikan"
		}
	} else {
		// A leave status with no approved request behind it (set by hand in
		// the past): just rebuild the day from its punches.
		if _, err := qtx.ReleaseLeaveAttendance(ctx, &db.ReleaseLeaveAttendanceParams{EmployeeID: rec.EmployeeID, Date: rec.Date}); err != nil {
			respondError(w, http.StatusInternalServerError, "gagal mengembalikan hari libur")
			return
		}
		if err := service.RecomputeDay(ctx, qtx, rec.EmployeeID, day); err != nil {
			respondError(w, http.StatusInternalServerError, "gagal menghitung ulang kehadiran")
			return
		}
		result = &service.ReleaseDayResult{Outcome: "no_request"}
		desc += " (tanpa pengajuan libur)"
	}

	updated, err := qtx.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{
		EmployeeID: rec.EmployeeID, Date: rec.Date,
	})
	// RecomputeDay has already re-judged a past day's violations and score.
	if err == nil {
		result.DayStatus = updated.Status
	} else if !errors.Is(err, pgx.ErrNoRows) {
		respondError(w, http.StatusInternalServerError, "gagal mengambil data kehadiran")
		return
	}
	if result.DayStatus == "absent" {
		desc += " — tanpa absen, tercatat Alpa"
	}
	if day.Before(today) {
		desc += " — MUNDUR TANGGAL"
	}
	desc += ": " + body.Note

	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "hr_attendance_correction",
		EntityID:    rec.ID.Bytes,
		Description: desc,
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan koreksi")
		return
	}
	respondJSON(w, http.StatusOK, result)
}

// isLeaveStatusFlip reports whether a raw status edit would move a day into or
// out of leave, which must go through the leave corrections above instead.
func isLeaveStatusFlip(from, to string) bool {
	return to != "" && to != from && (to == "leave" || from == "leave")
}
