package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// Ubah Status Kehadiran (migration 101, service/attendance_status_change.go).
//
// The attendance dashboard opens an employee's recent history and lets the
// user set a day's status — Hadir, Terlambat, Hadir Tanpa Absen or Alpa — for
// the days that carry nothing to correct. A superuser's change applies at
// once (stored as an approved request, for the audit trail); anyone else's is
// a request that waits in Persetujuan. Approval re-checks the day, so a day
// that has since become leave or been corrected another way is refused rather
// than overwritten.

type AttendanceStatusHandler struct {
	pool    *pgxpool.Pool
	queries *db.Queries
}

func NewAttendanceStatusHandler(pool *pgxpool.Pool, queries *db.Queries) *AttendanceStatusHandler {
	return &AttendanceStatusHandler{pool: pool, queries: queries}
}

// canApplyStatusDirectly: only the superuser skips approval.
func canApplyStatusDirectly(ctx context.Context) bool {
	return middleware.RoleFromCtx(ctx) == middleware.RoleSuperuser
}

type statusRequestView struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	KindLabel    string  `json:"kind_label"`
	CheckIn      *string `json:"check_in"`  // RFC3339 (WIB)
	CheckOut     *string `json:"check_out"` // RFC3339 (WIB)
	Reason       string  `json:"reason"`
	Status       string  `json:"status"`
	CreatedBy    string  `json:"created_by_username"`
	CreatedAt    string  `json:"created_at"`
	DecidedBy    string  `json:"decided_by_username"`
	ShiftName    string  `json:"shift_name"` // "Pagi (P)" when the change sets a shift
	DecisionNote string  `json:"decision_note"`
}

type historyDayView struct {
	service.HistoryDay
	Editable     bool               `json:"editable"`
	LockedReason string             `json:"locked_reason,omitempty"`
	Pending      *statusRequestView `json:"pending_request"`
}

// historyMaxRangeDays bounds an explicit ?from= range (a month and a bit).
const historyMaxRangeDays = 62

// History — GET /api/hr/attendance/employees/{id}/history?from=&to=YYYY-MM-DD
//
// The same builder as the employee page (service.GetAttendanceHistory): by
// default the 30 days ending on `to` (default today, never later); with `from`,
// [from, to] up to historyMaxRangeDays. Each day carries its editability and
// any pending status change.
func (h *AttendanceStatusHandler) History(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	ctx := r.Context()
	emp := pgtype.UUID{Bytes: id, Valid: true}
	if !requireEmployeeInScope(w, r, h.queries, emp) {
		return
	}
	e, err := h.queries.GetEmployeeByID(ctx, emp)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "karyawan tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil data karyawan")
		return
	}

	t0 := service.TodayWIB()
	to := t0
	if v := strings.TrimSpace(r.URL.Query().Get("to")); v != "" {
		d, err := time.Parse("2006-01-02", v)
		if err != nil {
			respondError(w, http.StatusBadRequest, "format tanggal tidak valid (YYYY-MM-DD)")
			return
		}
		if d.Before(t0) {
			to = d
		}
	}
	from := to.AddDate(0, 0, -(service.HistoryWindowDays - 1))
	if v := strings.TrimSpace(r.URL.Query().Get("from")); v != "" {
		d, err := time.Parse("2006-01-02", v)
		if err != nil {
			respondError(w, http.StatusBadRequest, "format tanggal tidak valid (YYYY-MM-DD)")
			return
		}
		if d.After(to) || to.Sub(d) > (historyMaxRangeDays-1)*24*time.Hour {
			respondError(w, http.StatusBadRequest, fmt.Sprintf("rentang riwayat maksimal %d hari", historyMaxRangeDays))
			return
		}
		from = d
	}
	hist, err := service.GetAttendanceHistoryRange(ctx, h.pool, h.queries, emp, from, to)
	if err != nil {
		log.Printf("attendance status history (emp=%s): %v", id, err)
		respondError(w, http.StatusInternalServerError, "gagal mengambil riwayat kehadiran")
		return
	}

	pending, err := h.listRequests(ctx, h.pool, `r.employee_id = $1 AND r.status = 'pending'
		AND r.date BETWEEN $2::date AND $3::date`, emp, hist.From, hist.To)
	if err != nil {
		log.Printf("attendance status history pending: %v", err)
		respondError(w, http.StatusInternalServerError, "gagal mengambil pengajuan perubahan status")
		return
	}
	byDate := map[string]*statusRequestView{}
	for i := range pending {
		byDate[pending[i].date] = &pending[i].statusRequestView
	}

	days := make([]historyDayView, 0, len(hist.Days))
	for _, d := range hist.Days {
		v := historyDayView{HistoryDay: d, Pending: byDate[d.Date]}
		v.LockedReason = historyDayLock(d, e.JoinDate)
		if v.LockedReason == "" && e.Status != "active" &&
			(!e.ResignDate.Valid || d.Date > e.ResignDate.Time.Format("2006-01-02")) {
			v.LockedReason = "Karyawan sudah keluar"
		}
		v.Editable = v.LockedReason == ""
		days = append(days, v)
	}

	shifts, err := h.assignableShifts(ctx, emp)
	if err != nil {
		log.Printf("attendance status history shifts: %v", err)
		respondError(w, http.StatusInternalServerError, "gagal mengambil daftar shift")
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"shifts": shifts,
		"employee": map[string]any{
			"id": e.ID, "full_name": e.FullName, "employee_code": e.EmployeeCode,
			"join_date": e.JoinDate,
		},
		"from": hist.From, "to": hist.To, "today": t0.Format("2006-01-02"),
		"summary":        hist.Summary,
		"days":           days,
		"apply_directly": canApplyStatusDirectly(ctx),
		"can_approve":    middleware.HasRole(ctx, middleware.RoleManager),
	})
}

