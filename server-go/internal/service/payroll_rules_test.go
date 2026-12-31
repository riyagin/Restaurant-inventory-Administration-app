package service

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

func TestDailyRateFromBase(t *testing.T) {
	cases := map[int64]int64{2_600_000: 100_000, 3_000_000: 115_385, 0: 0}
	for base, want := range cases {
		if got := DailyRateFromBase(base); got != want {
			t.Errorf("DailyRateFromBase(%d) = %d, want %d", base, got, want)
		}
	}
}

func TestUnusedLeaveDays(t *testing.T) {
	cases := []struct{ quota, leave, alpha, want int }{
		{4, 0, 0, 4}, // no day off taken: 4 days paid out
		{4, 2, 0, 2}, // one weekend day (costs 2)
		{4, 1, 1, 2}, // one weekday leave + one weekday Alpha
		{4, 4, 0, 0},
		{4, 5, 0, 0}, // overdrawn by an HR correction: never negative
	}
	for _, c := range cases {
		if got := UnusedLeaveDays(c.quota, c.leave, c.alpha); got != c.want {
			t.Errorf("UnusedLeaveDays(%d,%d,%d) = %d, want %d", c.quota, c.leave, c.alpha, got, c.want)
		}
	}
}

func TestCalcLineUnusedLeaveInGross(t *testing.T) {
	r := CalcLine(CalcLineInput{BaseSalary: 2_600_000, DailyRate: 100_000, UnusedLeaveAmount: 200_000, KasbonDeduction: 50_000})
	if r.GrossPay != 2_800_000 || r.NetPay != 2_750_000 {
		t.Fatalf("gross/net = %d/%d", r.GrossPay, r.NetPay)
	}
}

func TestApplyOverrides(t *testing.T) {
	calc := LineCuts{Kasbon: 500, UnpaidLeave: 300, HalfDay: 200, AttendanceCut: 100}
	got := ApplyOverrides(calc, map[string]int64{AdjustKasbon: 200, AdjustAttendanceCut: 0})
	want := LineCuts{Kasbon: 200, UnpaidLeave: 300, HalfDay: 200, AttendanceCut: 0}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func ins(id byte, kasbon byte, amount int64) *db.KasbonInstallment {
	return &db.KasbonInstallment{
		ID:       pgtype.UUID{Bytes: [16]byte{id}, Valid: true},
		KasbonID: pgtype.UUID{Bytes: [16]byte{kasbon}, Valid: true},
		Amount:   amount,
	}
}

func TestSettleKasbonPlan(t *testing.T) {
	due := []*db.KasbonInstallment{ins(1, 1, 300), ins(2, 2, 200)}
	future := []*db.KasbonInstallment{ins(3, 1, 300), ins(4, 1, 300)}

	// Cut lower than due: first installment fully, second partly, rest carried.
	p := SettleKasbonPlan(400, due, nil)
	if len(p) != 2 || p[0].Deducted != 300 || p[0].Remaining != 0 || p[1].Deducted != 100 || p[1].Remaining != 100 || !p[1].Due {
		t.Fatalf("partial: %+v", p)
	}
	// Nothing cut: everything carried.
	p = SettleKasbonPlan(0, due, nil)
	if p[0].Deducted != 0 || p[0].Remaining != 300 || p[1].Remaining != 200 {
		t.Fatalf("zero: %+v", p)
	}
	// Cut larger than due: future installments repaid in order.
	p = SettleKasbonPlan(900, due, future)
	if len(p) != 4 || p[2].Deducted != 300 || p[2].Remaining != 0 || p[3].Deducted != 100 || p[3].Remaining != 200 || p[3].Due {
		t.Fatalf("over: %+v", p)
	}
	// Exactly what is due: unchanged behaviour.
	p = SettleKasbonPlan(500, due, future)
	if len(p) != 2 || p[0].Remaining != 0 || p[1].Remaining != 0 {
		t.Fatalf("exact: %+v", p)
	}
}

func TestIsMealAllowanceName(t *testing.T) {
	for name, want := range map[string]bool{"Uang Makan": true, "uang  makan (SIM)": true, "UangMakan": true, "Insentif": false, "Makan Siang": false} {
		if got := IsMealAllowanceName(name); got != want {
			t.Errorf("IsMealAllowanceName(%q) = %v, want %v", name, got, want)
		}
	}
}
