package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/service"
)

// RequestsHandler serves the merged, paginated list behind the Pengajuan and
// Persetujuan pages: leave, overtime, attendance permits and shift changes in
// one query, so a page fetches 25 rows instead of every request ever filed.
//
// The per-type list endpoints stay as they are (other screens use them); this
// one only reads.
type RequestsHandler struct {
	pool *pgxpool.Pool
}

func NewRequestsHandler(pool *pgxpool.Pool) *RequestsHandler {
	return &RequestsHandler{pool: pool}
}

// Each branch of the UNION produces the same columns, in this order:
//
//	type, id, employee_id, date, end_date, status, is_backdated, reason,
//	created_at, leave_type_name, is_paid, day_count, hours, permit_type,
//	shift_name, shift_code, prev_shift_name, prev_shift_code, division_name,
//	requested_by, search_extra, att_kind, att_check_in, att_check_out,
//	att_prev_status
//
// search_extra is the type-specific text the search box should also match
// (leave type, permit label, shift names).
var requestSources = map[string]string{
	"leave": `
SELECT 'leave'::text AS type, lr.id, lr.employee_id, lr.start_date AS date, lr.end_date,
       lr.status, lr.is_backdated, COALESCE(lr.reason, '') AS reason, lr.created_at,
       lt.name AS leave_type_name, lt.is_paid, lr.day_count, NULL::float8 AS hours,
       NULL::text AS permit_type, NULL::text AS shift_name, NULL::text AS shift_code,
       NULL::text AS prev_shift_name, NULL::text AS prev_shift_code,
       NULL::text AS division_name, NULL::text AS requested_by, lt.name AS search_extra,
       NULL::text AS att_kind, NULL::text AS att_check_in, NULL::text AS att_check_out,
       NULL::text AS att_prev_status
FROM leave_requests lr
JOIN leave_types lt ON lt.id = lr.leave_type_id`,

	"overtime": `
SELECT 'overtime'::text, o.id, o.employee_id, o.date, o.date,
       o.status, false, COALESCE(o.reason, ''), o.created_at,
       NULL::text, NULL::bool, NULL::int, o.hours::float8,
       NULL::text, NULL::text, NULL::text, NULL::text, NULL::text,
       NULL::text, NULL::text, ''::text, NULL::text, NULL::text, NULL::text, NULL::text
FROM overtime_requests o`,

	"permission": `
SELECT 'permission'::text, p.id, p.employee_id, p.date, p.date,
       p.status, p.is_backdated, p.reason, p.created_at,
       NULL::text, NULL::bool, NULL::int, NULL::float8,
       p.type, NULL::text, NULL::text, NULL::text, NULL::text,
       NULL::text, NULL::text,
       CASE p.type WHEN 'late_arrival' THEN 'Izin Masuk Siang'
                   WHEN 'early_departure' THEN 'Izin Pulang Awal'
                   WHEN 'off_site' THEN 'Dinas Luar' ELSE '' END, NULL::text, NULL::text, NULL::text, NULL::text
FROM attendance_permissions p`,

	"shift": `
SELECT 'shift'::text, cr.id, cr.employee_id, cr.date, cr.date,
       cr.status, false, COALESCE(cr.reason, ''), cr.requested_at,
       NULL::text, NULL::bool, NULL::int, NULL::float8,
       NULL::text, sd.name, sd.code, ps.name, ps.code,
       COALESCE(d.name, hd.name), u.username,
       concat_ws(' ', sd.name, sd.code, ps.name, ps.code), NULL::text, NULL::text, NULL::text, NULL::text
FROM shift_change_requests cr
JOIN employees se ON se.id = cr.employee_id
LEFT JOIN shift_definitions sd ON sd.id = cr.shift_id
LEFT JOIN shift_definitions ps ON ps.id = cr.prev_shift_id
LEFT JOIN divisions d ON d.id = cr.division_id
LEFT JOIN divisions hd ON hd.id = se.division_id
LEFT JOIN users u ON u.id = cr.requested_by`,

	// Ubah Status Kehadiran (attendance_status_requests, migration 101).
	"attendance": `
SELECT 'attendance'::text, a.id, a.employee_id, a.date, a.date,
       a.status, a.is_backdated, a.reason, a.created_at,
       NULL::text, NULL::bool, NULL::int, NULL::float8,
       NULL::text, sd.name, sd.code, ps.name, ps.code,
       NULL::text, au.username,
       CASE a.kind WHEN 'present' THEN 'Hadir' WHEN 'late' THEN 'Terlambat'
                   WHEN 'no_punch' THEN 'Hadir Tanpa Absen' WHEN 'shift' THEN 'Atur Shift'
                   ELSE 'Alpa' END || COALESCE(' ' || sd.name || ' ' || sd.code, ''),
       a.kind,
       to_char(a.check_in AT TIME ZONE 'Asia/Jakarta', 'HH24:MI'),
       to_char(a.check_out AT TIME ZONE 'Asia/Jakarta', 'HH24:MI'),
       a.prev_status
FROM attendance_status_requests a
LEFT JOIN shift_definitions sd ON sd.id = a.shift_id
LEFT JOIN shift_definitions ps ON ps.id = a.prev_shift_id
LEFT JOIN users au ON au.id = a.created_by`,
}

