package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/handler"
	"inventory-app/server-go/internal/service"
	"inventory-app/server-go/internal/testutil"
)

// A rostered employee with no punch reads "belum datang" on both the kiosk and
// the web roster, carrying the shift and division; after checking in, "arrived".
func TestRosterArrivalOnKioskAndWeb(t *testing.T) {
	pool := testutil.OpenDB(t)
	f := newDeviceFixture(t, pool)
	ctx := context.Background()
	today := service.TodayWIB()
	if service.InWIB(time.Now()).Hour() == 0 && service.InWIB(time.Now()).Minute() < 2 {
		t.Skip("too close to midnight WIB for a 00:01 shift to have started")
	}

	var branchID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT branch_id FROM employees WHERE id = $1`, f.empID).Scan(&branchID); err != nil {
		t.Fatal(err)
	}
	suffix := uuid.NewString()[:8]
	var shiftID, divisionID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO shift_definitions (branch_id, code, name, start1, end1)
		VALUES ($1, $2, $3, '00:01', '23:59') RETURNING id`,
		branchID, "T"+suffix[:4], "Shift Uji "+suffix).Scan(&shiftID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM divisions WHERE branch_id = $1 LIMIT 1`, branchID).Scan(&divisionID); err != nil {
		t.Skipf("branch has no division: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO shift_assignments (employee_id, date, shift_id, division_id) VALUES ($1, $2, $3, $4)`,
		f.empID, today, shiftID, divisionID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM shift_assignments WHERE employee_id = $1`, f.empID)
		pool.Exec(context.Background(), `DELETE FROM shift_definitions WHERE id = $1`, shiftID)
	})

	type entry struct {
		EmployeeCode string                  `json:"employee_code"`
		Arrival      string                  `json:"arrival"`
		Overdue      int                     `json:"minutes_overdue"`
		Shift        *service.RosterShift    `json:"shift"`
		Division     *service.RosterDivision `json:"division"`
	}
	kiosk := func() entry {
		req := httptest.NewRequest(http.MethodGet, "/today", nil)
		req.Header.Set("X-Device-Key", f.key)
		rr := httptest.NewRecorder()
		f.router.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("today: %d %s", rr.Code, rr.Body.String())
		}
		var out struct{ Employees []entry }
		json.Unmarshal(rr.Body.Bytes(), &out)
		for _, e := range out.Employees {
			if e.EmployeeCode == f.empCode {
				return e
			}
		}
		t.Fatalf("fixture employee missing from kiosk list")
		return entry{}
	}
	web := func() entry {
		h := handler.NewAttendanceHandler(pool, db.New(pool))
		rr := httptest.NewRecorder()
		h.Roster(rr, httptest.NewRequest(http.MethodGet, "/api/hr/attendance/roster?branch_id="+branchID.String(), nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("roster: %d %s", rr.Code, rr.Body.String())
		}
		var out struct{ Employees []entry }
		json.Unmarshal(rr.Body.Bytes(), &out)
		for _, e := range out.Employees {
			if e.EmployeeCode == f.empCode {
				return e
			}
		}
		t.Fatalf("fixture employee missing from web roster")
		return entry{}
	}

	for name, e := range map[string]entry{"kiosk": kiosk(), "web": web()} {
		if e.Arrival != service.ArrivalNotArrived || e.Overdue <= 0 {
			t.Errorf("%s before punch: arrival %s overdue %d, want not_arrived", name, e.Arrival, e.Overdue)
		}
		if e.Shift == nil || e.Shift.ID != shiftID.String() || e.Shift.Start != "00:01" {
			t.Errorf("%s shift: %+v", name, e.Shift)
		}
		if e.Division == nil || e.Division.ID != divisionID.String() {
			t.Errorf("%s division: %+v", name, e.Division)
		}
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO attendance_records (employee_id, date, status, check_in, check_in_source)
		VALUES ($1, $2, 'present', now(), 'manual')`, f.empID, today); err != nil {
		t.Fatal(err)
	}
	for name, e := range map[string]entry{"kiosk": kiosk(), "web": web()} {
		if e.Arrival != service.ArrivalArrived {
			t.Errorf("%s after punch: arrival %s, want arrived", name, e.Arrival)
		}
	}
}
