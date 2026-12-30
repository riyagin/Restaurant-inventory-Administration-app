package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/service"
	"inventory-app/server-go/internal/testutil"
)

// Data Historis fine control: a superuser sets a past day's check-in/out by
// hand. The machine said 09:30 for an 08:00 shift (late); set to 08:00 the day
// is on time, a later rebuild from the punch log keeps it, and "back to the
// machine" restores the late arrival. An empty day gets both times and becomes
// present; a night shift's check-out wraps to the next day; a cleared slot
// stays empty; a leave day is skipped. Everything is rolled back.
func TestBackfillTimes(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)

	var branchID, positionID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM branches LIMIT 1`).Scan(&branchID); err != nil {
		t.Skipf("no branch: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM positions LIMIT 1`).Scan(&positionID); err != nil {
		t.Skipf("no position: %v", err)
	}
	month := service.MonthStart(service.TodayWIB()).AddDate(0, -2, 0)
	var empID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'Uji Jam Historis', $2, $3, $4) RETURNING id`,
		"TST-BFT-"+uuid.NewString()[:8], month, positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	emp := pgtype.UUID{Bytes: empID, Valid: true}
	var shiftID uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO shift_definitions (branch_id, code, name, start1, end1)
		VALUES ($1, $2, 'Uji Pagi', '08:00', '16:00') RETURNING id`, branchID, "BT"+uuid.NewString()[:4]).Scan(&shiftID); err != nil {
		t.Fatal(err)
	}
	d1 := month.AddDate(0, 0, 9)  // machine punches, late
	d2 := month.AddDate(0, 0, 10) // nothing recorded
	d3 := month.AddDate(0, 0, 11) // night shift
	d4 := month.AddDate(0, 0, 12) // leave
	for _, d := range []time.Time{d1, d2} {
		if _, err := tx.Exec(ctx, `INSERT INTO shift_assignments (employee_id, date, shift_id) VALUES ($1, $2, $3)`, empID, d, shiftID); err != nil {
			t.Fatal(err)
		}
	}
	wib := func(d time.Time, h, m int) time.Time { return service.WIBWallClock(d, h*60+m) }
	for _, p := range []struct {
		at   time.Time
		hint string
	}{{wib(d1, 9, 30), "check_in"}, {wib(d1, 16, 0), "check_out"}} {
		if _, err := tx.Exec(ctx, `INSERT INTO attendance_punches (employee_id, punched_at, work_date, source, direction_hint)
			VALUES ($1, $2, $3, 'fingerprint', $4)`, empID, p.at, d1, p.hint); err != nil {
			t.Fatal(err)
		}
	}
	if err := service.RecomputeDay(ctx, q, emp, d1); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO attendance_records (employee_id, date, status) VALUES ($1, $2, 'leave')`, empID, d4); err != nil {
		t.Fatal(err)
	}

	rec := func(d time.Time) *db.AttendanceRecord {
		t.Helper()
		r, err := q.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{EmployeeID: emp, Date: pgtype.Date{Time: d, Valid: true}})
		if err != nil {
			t.Fatalf("record %s: %v", d.Format("2006-01-02"), err)
		}
		return r
	}
	clock := func(ts pgtype.Timestamptz) string {
		if !ts.Valid {
			return "—"
		}
		return ts.Time.In(service.WIB).Format("01-02 15:04")
	}
	if r := rec(d1); !r.IsLate {
		t.Fatalf("setup: machine 09:30 should be late, got late=%v in=%s", r.IsLate, clock(r.CheckIn))
	}

	run := func(changes ...service.BackfillTimeChange) *service.BackfillResult {
		t.Helper()
		res, err := service.RunBackfillTx(ctx, tx, q, service.BackfillInput{Month: month.Format("2006-01"), Times: changes}, pgtype.UUID{})
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		return res
	}
	ch := func(d time.Time, inMode, in, outMode, out string) service.BackfillTimeChange {
		return service.BackfillTimeChange{EmployeeID: empID.String(), Date: d.Format("2006-01-02"),
			CheckInMode: inMode, CheckIn: in, CheckOutMode: outMode, CheckOut: out, Note: "rekap manual"}
	}

	// Validation: a note is required, and a day cannot be painted and timed at once.
	bad := ch(d1, "set", "08:00", "keep", "")
	bad.Note = ""
	if _, err := service.RunBackfillTx(ctx, tx, q, service.BackfillInput{Month: month.Format("2006-01"), Times: []service.BackfillTimeChange{bad}}, pgtype.UUID{}); !errors.Is(err, service.ErrInvalidBackfill) {
		t.Errorf("missing note: err = %v, want ErrInvalidBackfill", err)
	}
	if _, err := service.RunBackfillTx(ctx, tx, q, service.BackfillInput{Month: month.Format("2006-01"),
		Days:  []service.BackfillDayChange{{EmployeeID: empID.String(), Date: d2.Format("2006-01-02"), Set: service.BackfillSetPresent}},
		Times: []service.BackfillTimeChange{ch(d2, "set", "08:00", "keep", "")}}, pgtype.UUID{}); !errors.Is(err, service.ErrInvalidBackfill) {
		t.Errorf("painted + timed: err = %v, want ErrInvalidBackfill", err)
	}

	// The machine's 09:30 corrected to 08:00: on time, check-out untouched.
	res := run(ch(d1, "set", "08:00", "keep", ""), ch(d2, "set", "08:05", "set", "16:00"),
		ch(d3, "set", "20:00", "set", "02:00"), ch(d4, "set", "08:00", "keep", ""))
	if res.Times != 3 || len(res.Skipped) != 1 {
		t.Errorf("times = %d, skipped = %+v — want 3 written, the leave day skipped", res.Times, res.Skipped)
	}
	r := rec(d1)
	if clock(r.CheckIn)[6:] != "08:00" || r.CheckInSource.String != "manual" || r.IsLate {
		t.Errorf("d1 after set: in %s (%s) late %v — want 08:00 manual, on time", clock(r.CheckIn), r.CheckInSource.String, r.IsLate)
	}
	if clock(r.CheckOut)[6:] != "16:00" || r.CheckOutSource.String != "fingerprint" {
		t.Errorf("d1 check-out changed: %s (%s)", clock(r.CheckOut), r.CheckOutSource.String)
	}
	// A rebuild from the punch log keeps the hand-set time.
	if err := service.RecomputeDay(ctx, q, emp, d1); err != nil {
		t.Fatal(err)
	}
	if r := rec(d1); clock(r.CheckIn)[6:] != "08:00" || r.IsLate {
		t.Errorf("rebuild replaced the manual check-in: %s late %v", clock(r.CheckIn), r.IsLate)
	}
	// An empty day with both times is present and on time (08:05 is within grace or not, but never absent).
	if r := rec(d2); r.Status != "present" || clock(r.CheckIn)[6:] != "08:05" || clock(r.CheckOut)[6:] != "16:00" {
		t.Errorf("d2: status %s in %s out %s", r.Status, clock(r.CheckIn), clock(r.CheckOut))
	}
	// Night shift: 02:00 is the morning after.
	if r := rec(d3); !r.CheckOut.Valid || !r.CheckOut.Time.After(r.CheckIn.Time) ||
		r.CheckOut.Time.In(service.WIB).Day() != d3.AddDate(0, 0, 1).Day() {
		t.Errorf("d3 night shift: in %s out %s — want the check-out on the next day", clock(r.CheckIn), clock(r.CheckOut))
	}
	if r := rec(d4); r.Status != "leave" || r.CheckIn.Valid {
		t.Errorf("leave day was changed: status %s in %s", r.Status, clock(r.CheckIn))
	}

	// Clearing the check-out keeps it empty through a rebuild; back to the
	// machine restores 09:30 and the lateness.
	run(ch(d1, "device", "", "clear", ""))
	if err := service.RecomputeDay(ctx, q, emp, d1); err != nil {
		t.Fatal(err)
	}
	r = rec(d1)
	if clock(r.CheckIn)[6:] != "09:30" || r.CheckInSource.String != "fingerprint" || !r.IsLate {
		t.Errorf("d1 back to machine: in %s (%s) late %v — want 09:30 fingerprint, late", clock(r.CheckIn), r.CheckInSource.String, r.IsLate)
	}
	if r.CheckOut.Valid || r.CheckOutSource.String != "manual" {
		t.Errorf("d1 cleared check-out came back: %s (%s)", clock(r.CheckOut), r.CheckOutSource.String)
	}

	// The editor's view of the day.
	day, err := service.LoadBackfillDay(ctx, tx, q, emp, d1)
	if err != nil {
		t.Fatal(err)
	}
	if !day.Editable || len(day.Punches) != 2 || day.ShiftStart != "08:00" {
		t.Errorf("day detail: editable %v punches %d shift %q", day.Editable, len(day.Punches), day.ShiftStart)
	}
	if day, _ := service.LoadBackfillDay(ctx, tx, q, emp, d4); day == nil || day.Editable {
		t.Errorf("leave day should not be editable: %+v", day)
	}
}
