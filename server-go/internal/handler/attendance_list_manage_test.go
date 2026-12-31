package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/handler"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/testutil"
)

// Manajemen Absensi's filters on GET /api/hr/attendance: division, position,
// no punch, status group, the per-group counts (which ignore the group filter)
// and the columns the page reads (position, division, rostered shift, pending).
func TestAttendanceListManageFilters(t *testing.T) {
	pool := testutil.OpenDB(t)
	bg := context.Background()
	userID := createTestUser(t, pool)
	ctx := middleware.ContextWithClaims(bg, testClaims(userID))
	h := handler.NewAttendanceHandler(pool, db.New(pool))

	suffix := uuid.NewString()[:8]
	branchID, divID, posA, posB, shiftID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	present, late, absent, leave := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(bg, sql, args...); err != nil {
			t.Fatalf("%s: %v", strings.Fields(sql)[2], err)
		}
	}
	mustExec(`INSERT INTO branches (id, name) VALUES ($1, 'BrMg-'||$2)`, branchID, suffix)
	mustExec(`INSERT INTO divisions (id, branch_id, name) VALUES ($1, $2, 'DivMg-'||$3)`, divID, branchID, suffix)
	mustExec(`INSERT INTO positions (id, name, is_active) VALUES ($1, 'PosMgA-'||$3, true), ($2, 'PosMgB-'||$3, true)`, posA, posB, suffix)
	mustExec(`INSERT INTO employees (id, employee_code, full_name, join_date, position_id, branch_id, division_id, status) VALUES
		($1, 'MP-'||$5, 'Hadir '||$5, '2026-01-01', $6, $8, $9, 'active'),
		($2, 'ML-'||$5, 'Telat '||$5, '2026-01-01', $6, $8, $9, 'active'),
		($3, 'MA-'||$5, 'Alpa '||$5, '2026-01-01', $7, $8, NULL, 'active'),
		($4, 'MV-'||$5, 'Libur '||$5, '2026-01-01', $7, $8, NULL, 'active')`,
		present, late, absent, leave, suffix, posA, posB, branchID, divID)
	mustExec(`INSERT INTO shift_definitions (id, branch_id, code, name, start1, end1, is_active)
		VALUES ($1, $2, 'M'||left($3, 3), 'ShMg-'||$3, '07:00', '15:00', true)`, shiftID, branchID, suffix)
	mustExec(`INSERT INTO shift_assignments (employee_id, date, shift_id) VALUES ($1, '2026-11-02', $2)`, present, shiftID)
	mustExec(`INSERT INTO attendance_records (employee_id, date, status, check_in, check_in_source, is_late, late_minutes) VALUES
		($1, '2026-11-02', 'present', '2026-11-02T07:00:00+07:00', 'face', false, 0),
		($2, '2026-11-02', 'present', '2026-11-02T07:40:00+07:00', 'face', true, 40),
		($3, '2026-11-02', 'absent', NULL, NULL, false, 0),
		($4, '2026-11-02', 'leave', NULL, NULL, false, 0)`, present, late, absent, leave)
	mustExec(`INSERT INTO attendance_status_requests (employee_id, date, kind, prev_status, reason, status, created_by)
		VALUES ($1, '2026-11-02', 'no_punch', 'absent', 'uji', 'pending', $2)`, absent, userID)
	t.Cleanup(func() {
		ids := []uuid.UUID{present, late, absent, leave}
		pool.Exec(bg, `DELETE FROM attendance_status_requests WHERE employee_id = ANY($1)`, ids)
		pool.Exec(bg, `DELETE FROM attendance_records WHERE employee_id = ANY($1)`, ids)
		pool.Exec(bg, `DELETE FROM shift_assignments WHERE employee_id = ANY($1)`, ids)
		pool.Exec(bg, `DELETE FROM shift_definitions WHERE id = $1`, shiftID)
		pool.Exec(bg, `DELETE FROM employees WHERE id = ANY($1)`, ids)
		pool.Exec(bg, `DELETE FROM positions WHERE id = ANY($1)`, []uuid.UUID{posA, posB})
		pool.Exec(bg, `DELETE FROM divisions WHERE id = $1`, divID)
		pool.Exec(bg, `DELETE FROM branches WHERE id = $1`, branchID)
	})

	type row struct {
		EmployeeID   string  `json:"employee_id"`
		PositionName string  `json:"position_name"`
		DivisionName *string `json:"division_name"`
		ShiftStart   string  `json:"shift_start"`
		ShiftEnd     string  `json:"shift_end"`
		PendingKind  string  `json:"pending_kind"`
	}
	type result struct {
		Data   []row            `json:"data"`
		Counts map[string]int64 `json:"counts"`
	}
	list := func(query string) result {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/?date_from=2026-11-02&date_to=2026-11-02&branch_id="+branchID.String()+query, http.NoBody)
		rr := httptest.NewRecorder()
		h.List(rr, req.WithContext(ctx))
		if rr.Code != http.StatusOK {
			t.Fatalf("list %s: %d %s", query, rr.Code, rr.Body)
		}
		var out result
		decodeJSON(t, rr, &out)
		return out
	}
	ids := func(r result) map[string]bool {
		m := map[string]bool{}
		for _, x := range r.Data {
			m[x.EmployeeID] = true
		}
		return m
	}

	if got := ids(list("&division_id=" + divID.String())); len(got) != 2 || !got[present.String()] || !got[late.String()] {
		t.Errorf("division filter = %v, want the two in the division", got)
	}
	if got := ids(list("&division_id=none")); len(got) != 2 || !got[absent.String()] || !got[leave.String()] {
		t.Errorf("division=none = %v, want the two without one", got)
	}
	if got := ids(list("&position_id=" + posA.String())); len(got) != 2 || !got[present.String()] {
		t.Errorf("position filter = %v", got)
	}
	if got := ids(list("&no_punch=true")); len(got) != 2 || !got[absent.String()] || !got[leave.String()] {
		t.Errorf("no_punch = %v, want Alpa + Libur", got)
	}
	if got := ids(list("&shift=ShMg-" + suffix)); len(got) != 1 || !got[present.String()] {
		t.Errorf("shift filter = %v, want the rostered one", got)
	}
	if got := ids(list("&shift=none")); len(got) != 3 || got[present.String()] {
		t.Errorf("shift=none = %v, want the three without a shift", got)
	}
	if got := ids(list("&group=late")); len(got) != 1 || !got[late.String()] {
		t.Errorf("group=late = %v", got)
	}
	// review: the late one and the Alpa one; the present one has a shift.
	if got := ids(list("&group=review")); len(got) != 2 || !got[late.String()] || !got[absent.String()] {
		t.Errorf("group=review = %v, want late + absent", got)
	}

	out := list("&group=late&with_counts=true")
	if len(out.Data) != 1 {
		t.Fatalf("with group=late got %d rows", len(out.Data))
	}
	want := map[string]int64{"all": 4, "present": 1, "late": 1, "absent": 1, "leave": 1, "holiday": 0, "review": 2, "corrected": 0}
	for k, v := range want {
		if out.Counts[k] != v {
			t.Errorf("counts[%s] = %d, want %d (counts ignore the group)", k, out.Counts[k], v)
		}
	}

	for _, r := range list("").Data {
		switch r.EmployeeID {
		case present.String():
			if r.ShiftStart != "07:00" || r.ShiftEnd != "15:00" || r.DivisionName == nil || !strings.HasPrefix(*r.DivisionName, "DivMg-") || !strings.HasPrefix(r.PositionName, "PosMgA-") {
				t.Errorf("present row columns = %+v", r)
			}
		case absent.String():
			if r.PendingKind != "no_punch" || r.ShiftStart != "" || r.DivisionName != nil {
				t.Errorf("absent row columns = %+v", r)
			}
		}
	}
}
