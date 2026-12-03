package catalog

import (
	"errors"
	"strings"
	"testing"
	"time"

	"inventory-app/server-go/internal/policy"
)

func pd(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func okKasbon() KasbonRequestFacts {
	return KasbonRequestFacts{
		RequestDate:    pd("2026-11-15"),
		Amount:         500_000,
		EmploymentType: "permanent",
		Score:          95,
		Installments: []KasbonInstallment{
			{DueMonth: pd("2026-11-01"), Amount: 250_000},
			{DueMonth: pd("2026-12-01"), Amount: 250_000},
		},
	}
}

func modKasbon(f func(*KasbonRequestFacts)) KasbonRequestFacts {
	in := okKasbon()
	in.Installments = append([]KasbonInstallment(nil), in.Installments...)
	f(&in)
	return in
}

func TestKasbonRequestDefaults(t *testing.T) {
	d := KasbonRequest.Decide(policy.Defaults(), okKasbon())
	if !d.Allowed() || d.Outcome != KasbonTrackPriority {
		t.Fatalf("eligible request: allowed=%v outcome=%q violations=%v", d.Allowed(), d.Outcome, d.Violations)
	}

	refusals := []struct {
		name, rule, want string
		in               KasbonRequestFacts
	}{
		{"contract", "permanent_only", "PKWTT", modKasbon(func(i *KasbonRequestFacts) { i.EmploymentType = "contract" })},
		{"probation", "permanent_only", "PKWTT", modKasbon(func(i *KasbonRequestFacts) { i.EmploymentType = "probation" })},
		{"running kasbon", "no_open_kasbon", "belum lunas", modKasbon(func(i *KasbonRequestFacts) { i.OpenKasbons = 1 })},
		{"over cap", "max_amount", "500.000", modKasbon(func(i *KasbonRequestFacts) { i.Amount = 500_001 })},
		{"three installments", "installments", "maksimal 2", modKasbon(func(i *KasbonRequestFacts) {
			i.Installments = append(i.Installments, KasbonInstallment{DueMonth: pd("2027-01-01"), Amount: 1})
		})},
		{"starts next month", "installments", "bulan pengajuan", modKasbon(func(i *KasbonRequestFacts) {
			i.Installments = []KasbonInstallment{{DueMonth: pd("2026-12-01"), Amount: 500_000}}
		})},
		{"ends too late", "installments", "selesai dalam 2 bulan", modKasbon(func(i *KasbonRequestFacts) {
			i.Installments = []KasbonInstallment{{DueMonth: pd("2026-11-01"), Amount: 1}, {DueMonth: pd("2027-01-01"), Amount: 1}}
		})},
		{"tier C", "min_score", "tidak disetujui", modKasbon(func(i *KasbonRequestFacts) { i.Score = 69 })},
	}
	for _, c := range refusals {
		d := KasbonRequest.Decide(policy.Defaults(), c.in)
		err := d.Err()
		if !errors.Is(err, policy.ErrRefused) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want a refusal containing %q", c.name, err, c.want)
			continue
		}
		if len(d.Violations) != 1 || d.Violations[0].Rule != c.rule {
			t.Errorf("%s: violations = %+v, want exactly rule %q", c.name, d.Violations, c.rule)
		}
		if d.Outcome != "" {
			t.Errorf("%s: outcome %q on a refusal, want none", c.name, d.Outcome)
		}
		if !strings.HasPrefix(err.Error(), "pengajuan kasbon tidak memenuhi kebijakan: ") {
			t.Errorf("%s: message %q lost the prefix the kasbon form strips", c.name, err)
		}
	}

	if d := KasbonRequest.Decide(policy.Defaults(), modKasbon(func(i *KasbonRequestFacts) { i.Score = 70 })); d.Outcome != KasbonTrackEvaluation {
		t.Errorf("score 70: outcome %q, want evaluation", d.Outcome)
	}
	if d := KasbonRequest.Decide(policy.Defaults(), modKasbon(func(i *KasbonRequestFacts) { i.Score = 90 })); d.Outcome != KasbonTrackPriority {
		t.Errorf("score 90: outcome %q, want priority", d.Outcome)
	}
	// The eligibility preview knows no amount or installments yet.
	if d := KasbonRequest.Decide(policy.Defaults(), modKasbon(func(i *KasbonRequestFacts) { i.Amount, i.Installments = 0, nil })); !d.Allowed() {
		t.Errorf("preview: %v", d.Violations)
	}
}

// Every failing rule is reported, not just the first.
func TestKasbonRequestReportsAllViolations(t *testing.T) {
	d := KasbonRequest.Decide(policy.Defaults(), modKasbon(func(i *KasbonRequestFacts) {
		i.EmploymentType, i.OpenKasbons, i.Score = "contract", 1, 10
	}))
	got := []string{}
	for _, v := range d.Violations {
		got = append(got, v.Rule)
	}
	if strings.Join(got, ",") != "permanent_only,no_open_kasbon,min_score" {
		t.Errorf("violations = %v", got)
	}
}

