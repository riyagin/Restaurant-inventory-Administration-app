package policy

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/testutil"
)

type sampleFacts struct {
	N    int64
	Kind string
}

// sample is registered once for the whole package test binary.
var sample = Register(Def[sampleFacts]{
	Code: "test.sample", Category: "test", Name: "Contoh", Version: 1,
	RefusalMessage: "contoh ditolak",
	Params: []ParamDef{
		{Key: "max_n", Label: "N maksimal", Kind: KindNumber, Default: 10, Min: 0, Max: 100},
		{Key: "min_n", Label: "N minimal", Kind: KindNumber, Default: 1, Min: 0, Max: 100},
	},
	Validate: func(p Params) string {
		if p.Int("min_n") > p.Int("max_n") {
			return "minimal > maksimal"
		}
		return ""
	},
	Rules: []Rule[sampleFacts]{
		{Code: "upper", Name: "Batas atas", DefaultMode: ModeEnforce, Check: func(f sampleFacts, p Params) string {
			if f.N > p.Int("max_n") {
				return "terlalu besar"
			}
			return ""
		}},
		{Code: "lower", Name: "Batas bawah", DefaultMode: ModeWarn, Check: func(f sampleFacts, p Params) string {
			if f.N < p.Int("min_n") {
				return "terlalu kecil"
			}
			return ""
		}},
		{Code: "kind", Name: "Jenis", DefaultMode: ModeOff, Check: func(f sampleFacts, _ Params) string {
			if f.Kind != "a" {
				return "jenis bukan a"
			}
			return ""
		}},
	},
	Outcome: func(f sampleFacts, _ Params) string {
		if f.N > 5 {
			return "big"
		}
		return "small"
	},
})

func TestRegisterRejectsBadDefinitions(t *testing.T) {
	ok := func(f sampleFacts, _ Params) string { return "" }
	rule := Rule[sampleFacts]{Code: "r", Name: "R", DefaultMode: ModeEnforce, Check: ok}
	base := func() Def[sampleFacts] {
		return Def[sampleFacts]{Code: "test.bad", Category: "test", Name: "x", Version: 1, RefusalMessage: "x", Rules: []Rule[sampleFacts]{rule}}
	}
	cases := map[string]func(*Def[sampleFacts]){
		"bad code":       func(d *Def[sampleFacts]) { d.Code = "NoDot" },
		"no rules":       func(d *Def[sampleFacts]) { d.Rules = nil },
		"version 0":      func(d *Def[sampleFacts]) { d.Version = 0 },
		"no refusal msg": func(d *Def[sampleFacts]) { d.RefusalMessage = "" },
		"dup rule":       func(d *Def[sampleFacts]) { d.Rules = append(d.Rules, rule) },
		"bad mode":       func(d *Def[sampleFacts]) { d.Rules[0].DefaultMode = "strict" },
		"nil check":      func(d *Def[sampleFacts]) { d.Rules[0].Check = nil },
		"default > max": func(d *Def[sampleFacts]) {
			d.Params = []ParamDef{{Key: "p", Label: "P", Kind: KindNumber, Default: 5, Max: 4}}
		},
		"bad kind":         func(d *Def[sampleFacts]) { d.Params = []ParamDef{{Key: "p", Label: "P", Kind: "text"}} },
		"defaults invalid": func(d *Def[sampleFacts]) { d.Validate = func(Params) string { return "no" } },
		"duplicate code":   func(d *Def[sampleFacts]) { d.Code = "test.sample" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			d := base()
			d.Rules = append([]Rule[sampleFacts](nil), d.Rules...)
			mutate(&d)
			defer func() {
				if recover() == nil {
					t.Errorf("Register accepted %s", name)
				}
			}()
			Register(d)
		})
	}
}

func TestDecideModes(t *testing.T) {
	// Defaults: upper enforce, lower warn, kind off.
	d := sample.Decide(Defaults(), sampleFacts{N: 0, Kind: "z"})
	if !d.Allowed() || len(d.Warnings) != 1 || d.Warnings[0].Rule != "lower" || d.Outcome != "small" {
		t.Errorf("defaults: %+v", d)
	}
	d = sample.Decide(Defaults(), sampleFacts{N: 11})
	if d.Allowed() || d.Violations[0].Rule != "upper" || d.Outcome != "" {
		t.Errorf("over max: %+v", d)
	}
	err := d.Err()
	var re *RefusalError
	if !errors.Is(err, ErrRefused) || !errors.As(err, &re) || err.Error() != "contoh ditolak: terlalu besar" {
		t.Errorf("err = %v", err)
	}

	st := State{Exists: true, Enabled: true, Modes: map[string]Mode{"upper": ModeWarn, "lower": ModeEnforce, "kind": ModeEnforce}}
	d = sample.Decide(st, sampleFacts{N: 0, Kind: "z"})
	if got := rules(d.Violations); got != "lower,kind" {
		t.Errorf("violations = %s", got)
	}
	if d := sample.Decide(st, sampleFacts{N: 0, Kind: "z"}, Only("kind")); rules(d.Violations) != "kind" {
		t.Errorf("Only(kind): %s", rules(d.Violations))
	}
	if d := sample.Decide(State{Exists: true, Enabled: false}, sampleFacts{N: 999}); !d.Allowed() || len(d.Warnings) != 0 {
		t.Errorf("disabled: %+v", d)
	}
}

