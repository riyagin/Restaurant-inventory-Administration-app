package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/handler"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/testutil"
)

// Ubah Status Kehadiran: a superuser's change applies at once; anyone else's
// waits for approval and is applied by it (single and bulk); a day owned by
// leave is refused.
func TestAttendanceStatusChange(t *testing.T) {
	pool := testutil.OpenDB(t)
	bg := context.Background()
	userID := createTestUser(t, pool)
	adminCtx := middleware.ContextWithClaims(bg, testClaims(userID))
	superClaims := testClaims(userID)
	superClaims.Role = middleware.RoleSuperuser
	superCtx := middleware.ContextWithClaims(bg, superClaims)
	queries := db.New(pool)
	h := handler.NewAttendanceStatusHandler(pool, queries)
	bulk := handler.NewBulkApprovalHandler(pool, queries, handler.NewLeaveHandler(pool, queries), handler.NewShiftHandler(pool, queries))

	suffix := uuid.NewString()[:8]
	branchID, positionID, empID, shiftID, leaveType := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(bg, sql, args...); err != nil {
			t.Fatalf("%s: %v", strings.Fields(sql)[2], err)
		}
	}
	mustExec(`INSERT INTO branches (id, name) VALUES ($1, 'BrStat-'||$2)`, branchID, suffix)
	mustExec(`INSERT INTO positions (id, name, is_active) VALUES ($1, 'PosStat-'||$2, true)`, positionID, suffix)
	mustExec(`INSERT INTO employees (id, employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'STAT-'||$2, 'Uji Status '||$2, '2026-10-01', $3, $4)`, empID, suffix, positionID, branchID)
	mustExec(`INSERT INTO shift_definitions (id, branch_id, code, name, start1, end1)
		VALUES ($1, $2, 'P', 'Pagi', '08:00', '16:00')`, shiftID, branchID)
	mustExec(`INSERT INTO shift_assignments (employee_id, date, shift_id)
		SELECT $1, d::date, $2 FROM generate_series('2026-11-02'::date, '2026-11-06'::date, interval '1 day') d`, empID, shiftID)
	mustExec(`INSERT INTO leave_types (id, name, is_paid, uses_quota) VALUES ($1, 'SakitStat-'||$2, true, false)`, leaveType, suffix)
	// Reconciled Alpa days with nothing on them, and one approved leave day.
	mustExec(`INSERT INTO attendance_records (employee_id, date, status)
		SELECT $1, d::date, 'absent' FROM generate_series('2026-11-02'::date, '2026-11-05'::date, interval '1 day') d`, empID)
	mustExec(`INSERT INTO leave_requests (employee_id, leave_type_id, start_date, end_date, day_count, status)
		VALUES ($1, $2, '2026-11-06', '2026-11-06', 1, 'approved')`, empID, leaveType)
	mustExec(`INSERT INTO attendance_records (employee_id, date, status) VALUES ($1, '2026-11-06', 'leave')`, empID)
	t.Cleanup(func() {
		pool.Exec(bg, `DELETE FROM activity_log WHERE entity_id IN (SELECT id FROM attendance_status_requests WHERE employee_id = $1)`, empID)
		pool.Exec(bg, `DELETE FROM attendance_status_requests WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM performance_violations WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM performance_scores WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM attendance_records WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM leave_requests WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM shift_assignments WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM leave_types WHERE id = $1`, leaveType)
		pool.Exec(bg, `DELETE FROM employees WHERE id = $1`, empID)
		pool.Exec(bg, `DELETE FROM shift_definitions WHERE id = $1`, shiftID)
		pool.Exec(bg, `DELETE FROM positions WHERE id = $1`, positionID)
		pool.Exec(bg, `DELETE FROM branches WHERE id = $1`, branchID)
	})

	type day struct {
		status, inSrc            string
		late                     bool
		lateMin                  int
		noPunch, missingCheckout bool
	}
	read := func(date string) day {
		t.Helper()
		var d day
		if err := pool.QueryRow(bg, `SELECT status, COALESCE(check_in_source, ''), is_late, late_minutes, is_no_punch, is_missing_checkout
			FROM attendance_records WHERE employee_id = $1 AND date = $2`, empID, date).
			Scan(&d.status, &d.inSrc, &d.late, &d.lateMin, &d.noPunch, &d.missingCheckout); err != nil {
			t.Fatalf("read %s: %v", date, err)
		}
		return d
	}
	create := func(ctx context.Context, body map[string]any) (int, map[string]any) {
		t.Helper()
		body["employee_id"] = empID.String()
		rr := postJSON(t, h.Create, ctx, body)
		var out map[string]any
		decodeJSON(t, rr, &out)
		return rr.Code, out
	}

	// ── Superuser: Terlambat 09:30–16:00 applies at once ─────────────────────
	code, out := create(superCtx, map[string]any{"date": "2026-11-02", "kind": "late",
		"check_in": "09:30", "check_out": "16:00", "reason": "lupa absen, datang terlambat"})
	if code != http.StatusCreated || out["applied"] != true || out["status"] != "approved" {
		t.Fatalf("superuser create: %d %v", code, out)
	}
	if d := read("2026-11-02"); d.status != "present" || d.inSrc != "manual" || !d.late || d.lateMin != 90 {
		t.Errorf("after superuser change: %+v, want present/manual, late 90 min", d)
	}

	// ── Admin: Hadir 08:00 (no check-out) is a pending request ──────────────
	code, out = create(adminCtx, map[string]any{"date": "2026-11-03", "kind": "present",
		"check_in": "08:00", "reason": "hadir, mesin absen mati"})
	if code != http.StatusCreated || out["applied"] != false || out["status"] != "pending" {
		t.Fatalf("admin create: %d %v", code, out)
	}
	reqID := out["id"].(string)
	if d := read("2026-11-03"); d.status != "absent" {
		t.Errorf("pending request changed the day: %+v", d)
	}
	// A second request for the same day is refused while one waits.
	if code, out := create(adminCtx, map[string]any{"date": "2026-11-03", "kind": "absent", "reason": "x"}); code != http.StatusConflict {
		t.Errorf("duplicate pending: %d %v, want 409", code, out)
	}
	if rr := callWithID(t, h.Approve, adminCtx, http.MethodPost, reqID, map[string]any{}); rr.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rr.Code, rr.Body)
	}
	if d := read("2026-11-03"); d.status != "present" || d.late || !d.missingCheckout {
		t.Errorf("after approval: %+v, want present, on time, missing check-out", d)
	}
	if rr := callWithID(t, h.Approve, adminCtx, http.MethodPost, reqID, map[string]any{}); rr.Code != http.StatusBadRequest {
		t.Errorf("approving twice: %d, want 400", rr.Code)
	}

	// ── Superuser: the same day back to Alpa ───────────────────────────────
	if code, out := create(superCtx, map[string]any{"date": "2026-11-02", "kind": "absent", "reason": "ternyata tidak masuk"}); code != http.StatusCreated {
		t.Fatalf("to absent: %d %v", code, out)
	}
	if d := read("2026-11-02"); d.status != "absent" || d.late {
		t.Errorf("after Alpa: %+v", d)
	}

	// ── Hadir Tanpa Absen, through the bulk approval ────────────────────────
	code, out = create(adminCtx, map[string]any{"date": "2026-11-04", "kind": "no_punch", "reason": "lupa absen"})
	if code != http.StatusCreated {
		t.Fatalf("no_punch create: %d %v", code, out)
	}
	rr := postJSON(t, bulk.Approve, adminCtx, map[string]any{
		"items":             []map[string]string{{"type": "attendance", "id": out["id"].(string)}},
		"include_backdated": true,
	})
	var bres struct {
		Results []struct{ Status, Error string } `json:"results"`
	}
	decodeJSON(t, rr, &bres)
	if len(bres.Results) != 1 || bres.Results[0].Status != "ok" {
		t.Fatalf("bulk approve: %d %s", rr.Code, rr.Body)
	}
	if d := read("2026-11-04"); d.status != "present" || !d.noPunch {
		t.Errorf("after bulk no_punch: %+v", d)
	}

	// ── Refused: a leave day, a future day, a missing check-in ──────────────
	if code, out := create(superCtx, map[string]any{"date": "2026-11-06", "kind": "present", "check_in": "08:00", "reason": "x"}); code != http.StatusUnprocessableEntity {
		t.Errorf("leave day: %d %v, want 422", code, out)
	}
	if code, out := create(superCtx, map[string]any{"date": "2099-01-01", "kind": "absent", "reason": "x"}); code != http.StatusUnprocessableEntity {
		t.Errorf("future day: %d %v, want 422", code, out)
	}
	if code, out := create(superCtx, map[string]any{"date": "2026-11-05", "kind": "present", "reason": "x"}); code != http.StatusUnprocessableEntity {
		t.Errorf("present without check-in: %d %v, want 422", code, out)
	}

	// ── Shifts set after the fact ────────────────────────────────────────────
	// 2026-11-09: Alpa, no shift rostered. Terlambat 09:30 with the shift set
	// is judged late against it; without a shift it would be "Tanpa Shift".
	mustExec(`INSERT INTO attendance_records (employee_id, date, status) VALUES ($1, '2026-11-09', 'absent')`, empID)
	if code, out := create(superCtx, map[string]any{"date": "2026-11-09", "kind": "late",
		"check_in": "09:30", "check_out": "16:00", "shift_id": shiftID.String(), "reason": "shift lupa dijadwalkan"}); code != http.StatusCreated {
		t.Fatalf("late + shift: %d %v", code, out)
	}
	if d := read("2026-11-09"); !d.late || d.lateMin != 90 {
		t.Errorf("late + shift: %+v, want late 90", d)
	}
	var rostered int
	pool.QueryRow(bg, `SELECT count(*) FROM shift_assignments WHERE employee_id = $1 AND date = '2026-11-09' AND shift_id = $2`, empID, shiftID).Scan(&rostered)
	if rostered != 1 {
		t.Errorf("shift not rostered on 2026-11-09")
	}
	// 2026-11-10: present 09:00 with no shift — not judged. A shift-only
	// change (admin → approval) rosters it and the day becomes late.
	mustExec(`INSERT INTO attendance_records (employee_id, date, status, check_in, check_in_source)
		VALUES ($1, '2026-11-10', 'present', '2026-11-10 09:00+07', 'manual')`, empID)
	if code, out := create(adminCtx, map[string]any{"date": "2026-11-10", "kind": "shift", "reason": "x"}); code != http.StatusBadRequest {
		t.Errorf("shift kind without shift_id: %d %v, want 400", code, out)
	}
	otherBranchShift := uuid.New()
	mustExec(`INSERT INTO shift_definitions (id, branch_id, code, name, start1, end1)
		SELECT $1, id, 'X'||$2, 'Lain', '08:00', '16:00' FROM branches WHERE id <> $3 LIMIT 1`, otherBranchShift, suffix, branchID)
	t.Cleanup(func() { pool.Exec(bg, `DELETE FROM shift_definitions WHERE id = $1`, otherBranchShift) })
	if code, out := create(adminCtx, map[string]any{"date": "2026-11-10", "kind": "shift",
		"shift_id": otherBranchShift.String(), "reason": "x"}); code != http.StatusUnprocessableEntity {
		t.Errorf("another branch's shift: %d %v, want 422", code, out)
	}
	if d := read("2026-11-10"); d.late {
		t.Fatalf("unrostered day judged late: %+v", d)
	}
	code, out = create(adminCtx, map[string]any{"date": "2026-11-10", "kind": "shift", "shift_id": shiftID.String(), "reason": "jadwal tertinggal"})
	if code != http.StatusCreated || out["status"] != "pending" {
		t.Fatalf("shift-only create: %d %v", code, out)
	}
	if rr := callWithID(t, h.Approve, adminCtx, http.MethodPost, out["id"].(string), map[string]any{}); rr.Code != http.StatusOK {
		t.Fatalf("approve shift-only: %d %s", rr.Code, rr.Body)
	}
	if d := read("2026-11-10"); d.status != "present" || !d.late || d.lateMin != 60 {
		t.Errorf("after shift-only: %+v, want present, late 60", d)
	}

	// ── History: editability and the pending request per day ───────────────
	code, out = create(adminCtx, map[string]any{"date": "2026-11-05", "kind": "absent", "reason": "tetap alpa"})
	if code != http.StatusCreated {
		t.Fatalf("pending for history: %d %v", code, out)
	}
	hreq := httptest.NewRequest(http.MethodGet, "/?to=2026-11-10", http.NoBody)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", empID.String())
	hreq = hreq.WithContext(context.WithValue(adminCtx, chi.RouteCtxKey, rctx))
	hr := httptest.NewRecorder()
	h.History(hr, hreq)
	if hr.Code != http.StatusOK {
		t.Fatalf("history: %d %s", hr.Code, hr.Body)
	}
	var hist struct {
		ApplyDirectly bool `json:"apply_directly"`
		Shifts        []struct {
			ID string `json:"id"`
		} `json:"shifts"`
		Days []struct {
			Date     string  `json:"date"`
			Editable bool    `json:"editable"`
			RecordID *string `json:"record_id"`
			Pending  *struct {
				Kind string `json:"kind"`
			} `json:"pending_request"`
		} `json:"days"`
	}
	decodeJSON(t, hr, &hist)
	if hist.ApplyDirectly {
		t.Error("admin must not apply directly")
	}
	if len(hist.Shifts) != 1 || hist.Shifts[0].ID != shiftID.String() {
		t.Errorf("assignable shifts = %+v, want only the branch's own", hist.Shifts)
	}
	seen := map[string]bool{}
	for _, d := range hist.Days {
		switch d.Date {
		case "2026-11-06":
			seen[d.Date] = true
			if d.Editable {
				t.Error("leave day 2026-11-06 is editable")
			}
		case "2026-11-05":
			seen[d.Date] = true
			if !d.Editable || d.Pending == nil || d.Pending.Kind != "absent" || d.RecordID == nil {
				t.Errorf("2026-11-05: editable=%v pending=%v record=%v", d.Editable, d.Pending, d.RecordID)
			}
		}
	}
	if !seen["2026-11-05"] || !seen["2026-11-06"] {
		t.Errorf("history window missing days: %v", seen)
	}

	// A month range (the employee page's Absensi tab), and its cap.
	getHistory := func(q string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/?"+q, http.NoBody)
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", empID.String())
		rr := httptest.NewRecorder()
		h.History(rr, req.WithContext(context.WithValue(adminCtx, chi.RouteCtxKey, rc)))
		return rr
	}
	mr := getHistory("from=2026-11-01&to=2026-11-30")
	var month struct {
		From string     `json:"from"`
		To   string     `json:"to"`
		Days []struct{} `json:"days"`
	}
	decodeJSON(t, mr, &month)
	if mr.Code != http.StatusOK || month.From != "2026-11-01" || month.To != "2026-11-30" || len(month.Days) != 30 {
		t.Errorf("month range: %d %s–%s, %d days", mr.Code, month.From, month.To, len(month.Days))
	}
	if rr := getHistory("from=2026-08-01&to=2026-11-30"); rr.Code != http.StatusBadRequest {
		t.Errorf("over-long range: %d, want 400", rr.Code)
	}
}
