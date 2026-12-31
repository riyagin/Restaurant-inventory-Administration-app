package service

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestArrivalState(t *testing.T) {
	day := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	start := ShiftStartOn(day, pgtype.Time{Microseconds: int64(8 * time.Hour / time.Microsecond), Valid: true})
	if got := start.In(WIB).Format("2006-01-02 15:04"); got != "2026-11-26 08:00" {
		t.Fatalf("shift start = %s, want 2026-11-26 08:00 WIB", got)
	}
	before := start.Add(-time.Minute)
	after := start.Add(time.Minute)

	cases := []struct {
		name      string
		checkedIn bool
		status    string
		onLeave   bool
		closed    bool
		start     *time.Time
		now       time.Time
		want      string
	}{
		{"checked in beats everything", true, "leave", true, true, start, after, ArrivalArrived},
		{"approved leave", false, "", true, false, start, after, ArrivalLeave},
		{"leave record", false, "leave", false, false, start, after, ArrivalLeave},
		{"branch closed", false, "", false, true, start, after, ArrivalClosed},
		{"closed record", false, "closed", false, false, start, after, ArrivalClosed},
		{"not rostered", false, "", false, false, nil, after, ArrivalNoShift},
		{"shift not started", false, "", false, false, start, before, ArrivalUpcoming},
		{"shift started, no punch", false, "", false, false, start, after, ArrivalNotArrived},
		{"marked absent", false, "absent", false, false, start, after, ArrivalNotArrived},
	}
	for _, c := range cases {
		if got := ArrivalState(c.checkedIn, c.status, c.onLeave, c.closed, c.start, c.now); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	if FormatClock(pgtype.Time{Microseconds: int64((21*time.Hour + 30*time.Minute) / time.Microsecond), Valid: true}) != "21:30" {
		t.Error("FormatClock 21:30")
	}
}
