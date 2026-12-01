package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/handler"
	"inventory-app/server-go/internal/service"
	"inventory-app/server-go/internal/testutil"
)

// Rostered on the morning shift, the employee worked the afternoon one by
// agreement. Marked "ganti shift", the day is judged against the afternoon shift
// and carries no penalty; cancelling it brings the roster's verdict back.
func TestServedShiftCorrection(t *testing.T) {
	pool := testutil.OpenDB(t)
	f := newDeviceFixture(t, pool)
	ctx := context.Background()
	q := db.New(pool)
	day := service.TodayWIB().AddDate(0, 0, -1)

	var branchID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT branch_id FROM employees WHERE id = $1`, f.empID).Scan(&branchID); err != nil {
		t.Fatal(err)
	}
	suffix := uuid.NewString()[:4]
	newShift := func(code, start, end string) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `
			INSERT INTO shift_definitions (branch_id, code, name, start1, end1)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`,
			branchID, code+suffix, "Uji "+code+suffix, start, end).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	morning := newShift("P", "08:00", "16:00")
	afternoon := newShift("S", "14:00", "22:00")
	if _, err := pool.Exec(ctx, `INSERT INTO shift_assignments (employee_id, date, shift_id) VALUES ($1, $2, $3)`,
		f.empID, day, morning); err != nil {
		t.Fatal(err)
	}
	in := wibAt(day, 14, 0)
	out := wibAt(day, 22, 0)
	var recID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO attendance_records (employee_id, date, status, check_in, check_in_source, check_out, check_out_source, is_late, late_minutes)
		VALUES ($1, $2, 'present', $3, 'manual', $4, 'manual', true, 360) RETURNING id`,
		f.empID, day, in, out).Scan(&recID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		pool.Exec(c, `DELETE FROM performance_violations WHERE employee_id = $1`, f.empID)
		pool.Exec(c, `DELETE FROM attendance_records WHERE employee_id = $1`, f.empID)
		pool.Exec(c, `DELETE FROM shift_assignments WHERE employee_id = $1`, f.empID)
		pool.Exec(c, `DELETE FROM shift_definitions WHERE id IN ($1, $2)`, morning, afternoon)
	})

	h := handler.NewAttendanceHandler(pool, q)
	r := chi.NewRouter()
	r.Post("/att/{id}/served-shift", h.SetServedShift)
	r.Delete("/att/{id}/served-shift", h.ClearServedShift)
	call := func(method, body string) int {
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, httptest.NewRequest(method, "/att/"+recID.String()+"/served-shift", strings.NewReader(body)))
		if rr.Code != http.StatusOK {
			t.Logf("%s: %d %s", method, rr.Code, rr.Body.String())
		}
		return rr.Code
	}
	record := func() *db.AttendanceRecord {
		rec, err := q.GetAttendanceRecordByID(ctx, pgtype.UUID{Bytes: recID, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}

	if code := call(http.MethodPost, `{"shift_id":"`+morning.String()+`","note":"x"}`); code != http.StatusBadRequest {
		t.Errorf("rostered shift as served: %d, want 400", code)
	}
	if code := call(http.MethodPost, `{"shift_id":"`+afternoon.String()+`","note":""}`); code != http.StatusBadRequest {
		t.Errorf("missing note: %d, want 400", code)
	}
	if code := call(http.MethodPost, `{"shift_id":"`+afternoon.String()+`","note":"tukar shift, sudah lapor"}`); code != http.StatusOK {
		t.Fatalf("set served shift: %d", code)
	}
	rec := record()
	if !rec.ServedShiftID.Valid || rec.ServedShiftID.Bytes != afternoon {
		t.Errorf("served_shift_id = %v, want afternoon", rec.ServedShiftID)
	}
	if rec.Status != "present" || rec.IsLate || rec.IsEarlyLeave || rec.IsMissingCheckout {
		t.Errorf("served day not clean: status %s late %v early %v", rec.Status, rec.IsLate, rec.IsEarlyLeave)
	}
	if s := service.ScheduleForEmployee(ctx, q, rec.EmployeeID, day); s.WorkStartMinutes != 14*60 || s.NoShift {
		t.Errorf("schedule start = %d (noShift %v), want the served 14:00", s.WorkStartMinutes, s.NoShift)
	}
	var violations int
	pool.QueryRow(ctx, `SELECT count(*) FROM performance_violations WHERE attendance_record_id = $1`, recID).Scan(&violations)
	if violations != 0 {
		t.Errorf("served day has %d violations, want 0", violations)
	}

	if code := call(http.MethodDelete, ``); code != http.StatusOK {
		t.Fatalf("clear served shift: %d", code)
	}
	rec = record()
	if rec.ServedShiftID.Valid || !rec.IsLate {
		t.Errorf("after cancel: served %v late %v, want roster verdict (late)", rec.ServedShiftID.Valid, rec.IsLate)
	}
}

func wibAt(day time.Time, h, m int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, service.WIB)
}
