package service

import "testing"

func TestSyncedOvertimeHours(t *testing.T) {
	cases := []struct {
		name                    string
		hours, synced, approved float64
		want                    float64
	}{
		{"request approved after generation", 4, 4, 7, 7},
		{"approved request cancelled", 7, 7, 4, 4},
		{"reviewer +2 kept across a new approval", 6, 4, 7, 9},
		{"reviewer -1 kept across a cancellation", 3, 4, 2, 1},
		{"nothing moved", 5.5, 4, 4, 5.5},
		{"never below zero", 1, 4, 0, 0},
		{"rounded to the column", 1.0 / 3, 0, 0, 0.33},
	}
	for _, c := range cases {
		if got := SyncedOvertimeHours(c.hours, c.synced, c.approved); got != c.want {
			t.Errorf("%s: SyncedOvertimeHours(%v, %v, %v) = %v, want %v", c.name, c.hours, c.synced, c.approved, got, c.want)
		}
	}
}

func TestKeptOvertimeHours(t *testing.T) {
	k := KeptOvertime{Days: 1.5, HoursCorrection: 2}
	if got := k.Hours(5); got != 7 {
		t.Errorf("correction +2 on 5 approved = %v, want 7", got)
	}
	k = KeptOvertime{HoursCorrection: -3}
	if got := k.Hours(2); got != 0 {
		t.Errorf("correction -3 on 2 approved = %v, want 0", got)
	}
}

func TestOvertimeAmountsMatchCalcLine(t *testing.T) {
	in := CalcLineInput{
		BaseSalary: 2_600_000, DailyRate: 100_000,
		OvertimeDays: 1.5, OvertimeHours: 3.25, OvertimeHourlyRate: 12_500,
		OvertimeMultiplier: 2.5,
	}
	day, hour := OvertimeAmounts(in.OvertimeDays, in.OvertimeHours, in.DailyRate, in.OvertimeHourlyRate, in.OvertimeMultiplier)
	got := CalcLine(in)
	if day != got.OvertimeAmount || hour != got.OvertimeHourlyAmount {
		t.Fatalf("OvertimeAmounts = (%d, %d), CalcLine = (%d, %d)", day, hour, got.OvertimeAmount, got.OvertimeHourlyAmount)
	}
	if day != 375_000 || hour != 101_563 {
		t.Errorf("amounts = (%d, %d), want (375000, 101563)", day, hour)
	}
}