var requestTypeOrder = []string{"leave", "overtime", "permission", "shift", "attendance"}

type requestRow struct {
	Type          string  `json:"type"`
	ID            string  `json:"id"`
	EmployeeID    string  `json:"employee_id"`
	EmployeeName  string  `json:"employee_name"`
	EmployeeCode  string  `json:"employee_code"`
	PhotoPath     *string `json:"photo_path"`
	FacePhotoPath *string `json:"face_photo_path"`
	// The employee's running performance score this month (100 until
	// evaluated), shown to the approver for reference.
	CurrentScore        int      `json:"current_score"`
	BranchID            *string  `json:"branch_id"`
	BranchName          *string  `json:"branch_name"`
	Date                string   `json:"date"`
	EndDate             string   `json:"end_date"`
	Status              string   `json:"status"`
	IsBackdated         bool     `json:"is_backdated"`
	Reason              string   `json:"reason"`
	CreatedAt           string   `json:"created_at"`
	LeaveTypeName       *string  `json:"leave_type_name,omitempty"`
	IsPaid              *bool    `json:"is_paid,omitempty"`
	DayCount            *int32   `json:"day_count,omitempty"`
	Hours               *float64 `json:"hours,omitempty"`
	PermitType          *string  `json:"permit_type,omitempty"`
	PermitLabel         string   `json:"permit_label,omitempty"`
	ShiftName           *string  `json:"shift_name,omitempty"`
	ShiftCode           *string  `json:"shift_code,omitempty"`
	PrevShiftName       *string  `json:"prev_shift_name,omitempty"`
	PrevShiftCode       *string  `json:"prev_shift_code,omitempty"`
	DivisionName        *string  `json:"division_name,omitempty"`
	RequestedByUsername *string  `json:"requested_by_username,omitempty"`
	// Ubah Status Kehadiran: target kind, times (HH:MM WIB) and the day's
	// status when filed ('' = no record).
	AttKind       *string `json:"att_kind,omitempty"`
	AttCheckIn    *string `json:"att_check_in,omitempty"`
	AttCheckOut   *string `json:"att_check_out,omitempty"`
	AttPrevStatus *string `json:"att_prev_status,omitempty"`
	Expired       bool    `json:"expired"`
}

