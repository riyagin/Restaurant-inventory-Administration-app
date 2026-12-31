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

// The attendance lists show the people still working: a resigned employee
// drops out after the resign date (earlier days stay), an inactive one with no
// resign date entirely; one employee's own history stays complete.
func TestAttendanceListHidesEmployeesWhoLeft(t *testing.T) {
	pool := testutil.OpenDB(t)
	bg := context.Background()
	userID := createTestUser(t, pool)
	ctx := middleware.ContextWithClaims(bg, testClaims(userID))
	queries := db.New(pool)
	h := handler.NewAttendanceHandler(pool, queries)
	status := handler.NewAttendanceStatusHandler(pool, queries)

	suffix := uuid.NewString()[:8]
	branchID, positionID := uuid.New(), uuid.New()
	active, resigned, inactive := uuid.New(), uuid.New(), uuid.New()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(bg, sql, args...); err != nil {
			t.Fatalf("%s: %v", strings.Fields(sql)[2], err)
		}
	}
	mustExec(`INSERT INTO branches (id, name) VALUES ($1, 'BrLeft-'||$2)`, branchID, suffix)
	mustExec(`INSERT INTO positions (id, name, is_active) VALUES ($1, 'PosLeft-'||$2, true)`, positionID, suffix)
	mustExec(`INSERT INTO employees (id, employee_code, full_name, join_date, position_id, branch_id, status, resign_date) VALUES
		($1, 'LA-'||$4, 'Aktif '||$4, '2026-01-01', $5, $6, 'active', NULL),
		($2, 'LR-'||$4, 'Keluar '||$4, '2026-01-01', $5, $6, 'resigned', '2026-11-03'),
		($3, 'LI-'||$4, 'Nonaktif '||$4, '2026-01-01', $5, $6, 'inactive', NULL)`,
		active, resigned, inactive, suffix, positionID, branchID)
	mustExec(`INSERT INTO attendance_records (employee_id, date, status)
		SELECT e, d::date, 'absent'
		FROM unnest($1::uuid[]) e, generate_series('2026-11-02'::date, '2026-11-05'::date, interval '1 day') d`,
		[]uuid.UUID{active, resigned, inactive})
	t.Cleanup(func() {
		ids := []uuid.UUID{active, resigned, inactive}
		pool.Exec(bg, `DELETE FROM attendance_records WHERE employee_id = ANY($1)`, ids)
		pool.Exec(bg, `DELETE FROM employees WHERE id = ANY($1)`, ids)
		pool.Exec(bg, `DELETE FROM positions WHERE id = $1`, positionID)
		pool.Exec(bg, `DELETE FROM branches WHERE id = $1`, branchID)
	})

	list := func(query string) map[string]int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/?date_from=2026-11-02&date_to=2026-11-05&branch_id="+branchID.String()+query, http.NoBody)
		rr := httptest.NewRecorder()
		h.List(rr, req.WithContext(ctx))
		if rr.Code != http.StatusOK {
			t.Fatalf("list %s: %d %s", query, rr.Code, rr.Body)
		}
		var out struct {
			Data []struct {
				EmployeeID string `json:"employee_id"`
			} `json:"data"`
		}
		decodeJSON(t, rr, &out)
		n := map[string]int{}
		for _, r := range out.Data {
			n[r.EmployeeID]++
		}
		return n
	}

	got := list("")
	if got[active.String()] != 4 || got[resigned.String()] != 2 || got[inactive.String()] != 0 {
		t.Errorf("list: active=%d resigned=%d inactive=%d, want 4 / 2 (up to the resign date) / 0",
			got[active.String()], got[resigned.String()], got[inactive.String()])
	}
	if n := list("&employee_id=" + resigned.String())[resigned.String()]; n != 4 {
		t.Errorf("own history of the resigned employee = %d days, want 4", n)
	}
	if n := list("&include_inactive=true")[inactive.String()]; n != 4 {
		t.Errorf("include_inactive: inactive = %d, want 4", n)
	}

	// A status change after the resign date is refused; on it, allowed.
	for date, want := range map[string]int{"2026-11-04": http.StatusUnprocessableEntity, "2026-11-03": http.StatusCreated} {
		rr := postJSON(t, status.Create, ctx, map[string]any{"employee_id": resigned.String(), "date": date, "kind": "no_punch", "reason": "uji"})
		if rr.Code != want {
			t.Errorf("status change on %s: %d %s, want %d", date, rr.Code, rr.Body, want)
		}
	}
	t.Cleanup(func() {
		pool.Exec(bg, `DELETE FROM activity_log WHERE entity_id IN (SELECT id FROM attendance_status_requests WHERE employee_id = $1)`, resigned)
		pool.Exec(bg, `DELETE FROM attendance_status_requests WHERE employee_id = $1`, resigned)
	})
}
