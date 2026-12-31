package service

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCorrectionLines(t *testing.T) {
	a, b, p := uuid.New(), uuid.New(), uuid.New()
	sum := func(ls []Line) (s int64) {
		for _, l := range ls {
			s += l.Amount
		}
		return
	}
	// Same fund, amount up 200: Cr fund 200, Dr piutang 200.
	ls := CorrectionLines(a, a, p, 1000, 1200)
	if len(ls) != 2 || ls[0].AccountID != a || ls[0].Amount != -200 || ls[1].Amount != 200 || sum(ls) != 0 {
		t.Fatalf("up: %+v", ls)
	}
	// Nothing changed: no entry.
	if ls := CorrectionLines(a, a, p, 1000, 1000); len(ls) != 0 {
		t.Fatalf("same: %+v", ls)
	}
	// Fund moved, amount same: Dr old, Cr new, piutang untouched.
	ls = CorrectionLines(a, b, p, 1000, 1000)
	if len(ls) != 2 || ls[0].Amount != 1000 || ls[1].AccountID != b || ls[1].Amount != -1000 {
		t.Fatalf("move: %+v", ls)
	}
	// Fund moved and amount down: balanced.
	if ls := CorrectionLines(a, b, p, 1000, 700); len(ls) != 3 || sum(ls) != 0 {
		t.Fatalf("move+down: %+v", ls)
	}
}

func TestValidateRescheduledInstallments(t *testing.T) {
	today := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	m := func(y int, mo time.Month) time.Time { return time.Date(y, mo, 1, 0, 0, 0, 0, time.UTC) }
	deducted := []time.Time{m(2026, 12)}
	ok := []InstallmentInput{{m(2027, 1), 300}, {m(2027, 2), 200}}
	if err := ValidateRescheduledInstallments(500, today, deducted, ok); err != nil {
		t.Fatalf("valid: %v", err)
	}
	bad := map[string][]InstallmentInput{
		"sum":      {{m(2027, 1), 300}},
		"deducted": {{m(2026, 12), 500}},
		"past":     {{m(2026, 11), 500}},
		"dup":      {{m(2027, 1), 250}, {m(2027, 1), 250}},
		"zero":     {{m(2027, 1), 500}, {m(2027, 2), 0}},
		"too far":  {{m(2028, 6), 500}},
	}
	for name, ins := range bad {
		if err := ValidateRescheduledInstallments(500, today, deducted, ins); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if err := ValidateRescheduledInstallments(0, today, deducted, nil); err != nil {
		t.Errorf("fully repaid: %v", err)
	}
}