// The request window is guidance (warn) by default: reported, never refused.
func TestKasbonRequestWindowModes(t *testing.T) {
	outside := modKasbon(func(i *KasbonRequestFacts) { i.RequestDate = pd("2026-11-21") })
	for _, day := range []string{"2026-11-01", "2026-11-09", "2026-11-21", "2026-11-30"} {
		d := KasbonRequest.Decide(policy.Defaults(), modKasbon(func(i *KasbonRequestFacts) { i.RequestDate = pd(day) }))
		if !d.Allowed() {
			t.Errorf("request on %s refused: %v", day, d.Violations)
		}
		if len(d.Warnings) != 1 || d.Warnings[0].Rule != "request_window" || !strings.Contains(d.Warnings[0].Message, "tanggal 10–20") {
			t.Errorf("request on %s: warnings = %+v, want the window", day, d.Warnings)
		}
	}
	if d := KasbonRequest.Decide(policy.Defaults(), okKasbon()); len(d.Warnings) != 0 {
		t.Errorf("inside the window: warnings = %+v", d.Warnings)
	}

	enforced := policy.State{Exists: true, Enabled: true, Modes: map[string]policy.Mode{"request_window": policy.ModeEnforce}}
	if d := KasbonRequest.Decide(enforced, outside); d.Allowed() || d.Violations[0].Rule != "request_window" {
		t.Errorf("window enforced: violations = %+v", d.Violations)
	}
	off := policy.State{Exists: true, Enabled: true, Modes: map[string]policy.Mode{"request_window": policy.ModeOff}}
	if d := KasbonRequest.Decide(off, outside); !d.Allowed() || len(d.Warnings) != 0 {
		t.Errorf("window off: %+v", d)
	}
	// A moved window follows the stored parameters.
	moved := policy.State{Exists: true, Enabled: true,
		Params: map[string]int64{"window_start_day": 20, "window_end_day": 25},
		Modes:  map[string]policy.Mode{"request_window": policy.ModeEnforce}}
	if d := KasbonRequest.Decide(moved, outside); !d.Allowed() {
		t.Errorf("window 20–25 on the 21st: %v", d.Violations)
	}
}

func TestKasbonRequestParamsAndSwitches(t *testing.T) {
	// A cap of 0 means no cap.
	noCap := policy.State{Exists: true, Enabled: true, Params: map[string]int64{"max_amount": 0}}
	if d := KasbonRequest.Decide(noCap, modKasbon(func(i *KasbonRequestFacts) { i.Amount = 5_000_000 })); !d.Allowed() {
		t.Errorf("no cap: %v", d.Violations)
	}
	// Contract staff allowed once the rule is off (was kasbon_permanent_only = false).
	anyone := policy.State{Exists: true, Enabled: true, Modes: map[string]policy.Mode{"permanent_only": policy.ModeOff}}
	if d := KasbonRequest.Decide(anyone, modKasbon(func(i *KasbonRequestFacts) { i.EmploymentType = "contract" })); !d.Allowed() {
		t.Errorf("permanent_only off: %v", d.Violations)
	}
	// A disabled policy refuses nothing but still classifies the track.
	disabled := policy.State{Exists: true, Enabled: false}
	d := KasbonRequest.Decide(disabled, modKasbon(func(i *KasbonRequestFacts) { i.EmploymentType, i.Score = "contract", 75 }))
	if !d.Allowed() || d.Outcome != KasbonTrackEvaluation {
		t.Errorf("disabled: allowed=%v outcome=%q", d.Allowed(), d.Outcome)
	}
	// Raised thresholds.
	strict := policy.State{Exists: true, Enabled: true, Params: map[string]int64{"min_score": 80, "priority_score": 95}}
	if d := KasbonRequest.Decide(strict, modKasbon(func(i *KasbonRequestFacts) { i.Score = 79 })); d.Allowed() {
		t.Error("score 79 with min 80 allowed")
	}
	if d := KasbonRequest.Decide(strict, modKasbon(func(i *KasbonRequestFacts) { i.Score = 94 })); d.Outcome != KasbonTrackEvaluation {
		t.Errorf("score 94 with priority 95: outcome %q", d.Outcome)
	}
}

// The approver's split re-check runs the installments rule alone.
func TestKasbonInstallmentsOnly(t *testing.T) {
	facts := KasbonRequestFacts{RequestDate: pd("2026-11-15"), Installments: []KasbonInstallment{
		{DueMonth: pd("2026-11-01"), Amount: 1}, {DueMonth: pd("2026-12-01"), Amount: 1}, {DueMonth: pd("2027-01-01"), Amount: 1},
	}}
	d := KasbonRequest.Decide(policy.Defaults(), facts, policy.Only(KasbonInstallmentsRule))
	if len(d.Violations) != 1 || d.Violations[0].Rule != KasbonInstallmentsRule {
		t.Errorf("violations = %+v, want only installments (score 0 / no employment type must not count)", d.Violations)
	}
	facts.Installments = facts.Installments[:2]
	if d := KasbonRequest.Decide(policy.Defaults(), facts, policy.Only(KasbonInstallmentsRule)); !d.Allowed() {
		t.Errorf("two installments: %v", d.Violations)
	}
}

func TestKasbonRequestValidate(t *testing.T) {
	m := KasbonRequest.Meta()
	bad := []policy.Update{
		{Enabled: true, Params: map[string]int64{"window_start_day": 21, "window_end_day": 20}},
		{Enabled: true, Params: map[string]int64{"min_score": 95, "priority_score": 90}},
		{Enabled: true, Params: map[string]int64{"max_installments": 13}},
		{Enabled: true, Params: map[string]int64{"max_amount": -1}},
	}
	for _, u := range bad {
		if _, err := m.ValidateUpdate(u); err == nil {
			t.Errorf("update %+v accepted", u.Params)
		}
	}
	if _, err := m.ValidateUpdate(policy.Update{Enabled: true, Params: map[string]int64{"window_start_day": 1, "window_end_day": 31}}); err != nil {
		t.Errorf("window 1–31 refused: %v", err)
	}
}
