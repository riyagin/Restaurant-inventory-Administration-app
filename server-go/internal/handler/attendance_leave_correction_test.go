package handler_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/handler"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/testutil"
)

// Leave changed after the fact, corrected from Koreksi Kehadiran:
//   - an employee planned three days of cuti and came in on the middle one —
//     only that day is given back, the leave is split around it, and the
//     allowance of the two kept days stays charged;
//   - an Alpha day turns out to have been a day off — it becomes a leave
//     request (cuti approved at once; Sakit waits unless a manager corrects);
//   - a bare status flip into leave is refused.
func TestLeaveCorrectionsFromAttendance(t *testing.T) {
	pool := testutil.OpenDB(t)
	bg := context.Background()
	userID := createTestUser(t, pool)
	adminCtx := middleware.ContextWithClaims(bg, testClaims(userID))
	mgrClaims := testClaims(userID)
	mgrClaims.Role = middleware.RoleManager
	mgrCtx := middleware.ContextWithClaims(bg, mgrClaims)
	q := db.New(pool)
	lh := handler.NewLeaveHandler(pool, q)
	ah := handler.NewAttendanceHandler(pool, q)

	suffix := uuid.NewString()[:8]
	branchID, positionID, empID := uuid.New(), uuid.New(), uuid.New()
	cutiType, sakitType := uuid.New(), uuid.New()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(bg, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	mustExec(`INSERT INTO branches (id, name) VALUES ($1, 'BrKoreksiLibur-'||$2)`, branchID, suffix)
	mustExec(`INSERT INTO positions (id, name, is_active) VALUES ($1, 'PosKoreksiLibur-'||$2, true)`, positionID, suffix)
	mustExec(`INSERT INTO employees (id, employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'KLIB-'||$2, 'Uji Koreksi Libur '||$2, '2026-01-05', $3, $4)`, empID, suffix, positionID, branchID)
	mustExec(`INSERT INTO leave_types (id, name, is_paid, uses_quota) VALUES
		($1, 'CutiKoreksi-'||$3, true, true), ($2, 'SakitKoreksi-'||$3, true, false)`, cutiType, sakitType, suffix)
	t.Cleanup(func() {
		pool.Exec(bg, `DELETE FROM activity_log WHERE entity_id IN (SELECT id FROM leave_requests WHERE employee_id = $1)
			OR entity_id IN (SELECT id FROM attendance_records WHERE employee_id = $1)`, empID)
		pool.Exec(bg, `DELETE FROM performance_violations WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM performance_scores WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM leave_requests WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM attendance_records WHERE employee_id = $1`, empID)
		pool.Exec(bg, `DELETE FROM leave_types WHERE id IN ($1, $2)`, cutiType, sakitType)
		pool.Exec(bg, `DELETE FROM employees WHERE id = $1`, empID)
		pool.Exec(bg, `DELETE FROM positions WHERE id = $1`, positionID)
		pool.Exec(bg, `DELETE FROM branches WHERE id = $1`, branchID)
	})
	var holidays int
	pool.QueryRow(bg, `SELECT count(*) FROM public_holidays WHERE date BETWEEN '2026-02-02' AND '2026-02-10'`).Scan(&holidays)
	if holidays > 0 {
		t.Skip("fixture dates fall on a public holiday")
	}

	recordID := func(day string) string {
		t.Helper()
		var id uuid.UUID
		if err := pool.QueryRow(bg, `SELECT id FROM attendance_records WHERE employee_id = $1 AND date = $2`, empID, day).Scan(&id); err != nil {
			t.Fatalf("record %s: %v", day, err)
		}
		return id.String()
	}
	status := func(day string) string {
		var s string
		pool.QueryRow(bg, `SELECT status FROM attendance_records WHERE employee_id = $1 AND date = $2`, empID, day).Scan(&s)
		return s
	}
	usage := func() map[string]bool {
		rows, err := pool.Query(bg, `SELECT to_char(date, 'YYYY-MM-DD') FROM leave_quota_usage WHERE employee_id = $1`, empID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var d string
			rows.Scan(&d)
			out[d] = true
		}
		return out
	}
	type span struct{ Start, End, Status string }
	activeLeave := func() []span {
		rows, err := pool.Query(bg, `SELECT to_char(start_date,'YYYY-MM-DD'), to_char(end_date,'YYYY-MM-DD'), status
			FROM leave_requests WHERE employee_id = $1 AND status <> 'cancelled' ORDER BY start_date`, empID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []span
		for rows.Next() {
			var s span
			rows.Scan(&s.Start, &s.End, &s.Status)
			out = append(out, s)
		}
		return out
	}

	// Planned: cuti Mon 2 – Wed 4 Feb 2026 (3 days of the allowance).
	rr := postJSON(t, lh.CreateLeaveRequest, adminCtx, map[string]any{
		"employee_id": empID.String(), "leave_type_id": cutiType.String(),
		"start_date": "2026-02-02", "end_date": "2026-02-04", "confirm_backdated": true,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("plan cuti: %d %s", rr.Code, rr.Body)
	}

	// A bare status flip out of leave is refused.
	rr = callWithID(t, ah.Update, adminCtx, http.MethodPut, recordID("2026-02-03"), map[string]any{"status": "absent", "note": "x"})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("raw flip out of leave: want 400, got %d %s", rr.Code, rr.Body)
	}

	// She came in on Tue 3 Feb after all.
	rr = callWithID(t, ah.ReleaseLeave, adminCtx, http.MethodPost, recordID("2026-02-03"), map[string]any{"note": ""})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("release without note: want 400, got %d", rr.Code)
	}
	rr = callWithID(t, ah.ReleaseLeave, adminCtx, http.MethodPost, recordID("2026-02-03"), map[string]any{"note": "rencana berubah, masuk kerja"})
	if rr.Code != http.StatusOK {
		t.Fatalf("release middle day: %d %s", rr.Code, rr.Body)
	}
	var rel struct {
		Outcome   string `json:"outcome"`
		DayStatus string `json:"day_status"`
	}
	decodeJSON(t, rr, &rel)
	if rel.Outcome != "split" {
		t.Errorf("outcome = %q, want split", rel.Outcome)
	}
	got := activeLeave()
	if len(got) != 2 || got[0] != (span{"2026-02-02", "2026-02-02", "approved"}) || got[1] != (span{"2026-02-04", "2026-02-04", "approved"}) {
		t.Errorf("leave after split = %+v, want 2 Feb and 4 Feb, both approved", got)
	}
	if u := usage(); len(u) != 2 || !u["2026-02-02"] || !u["2026-02-04"] {
		t.Errorf("allowance usage = %v, want 2 and 4 Feb only", u)
	}
	if s := status("2026-02-03"); s == "leave" {
		t.Errorf("released day still leave")
	}
	if status("2026-02-02") != "leave" || status("2026-02-04") != "leave" {
		t.Errorf("kept days changed: %s / %s", status("2026-02-02"), status("2026-02-04"))
	}
	// The tail must still count as the employee's leave on 4 Feb (it owns the usage).
	var tailOwns int
	pool.QueryRow(bg, `SELECT count(*) FROM leave_quota_usage u JOIN leave_requests lr ON lr.id = u.leave_request_id
		WHERE u.employee_id = $1 AND u.date = '2026-02-04' AND lr.start_date = '2026-02-04'`, empID).Scan(&tailOwns)
	if tailOwns != 1 {
		t.Errorf("4 Feb usage not moved to the split-off request")
	}

	// Releasing the single-day head cancels that request outright.
	rr = callWithID(t, ah.ReleaseLeave, adminCtx, http.MethodPost, recordID("2026-02-02"), map[string]any{"note": "masuk juga"})
	if rr.Code != http.StatusOK {
		t.Fatalf("release single day: %d %s", rr.Code, rr.Body)
	}
	decodeJSON(t, rr, &rel)
	if rel.Outcome != "cancelled" {
		t.Errorf("single-day outcome = %q, want cancelled", rel.Outcome)
	}

	// The released 3 Feb had no punch, so it is Alpha. It was a day off after
	// all: Alpa → Libur with cuti is approved at once and charges the allowance.
	if s := status("2026-02-03"); s != "absent" {
		t.Fatalf("3 Feb = %q, want absent before correcting to leave", s)
	}
	rr = callWithID(t, ah.MarkAsLeave, adminCtx, http.MethodPost, recordID("2026-02-03"),
		map[string]any{"leave_type_id": cutiType.String(), "note": "ternyata libur, lupa dicatat"})
	if rr.Code != http.StatusOK {
		t.Fatalf("alpa → cuti: %d %s", rr.Code, rr.Body)
	}
	if status("2026-02-03") != "leave" || !usage()["2026-02-03"] {
		t.Errorf("alpa → cuti: status %q, usage %v", status("2026-02-03"), usage())
	}
	// A second correction on the same day collides with the new request.
	mustExec(`UPDATE attendance_records SET status = 'absent' WHERE employee_id = $1 AND date = '2026-02-03'`, empID)
	rr = callWithID(t, ah.MarkAsLeave, adminCtx, http.MethodPost, recordID("2026-02-03"),
		map[string]any{"leave_type_id": cutiType.String(), "note": "lagi"})
	if rr.Code != http.StatusConflict {
		t.Errorf("overlapping correction: want 409, got %d", rr.Code)
	}

	// Sakit from a non-approver waits for a manager; the day stays Alpa.
	mustExec(`INSERT INTO attendance_records (employee_id, date, status) VALUES ($1, '2026-02-09', 'absent'), ($1, '2026-02-10', 'absent')`, empID)
	rr = callWithID(t, ah.MarkAsLeave, adminCtx, http.MethodPost, recordID("2026-02-09"),
		map[string]any{"leave_type_id": sakitType.String(), "note": "sakit, surat menyusul"})
	if rr.Code != http.StatusOK {
		t.Fatalf("alpa → sakit (admin): %d %s", rr.Code, rr.Body)
	}
	var mk struct {
		Approved bool `json:"approved"`
	}
	decodeJSON(t, rr, &mk)
	if mk.Approved || status("2026-02-09") != "absent" {
		t.Errorf("sakit by admin: approved %v, status %q — want pending, still absent", mk.Approved, status("2026-02-09"))
	}
	// …while a manager's correction is the approval.
	rr = callWithID(t, ah.MarkAsLeave, mgrCtx, http.MethodPost, recordID("2026-02-10"),
		map[string]any{"leave_type_id": sakitType.String(), "note": "sakit"})
	if rr.Code != http.StatusOK {
		t.Fatalf("alpa → sakit (manager): %d %s", rr.Code, rr.Body)
	}
	decodeJSON(t, rr, &mk)
	if !mk.Approved || status("2026-02-10") != "leave" {
		t.Errorf("sakit by manager: approved %v, status %q — want approved, leave", mk.Approved, status("2026-02-10"))
	}
}