// List — GET /api/hr/requests
//
//	types=leave,overtime,permission,shift,attendance  (CSV; default all)
//	status=pending|approved|rejected|cancelled|superseded  (default any)
//	branch_id=<uuid>   month=YYYY-MM   q=<search>
//	sort=asc|desc (by date, default desc)   page=1   limit=25 (max 100)
//
// Responds {data, page, limit, total}. A branch operator is forced onto their
// own branch and never sees shift changes (not part of their allowlisted reach).
func (h *RequestsHandler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scopedBranchID, scoped := scopedBranchString(r)

	// Which sources to read.
	want := map[string]bool{}
	if v := strings.TrimSpace(q.Get("types")); v != "" {
		for _, t := range strings.Split(v, ",") {
			t = strings.TrimSpace(t)
			if _, ok := requestSources[t]; !ok {
				respondError(w, http.StatusBadRequest, "jenis pengajuan tidak dikenal: "+t)
				return
			}
			want[t] = true
		}
	} else {
		for _, t := range requestTypeOrder {
			want[t] = true
		}
	}
	if scoped {
		delete(want, "shift")
	}
	var parts []string
	for _, t := range requestTypeOrder {
		if want[t] {
			parts = append(parts, requestSources[t])
		}
	}

	page, limit := 1, 25
	if v, err := strconv.Atoi(q.Get("page")); err == nil && v > 0 {
		page = v
	}
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 && v <= 100 {
		limit = v
	}
	if len(parts) == 0 {
		respondJSON(w, http.StatusOK, map[string]any{"data": []requestRow{}, "page": page, "limit": limit, "total": 0})
		return
	}

	var conds []string
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }

	if s := strings.TrimSpace(q.Get("status")); s != "" {
		conds = append(conds, "r.status = "+arg(s))
	}
	branchID := strings.TrimSpace(q.Get("branch_id"))
	if scoped {
		branchID = scopedBranchID
	}
	if branchID != "" {
		if _, err := parseUUID(branchID); err != nil {
			respondError(w, http.StatusBadRequest, "branch_id tidak valid")
			return
		}
		conds = append(conds, "e.branch_id = "+arg(branchID)+"::uuid")
	}
	if m := strings.TrimSpace(q.Get("month")); m != "" {
		start, err := parseMonth(m)
		if err != nil {
			respondError(w, http.StatusBadRequest, "format bulan tidak valid (YYYY-MM)")
			return
		}
		end := start.AddDate(0, 1, -1)
		// A leave spanning the month boundary belongs to both months.
		conds = append(conds, fmt.Sprintf("r.date <= %s AND r.end_date >= %s",
			arg(pgtype.Date{Time: end, Valid: true}), arg(pgtype.Date{Time: start, Valid: true})))
	}
	if s := strings.TrimSpace(q.Get("q")); s != "" {
		p := arg("%" + escapeLike(strings.ToLower(s)) + "%")
		conds = append(conds, fmt.Sprintf(`(lower(e.full_name) LIKE %[1]s OR lower(e.employee_code) LIKE %[1]s
			OR lower(r.reason) LIKE %[1]s OR lower(r.search_extra) LIKE %[1]s)`, p))
	}

	// The column list names the derived table's columns whichever source comes
	// first (a UNION otherwise takes its names from its first branch).
	from := "FROM (" + strings.Join(parts, "\nUNION ALL\n") + `) r(type, id, employee_id, date, end_date,
  status, is_backdated, reason, created_at, leave_type_name, is_paid, day_count, hours,
  permit_type, shift_name, shift_code, prev_shift_name, prev_shift_code, division_name,
  requested_by, search_extra, att_kind, att_check_in, att_check_out, att_prev_status)
JOIN employees e ON e.id = r.employee_id
LEFT JOIN branches b ON b.id = e.branch_id`
	where := ""
	if len(conds) > 0 {
		where = "\nWHERE " + strings.Join(conds, " AND ")
	}

	ctx := r.Context()
	var total int
	if err := h.pool.QueryRow(ctx, "SELECT count(*) "+from+where, args...).Scan(&total); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menghitung pengajuan")
		return
	}

	dir := "DESC"
	if strings.EqualFold(q.Get("sort"), "asc") {
		dir = "ASC"
	}
	listArgs := append([]any{}, args...)
	listArgs = append(listArgs, limit, (page-1)*limit,
		pgtype.Date{Time: service.FirstOfMonth(service.TodayWIB()), Valid: true})
	sql := fmt.Sprintf(`
SELECT r.type, r.id::text, r.employee_id::text, e.full_name, e.employee_code,
       e.photo_path,
       (SELECT fp.photo_path FROM employee_face_photos fp WHERE fp.employee_id = e.id ORDER BY fp.captured_at DESC, fp.created_at DESC LIMIT 1),
       COALESCE((SELECT ps.score FROM performance_scores ps
                 WHERE ps.employee_id = e.id AND ps.period_month = $%d), 100),
       e.branch_id::text, b.name, r.date, r.end_date, r.status, r.is_backdated, r.reason,
       to_char(r.created_at, 'YYYY-MM-DD"T"HH24:MI:SSOF'),
       r.leave_type_name, r.is_paid, r.day_count, r.hours, r.permit_type,
       r.shift_name, r.shift_code, r.prev_shift_name, r.prev_shift_code,
       r.division_name, r.requested_by,
       r.att_kind, r.att_check_in, r.att_check_out, r.att_prev_status
%s%s
ORDER BY r.date %s, r.created_at %s, r.id
LIMIT $%d OFFSET $%d`, len(args)+3, from, where, dir, dir, len(args)+1, len(args)+2)

	rows, err := h.pool.Query(ctx, sql, listArgs...)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil pengajuan")
		return
	}
	defer rows.Close()

	t0 := today()
	out := []requestRow{}
	for rows.Next() {
		var x requestRow
		var d, ed pgtype.Date
		if err := rows.Scan(&x.Type, &x.ID, &x.EmployeeID, &x.EmployeeName, &x.EmployeeCode,
			&x.PhotoPath, &x.FacePhotoPath, &x.CurrentScore, &x.BranchID, &x.BranchName, &d, &ed, &x.Status, &x.IsBackdated, &x.Reason, &x.CreatedAt,
			&x.LeaveTypeName, &x.IsPaid, &x.DayCount, &x.Hours, &x.PermitType,
			&x.ShiftName, &x.ShiftCode, &x.PrevShiftName, &x.PrevShiftCode,
			&x.DivisionName, &x.RequestedByUsername,
			&x.AttKind, &x.AttCheckIn, &x.AttCheckOut, &x.AttPrevStatus); err != nil {
			respondError(w, http.StatusInternalServerError, "gagal membaca pengajuan")
			return
		}
		x.Date = d.Time.Format("2006-01-02")
		x.EndDate = ed.Time.Format("2006-01-02")
		if x.PermitType != nil {
			x.PermitLabel = permissionTypes[*x.PermitType]
		}
		// Same rule as ListShiftChangeRequests: a pending change for a day that
		// has passed can only be rejected.
		x.Expired = x.Type == "shift" && d.Time.Before(t0)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal membaca pengajuan")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": out, "page": page, "limit": limit, "total": total})
}

// escapeLike makes a user's search text literal inside a LIKE pattern
// (PostgreSQL's default escape character is backslash).
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
