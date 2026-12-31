package service

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestBatchDayPending(t *testing.T) {
	d := func(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }
	through := d("2026-12-25")
	cases := []struct {
		through *time.Time
		day     string
		want    bool
	}{
		{nil, "2026-11-26", true}, // no import yet: nothing is judged
		{&through, "2026-12-24", false},
		{&through, "2026-12-25", false},
		{&through, "2026-12-26", true},
	}
	for _, c := range cases {
		if got := BatchDayPending(c.through, d(c.day)); got != c.want {
			t.Errorf("BatchDayPending(%v, %s) = %v, want %v", c.through, c.day, got, c.want)
		}
	}

	live := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	batch := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	b := BatchAttendance{through: map[[16]byte]*time.Time{batch.Bytes: &through}}
	if b.Pending(live, d("2026-12-30")) {
		t.Error("a live-branch employee is never pending")
	}
	if !b.Pending(batch, d("2026-12-30")) || b.Pending(batch, d("2026-12-20")) {
		t.Error("batch employee: pending only after data-through")
	}
	if (BatchAttendance{}).Pending(batch, d("2026-12-30")) {
		t.Error("zero value must not mark anything pending")
	}
}
