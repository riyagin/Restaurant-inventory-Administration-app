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
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	result, herr := releaseLeaveRecord(ctx, h.queries.WithTx(tx), rec, body.Note, "")
	if herr != nil {
		respondError(w, herr.status, herr.message)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan koreksi")
		return
	}
	respondJSON(w, http.StatusOK, result)
}

// releaseLeaveRecord gives one leave day back as a work day (Libur → Masuk
// kerja) inside the caller's transaction and logs it. logTag, when set, is
// appended to the activity description (e.g. the bulk path's marker).
func releaseLeaveRecord(ctx context.Context, qtx *db.Queries, rec *db.AttendanceRecord, note, logTag string) (*service.ReleaseDayResult, *handlerError) {
	day := rec.Date.Time
	dayStr := day.Format("2006-01-02")
	today := service.TodayWIB()
	emp, err := qtx.GetEmployeeByID(ctx, rec.EmployeeID)
	if err != nil {
		return nil, &handlerError{http.StatusInternalServerError, "gagal mengambil data karyawan"}
	}
	lr, err := coveringLeave(ctx, qtx, rec)
	if err != nil {
		return nil, &handlerError{http.StatusInternalServerError, "gagal mengambil data libur"}
	}
	if lr != nil && lr.Status != "approved" {
		lr = nil // a pending request never made the day leave
	}

	desc := fmt.Sprintf("Koreksi kehadiran %s %s: Libur → Masuk kerja", emp.FullName, dayStr)
	var result *service.ReleaseDayResult
	if lr != nil {
		leaveType, err := qtx.GetLeaveTypeByID(ctx, lr.LeaveTypeID)
		if err != nil {
			return nil, &handlerError{http.StatusInternalServerError, "gagal mengambil jenis libur"}
		}
		result, err = service.ReleaseLeaveDay(ctx, qtx, lr, leaveType, day, today)
		if err != nil {
			return nil, &handlerError{http.StatusInternalServerError, "gagal mengembalikan hari libur"}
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
			return nil, &handlerError{http.StatusInternalServerError, "gagal mengembalikan hari libur"}
		}
		if err := service.RecomputeDay(ctx, qtx, rec.EmployeeID, day); err != nil {
			return nil, &handlerError{http.StatusInternalServerError, "gagal menghitung ulang kehadiran"}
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
		return nil, &handlerError{http.StatusInternalServerError, "gagal mengambil data kehadiran"}
	}
	if result.DayStatus == "absent" {
		desc += " — tanpa absen, tercatat Alpa"
	}
	if day.Before(today) {
		desc += " — MUNDUR TANGGAL"
	}
	desc += ": " + note + logTag

	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "hr_attendance_correction",
		EntityID:    rec.ID.Bytes,
		Description: desc,
	})
	return result, nil
}

// ReleaseLeavePunches — POST /api/hr/attendance/release-leave-punches
// {record_ids, note}: the "Absen saat Libur" list's bulk action. Every listed
// day is an approved leave day the employee punched on; each one is given back
// as a work day exactly as the single Libur → Masuk kerja correction does, in
// its own transaction, so one failure does not undo the others. A day that is
// no longer leave, or carries no punch, is skipped (the bulk path only ever
// turns days the employee demonstrably came in into work days).
func (h *AttendanceHandler) ReleaseLeavePunches(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RecordIDs []string `json:"record_ids"`
		Note      string   `json:"note"`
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
	if len(body.RecordIDs) == 0 || len(body.RecordIDs) > 200 {
		respondError(w, http.StatusBadRequest, "pilih 1–200 hari")
		return
	}

	type itemResult struct {
		RecordID  string `json:"record_id"`
		OK        bool   `json:"ok"`
		Outcome   string `json:"outcome,omitempty"`
		DayStatus string `json:"day_status,omitempty"`
		Error     string `json:"error,omitempty"`
	}
	ctx := r.Context()
	branch, scoped := scopedBranch(r)
	results := make([]itemResult, 0, len(body.RecordIDs))
	released := 0
	for _, raw := range body.RecordIDs {
		res := itemResult{RecordID: raw}
		herr := func() *handlerError {
			id, err := parseUUID(raw)
			if err != nil {
				return &handlerError{http.StatusBadRequest, "ID tidak valid"}
			}
			tx, err := h.pool.Begin(ctx)
			if err != nil {
				return &handlerError{http.StatusInternalServerError, "gagal memulai transaksi"}
			}
			defer tx.Rollback(ctx)
			qtx := h.queries.WithTx(tx)
			rec, err := qtx.GetAttendanceRecordByID(ctx, pgtype.UUID{Bytes: id, Valid: true})
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return &handlerError{http.StatusNotFound, "data kehadiran tidak ditemukan"}
				}
				return &handlerError{http.StatusInternalServerError, "gagal mengambil data kehadiran"}
			}
			if scoped {
				emp, err := qtx.GetEmployeeByID(ctx, rec.EmployeeID)
				if err != nil || emp.BranchID != branch {
					return &handlerError{http.StatusForbidden, "karyawan ini bukan dari cabang Anda"}
				}
			}
			if rec.Status != "leave" || !rec.IsLeavePunch {
				return &handlerError{http.StatusConflict, "hari ini bukan lagi libur dengan absen"}
			}
			out, herr := releaseLeaveRecord(ctx, qtx, rec, body.Note, " — massal dari Absen saat Libur")
			if herr != nil {
				return herr
			}
			if err := tx.Commit(ctx); err != nil {
				return &handlerError{http.StatusInternalServerError, "gagal menyimpan koreksi"}
			}
			res.Outcome, res.DayStatus = out.Outcome, out.DayStatus
			return nil
		}()
		if herr != nil {
			res.Error = herr.message
		} else {
			res.OK = true
			released++
		}
		results = append(results, res)
	}
	respondJSON(w, http.StatusOK, map[string]any{"released": released, "results": results})
}

// isLeaveStatusFlip reports whether a raw status edit would move a day into or
// out of leave, which must go through the leave corrections above instead.
func isLeaveStatusFlip(from, to string) bool {
	return to != "" && to != from && (to == "leave" || from == "leave")
}