type assignableShift struct {
	ID     string `json:"id"`
	Code   string `json:"code"`
	Name   string `json:"name"`
	Start1 string `json:"start1"`
	End1   string `json:"end1"`
	Start2 string `json:"start2"`
	End2   string `json:"end2"`
}

// assignableShifts lists the shifts the employee may be rostered on — active
// shifts of their branch, delivery-only ones only for DO staff (the same rule
// service.ValidateStatusChangeShift enforces).
func (h *AttendanceStatusHandler) assignableShifts(ctx context.Context, emp pgtype.UUID) ([]assignableShift, error) {
	rows, err := h.pool.Query(ctx, `
		SELECT sd.id::text, sd.code, sd.name, to_char(sd.start1, 'HH24:MI'), to_char(sd.end1, 'HH24:MI'),
		       COALESCE(to_char(sd.start2, 'HH24:MI'), ''), COALESCE(to_char(sd.end2, 'HH24:MI'), '')
		FROM employees e
		JOIN shift_definitions sd ON sd.branch_id = e.branch_id
		WHERE e.id = $1 AND sd.is_active AND (NOT sd.delivery_only OR e.is_delivery_staff)
		ORDER BY sd.sort_order, sd.start1, sd.code`, emp)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []assignableShift{}
	for rows.Next() {
		var s assignableShift
		if err := rows.Scan(&s.ID, &s.Code, &s.Name, &s.Start1, &s.End1, &s.Start2, &s.End2); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// historyDayLock mirrors service.StatusChangeBlockedReason from the history row
// alone, so the dialog can grey a day out without a query per day. The server
// re-checks on create and on approval.
func historyDayLock(d service.HistoryDay, join pgtype.Date) string {
	if join.Valid && d.Date < join.Time.Format("2006-01-02") {
		return "Sebelum tanggal bergabung"
	}
	switch {
	case d.Status != nil && *d.Status == "leave", d.LeaveType != nil:
		return "Libur — ubah lewat Koreksi Kehadiran"
	case d.IsHalfDay:
		return "Setengah hari — batalkan dulu di Koreksi Kehadiran"
	case d.ServedShift:
		return "Ganti shift — batalkan dulu di Koreksi Kehadiran"
	}
	return ""
}

type statusRequestRow struct {
	statusRequestView
	employeeID pgtype.UUID
	date       string
}

// listRequests reads requests matching where (on alias r) with args.
func (h *AttendanceStatusHandler) listRequests(ctx context.Context, conn db.DBTX, where string, args ...any) ([]statusRequestRow, error) {
	rows, err := conn.Query(ctx, `
		SELECT r.id::text, r.employee_id, to_char(r.date, 'YYYY-MM-DD'), r.kind, r.check_in, r.check_out,
		       r.reason, r.status, COALESCE(cu.username, ''),
		       to_char(r.created_at, 'YYYY-MM-DD"T"HH24:MI:SSOF'),
		       COALESCE(du.username, ''), COALESCE(r.decision_note, ''),
		       COALESCE(sd.name || ' (' || sd.code || ')', '')
		FROM attendance_status_requests r
		LEFT JOIN shift_definitions sd ON sd.id = r.shift_id
		LEFT JOIN users cu ON cu.id = r.created_by
		LEFT JOIN users du ON du.id = r.decided_by
		WHERE `+where+`
		ORDER BY r.date DESC, r.created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []statusRequestRow{}
	for rows.Next() {
		var x statusRequestRow
		var in, outT pgtype.Timestamptz
		if err := rows.Scan(&x.ID, &x.employeeID, &x.date, &x.Kind, &in, &outT, &x.Reason, &x.Status,
			&x.CreatedBy, &x.CreatedAt, &x.DecidedBy, &x.DecisionNote, &x.ShiftName); err != nil {
			return nil, err
		}
		x.KindLabel = service.StatusChangeLabels[x.Kind]
		x.CheckIn, x.CheckOut = rfc3339WIB(in), rfc3339WIB(outT)
		out = append(out, x)
	}
	return out, rows.Err()
}

func rfc3339WIB(t pgtype.Timestamptz) *string {
	if !t.Valid {
		return nil
	}
	s := service.InWIB(t.Time).Format(time.RFC3339)
	return &s
}

func respondStatusChangeError(w http.ResponseWriter, err error, what string) {
	var b *service.ErrStatusChangeBlocked
	if errors.As(err, &b) {
		respondError(w, http.StatusUnprocessableEntity, b.Reason)
		return
	}
	log.Printf("attendance status %s: %v", what, err)
	respondError(w, http.StatusInternalServerError, "gagal "+what+" perubahan status kehadiran")
}

// Create — POST /api/hr/attendance-status-requests
//
//	{employee_id, date, kind: present|late|no_punch|absent,
//	 check_in?: "HH:MM", check_out?: "HH:MM", reason}
//
// Superuser: applied at once (201, applied: true). Anyone else: a pending
// request (201, applied: false).
func (h *AttendanceStatusHandler) Create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EmployeeID string `json:"employee_id"`
		Date       string `json:"date"`
		Kind       string `json:"kind"`
		CheckIn    string `json:"check_in"`
		CheckOut   string `json:"check_out"`
		ShiftID    string `json:"shift_id"` // optional; required for kind "shift"
		Reason     string `json:"reason"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	empID, err := parseUUID(body.EmployeeID)
	if err != nil {
		respondError(w, http.StatusBadRequest, "employee_id tidak valid")
		return
	}
	emp := pgtype.UUID{Bytes: empID, Valid: true}
	if !requireEmployeeInScope(w, r, h.queries, emp) {
		return
	}
	date, err := time.Parse("2006-01-02", strings.TrimSpace(body.Date))
	if err != nil {
		respondError(w, http.StatusBadRequest, "format tanggal tidak valid (YYYY-MM-DD)")
		return
	}
	if !service.ValidStatusChangeKind(body.Kind) {
		respondError(w, http.StatusBadRequest, "status tujuan tidak valid")
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		respondError(w, http.StatusBadRequest, "alasan perubahan wajib diisi")
		return
	}
	change := service.StatusChange{Kind: body.Kind}
	if body.Kind == service.StatusChangePresent || body.Kind == service.StatusChangeLate {
		change.CheckIn, change.CheckOut, err = service.StatusChangeTimes(date,
			strings.TrimSpace(body.CheckIn), strings.TrimSpace(body.CheckOut))
		if err != nil {
			respondStatusChangeError(w, err, "menyimpan")
			return
		}
	}
	if v := strings.TrimSpace(body.ShiftID); v != "" {
		sid, err := parseUUID(v)
		if err != nil {
			respondError(w, http.StatusBadRequest, "shift_id tidak valid")
			return
		}
		change.ShiftID = pgtype.UUID{Bytes: sid, Valid: true}
	}
	if change.Kind == service.StatusChangeShift && !change.ShiftID.Valid {
		respondError(w, http.StatusBadRequest, "pilih shift untuk hari ini")
		return
	}

	ctx := r.Context()
	direct := canApplyStatusDirectly(ctx)
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	rec, err := service.StatusChangeBlockedReason(ctx, qtx, tx, emp, date)
	if err != nil {
		respondStatusChangeError(w, err, "menyimpan")
		return
	}
	prev := ""
	if rec != nil {
		prev = rec.Status
	}
	shiftLabel := ""
	if change.ShiftID.Valid {
		if shiftLabel, err = service.ValidateStatusChangeShift(ctx, tx, emp, change.ShiftID); err != nil {
			respondStatusChangeError(w, err, "menyimpan")
			return
		}
	}
	var prevShift pgtype.UUID
	if err := tx.QueryRow(ctx, `SELECT (SELECT shift_id FROM shift_assignments WHERE employee_id = $1 AND date = $2)`,
		emp, pgtype.Date{Time: date, Valid: true}).Scan(&prevShift); err != nil {
		respondStatusChangeError(w, err, "menyimpan")
		return
	}

	userID := middleware.UserIDFromCtx(ctx)
	user := pgtype.UUID{Bytes: userID, Valid: userID != [16]byte{}}
	backdated := date.Before(service.TodayWIB())
	status := "pending"
	if direct {
		status = "approved"
	}
	var reqID pgtype.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO attendance_status_requests
		  (employee_id, date, kind, check_in, check_out, prev_status, reason, status, is_backdated,
		   created_by, decided_by, decided_at, shift_id, prev_shift_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::text, $9, $10::uuid,
		        CASE WHEN $8::text = 'approved' THEN $10::uuid END, CASE WHEN $8::text = 'approved' THEN now() END,
		        $11, $12)
		RETURNING id`,
		emp, pgtype.Date{Time: date, Valid: true}, change.Kind, timePtrTS(change.CheckIn), timePtrTS(change.CheckOut),
		prev, reason, status, backdated, user, change.ShiftID, prevShift).Scan(&reqID)
	if err != nil {
		if strings.Contains(err.Error(), "uq_attendance_status_requests_pending") {
			respondError(w, http.StatusConflict, "sudah ada perubahan status yang menunggu persetujuan untuk tanggal ini")
			return
		}
		respondStatusChangeError(w, err, "menyimpan")
		return
	}

	summary := statusChangeSummary(change, shiftLabel)
	desc := fmt.Sprintf("Mengajukan ubah status kehadiran %s → %s%s: %s",
		date.Format("2006-01-02"), summary, backdatedTag(backdated), reason)
	if direct {
		if _, err := service.ApplyStatusChange(ctx, tx, qtx, emp, date, change, "Ubah status: "+reason, user); err != nil {
			respondStatusChangeError(w, err, "menerapkan")
			return
		}
		desc = fmt.Sprintf("Mengubah status kehadiran %s → %s (superuser, langsung)%s: %s",
			date.Format("2006-01-02"), summary, backdatedTag(backdated), reason)
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID: userID, Username: middleware.UsernameFromCtx(ctx), Action: "CREATE",
		EntityType: "attendance_status_request", EntityID: reqID.Bytes, Description: desc,
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan perubahan status")
		return
	}
	respondJSON(w, http.StatusCreated, map[string]any{"id": reqID, "status": status, "applied": direct})
}

func timePtrTS(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func backdatedTag(b bool) string {
	if b {
		return " (MUNDUR TANGGAL)"
	}
	return ""
}

// statusChangeSummary: "Hadir 08:00–16:00", "Terlambat 09:15 · shift Pagi (P)",
// "Alpa", "Atur Shift · shift Pagi (P)".
func statusChangeSummary(c service.StatusChange, shiftLabel string) string {
	s := service.StatusChangeLabels[c.Kind]
	if c.CheckIn != nil {
		s += " " + service.InWIB(*c.CheckIn).Format("15:04")
		if c.CheckOut != nil {
			s += "–" + service.InWIB(*c.CheckOut).Format("15:04")
		}
	}
	if shiftLabel != "" {
		s += " · shift " + shiftLabel
	}
	return s
}

var errStatusRequestNotFound = errors.New("pengajuan perubahan status tidak ditemukan")

// decideStatusRequestInTx approves / rejects / cancels a pending request on tx
// and, on approval, applies it. Shared by the single buttons and the bulk
// approval. logSuffix is appended to the activity-log sentence.
func decideStatusRequestInTx(ctx context.Context, tx pgx.Tx, qtx *db.Queries, id pgtype.UUID, action, note, logSuffix string) error {
	var (
		emp          pgtype.UUID
		date         pgtype.Date
		kind, status string
		reason       string
		in, out      pgtype.Timestamptz
		backdated    bool
		shiftID      pgtype.UUID
		shiftLabel   string
	)
	err := tx.QueryRow(ctx, `SELECT a.employee_id, a.date, a.kind, a.status, a.reason, a.check_in, a.check_out,
		       a.is_backdated, a.shift_id, COALESCE(sd.name || ' (' || sd.code || ')', '')
		FROM attendance_status_requests a
		LEFT JOIN shift_definitions sd ON sd.id = a.shift_id
		WHERE a.id = $1 FOR UPDATE OF a`, id).
		Scan(&emp, &date, &kind, &status, &reason, &in, &out, &backdated, &shiftID, &shiftLabel)
	if errors.Is(err, pgx.ErrNoRows) {
		return errStatusRequestNotFound
	}
	if err != nil {
		return err
	}
	if status != "pending" {
		return errBulkNotPending
	}
	change := service.StatusChange{Kind: kind, ShiftID: shiftID}
	if in.Valid {
		t := in.Time
		change.CheckIn = &t
	}
	if out.Valid {
		t := out.Time
		change.CheckOut = &t
	}

	var newStatus, verb string
	switch action {
	case "approve":
		newStatus, verb = "approved", "Menyetujui"
	case "reject":
		newStatus, verb = "rejected", "Menolak"
	case "cancel":
		newStatus, verb = "cancelled", "Membatalkan"
	default:
		return errBulkUnknownKind
	}
	userID := middleware.UserIDFromCtx(ctx)
	user := pgtype.UUID{Bytes: userID, Valid: userID != [16]byte{}}
	if _, err := tx.Exec(ctx, `UPDATE attendance_status_requests
		SET status = $2, decided_by = $3, decided_at = now(), decision_note = $4
		WHERE id = $1`, id, newStatus, user, pgtype.Text{String: note, Valid: note != ""}); err != nil {
		return err
	}
	if action == "approve" {
		if _, err := service.ApplyStatusChange(ctx, tx, qtx, emp, date.Time, change, "Ubah status: "+reason, user); err != nil {
			return err
		}
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID: userID, Username: middleware.UsernameFromCtx(ctx), Action: "UPDATE",
		EntityType: "attendance_status_request", EntityID: id.Bytes,
		Description: fmt.Sprintf("%s ubah status kehadiran %s → %s%s%s",
			verb, date.Time.Format("2006-01-02"), statusChangeSummary(change, shiftLabel), backdatedTag(backdated), logSuffix),
	})
	return nil
}

func (h *AttendanceStatusHandler) decide(w http.ResponseWriter, r *http.Request, action string) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	_ = parseBody(r, &body)
	ctx := r.Context()
	pgID := pgtype.UUID{Bytes: id, Valid: true}

	var emp pgtype.UUID
	if err := h.pool.QueryRow(ctx, `SELECT employee_id FROM attendance_status_requests WHERE id = $1`, pgID).Scan(&emp); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, errStatusRequestNotFound.Error())
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil pengajuan")
		return
	}
	if !requireEmployeeInScope(w, r, h.queries, emp) {
		return
	}

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	if err := decideStatusRequestInTx(ctx, tx, h.queries.WithTx(tx), pgID, action, strings.TrimSpace(body.Note), ""); err != nil {
		if errors.Is(err, errBulkNotPending) {
			respondError(w, http.StatusBadRequest, "hanya pengajuan berstatus menunggu yang dapat diproses")
			return
		}
		respondStatusChangeError(w, err, "memproses")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan keputusan")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"id": pgID, "action": action})
}

// Approve — POST /api/hr/attendance-status-requests/{id}/approve (manager)
func (h *AttendanceStatusHandler) Approve(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, "approve")
}

// Reject — POST /api/hr/attendance-status-requests/{id}/reject (manager)
func (h *AttendanceStatusHandler) Reject(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, "reject")
}

// Cancel — POST /api/hr/attendance-status-requests/{id}/cancel (HR access; pending only)
func (h *AttendanceStatusHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, "cancel")
}
