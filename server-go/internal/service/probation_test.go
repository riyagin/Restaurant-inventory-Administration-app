package service

import (
	"testing"
	"time"
)

func probDate(s string) time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return t
}

func TestComputeProbationWindow(t *testing.T) {
	start, end := probDate("2026-11-26"), probDate("2026-12-25") // 30 days
	cases := []struct {
		name          string
		join, probEnd string
		wantDays      int
		wantFrom      string
	}{
		{"never on probation", "2025-01-01", "", 0, "2026-11-26"},
		{"ended before period", "2026-10-01", "2026-11-01", 0, "2026-11-26"},
		{"ends inside period", "2026-11-10", "2026-12-10", 15, "2026-12-11"},
		{"starts inside, runs past end", "2026-12-20", "2027-01-20", 6, "2027-01-21"},
		{"covers the whole period", "2026-11-20", "2026-12-31", 30, "2027-01-01"},
		{"ends on period start", "2026-10-26", "2026-11-26", 1, "2026-11-27"},
		{"ends day before period", "2026-10-25", "2026-11-25", 0, "2026-11-26"},
	}
	for _, c := range cases {
		var pe time.Time
		if c.probEnd != "" {
			pe = probDate(c.probEnd)
		}
		w := ComputeProbationWindow(probDate(c.join), pe, start, end)
		if w.PeriodDays != 30 || w.ProbationDays != c.wantDays || w.PaidFrom.Format("2006-01-02") != c.wantFrom {
			t.Errorf("%s: got period=%d probation=%d from=%s, want 30/%d/%s",
				c.name, w.PeriodDays, w.ProbationDays, w.PaidFrom.Format("2006-01-02"), c.wantDays, c.wantFrom)
		}
	}
}

func TestProratedBaseSalary(t *testing.T) {
	if got := ProratedBaseSalary(3_000_000, ProbationWindow{PeriodDays: 30}); got != 3_000_000 {
		t.Errorf("no probation: got %d", got)
	}
	if got := ProratedBaseSalary(3_000_000, ProbationWindow{PeriodDays: 30, ProbationDays: 15}); got != 1_500_000 {
		t.Errorf("half: got %d", got)
	}
	if got := ProratedBaseSalary(3_000_000, ProbationWindow{PeriodDays: 30, ProbationDays: 30}); got != 0 {
		t.Errorf("full: got %d", got)
	}
	// 3.100.000 × 21/31 = 2.100.000
	if got := ProratedBaseSalary(3_100_000, ProbationWindow{PeriodDays: 31, ProbationDays: 10}); got != 2_100_000 {
		t.Errorf("31-day: got %d", got)
	}
}