func TestResolveIgnoresStaleState(t *testing.T) {
	st := State{Exists: true, Enabled: true,
		Params: map[string]int64{"max_n": 500, "gone": 1, "min_n": 3}, // 500 > Max → default
		Modes:  map[string]Mode{"upper": "bogus", "removed_rule": ModeOff}}
	r := Resolve(sample.Meta(), st)
	if r.Params.Int("max_n") != 10 || r.Params.Int("min_n") != 3 {
		t.Errorf("params = %v", r.Params.Map())
	}
	if r.Modes["upper"] != ModeEnforce || len(r.Modes) != 3 {
		t.Errorf("modes = %v", r.Modes)
	}
	defer func() {
		if recover() == nil {
			t.Error("Int on an undeclared key did not panic")
		}
	}()
	r.Params.Int("typo")
}

func TestValidateUpdate(t *testing.T) {
	m := sample.Meta()
	for _, u := range []Update{
		{Params: map[string]int64{"nope": 1}},
		{Params: map[string]int64{"max_n": 101}},
		{Params: map[string]int64{"min_n": 50, "max_n": 40}},
		{Modes: map[string]Mode{"upper": "strict"}},
		{Modes: map[string]Mode{"nope": ModeOff}},
	} {
		var inv *InvalidError
		if _, err := m.ValidateUpdate(u); !errors.As(err, &inv) {
			t.Errorf("%+v: err = %v, want InvalidError", u, err)
		}
	}
	stored, err := m.ValidateUpdate(Update{Params: map[string]int64{"max_n": 20}})
	if err != nil || len(stored) != 1 || stored["max_n"] != 20 {
		t.Errorf("stored = %v, err = %v", stored, err)
	}
}

// Sync, Save and Evaluate against the database (migration 097).
func TestStoreRoundTrip(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx, _, q := testutil.OpenTx(t, pool)
	Invalidate()
	t.Cleanup(Invalidate) // the cache may hold this rolled-back transaction's state

	// No row yet: the code's defaults apply.
	d, err := sample.Evaluate(ctx, q, sampleFacts{N: 11})
	if err != nil || d.Allowed() {
		t.Fatalf("before sync: allowed=%v err=%v", d.Allowed(), err)
	}

	if err := Sync(ctx, q); err != nil {
		t.Fatal(err)
	}
	v, err := GetView(ctx, q, "test.sample")
	if err != nil || !v.Enabled || len(v.Rules) != 3 || v.Rules[2].Mode != ModeOff || v.Params[0].Value != 10 {
		t.Fatalf("after sync: %+v err=%v", v, err)
	}

	if err := Save(ctx, q, "test.sample", Update{
		Enabled: true, Params: map[string]int64{"max_n": 50}, Modes: map[string]Mode{"kind": ModeEnforce},
	}, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	d, err = sample.Evaluate(ctx, q, sampleFacts{N: 11, Kind: "z"})
	if err != nil || rules(d.Violations) != "kind" || d.Params["max_n"] != 50 {
		t.Fatalf("after save: %+v err=%v", d, err)
	}

	// Sync again (a restart): the admin's state survives.
	if err := Sync(ctx, q); err != nil {
		t.Fatal(err)
	}
	v, _ = GetView(ctx, q, "test.sample")
	if v.Params[0].Value != 50 || v.Rules[2].Mode != ModeEnforce {
		t.Errorf("sync overwrote state: %+v", v)
	}

	// Disable: nothing is refused.
	if err := Save(ctx, q, "test.sample", Update{Enabled: false}, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	if d, _ := sample.Evaluate(ctx, q, sampleFacts{N: 999, Kind: "z"}); !d.Allowed() {
		t.Errorf("disabled policy refused: %v", d.Violations)
	}
	// Leaving a param out resets it to its default.
	if v, _ := GetView(ctx, q, "test.sample"); v.Params[0].Value != 10 {
		t.Errorf("omitted param = %d, want default 10", v.Params[0].Value)
	}

	if err := Save(ctx, q, "test.nope", Update{}, pgtype.UUID{}); !errors.Is(err, ErrUnknownPolicy) {
		t.Errorf("unknown policy: %v", err)
	}
}

func rules(fs []Finding) string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Rule
	}
	return strings.Join(out, ",")
}
