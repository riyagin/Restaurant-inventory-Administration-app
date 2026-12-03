// Package policy is the one way business policies are defined and checked.
//
// A policy is a set of named conditions (rules) guarding an action — "who may
// file a kasbon, for how much, when". Each policy is defined in code, in its
// own file under internal/policy/catalog: its rules, the parameters they read
// and their defaults. The database tracks its state (migration 097):
//
//   - policies:     on/off, parameter overrides, definition version
//   - policy_rules: per rule, 'enforce' | 'warn' | 'off'
//
// Before an action proceeds, the code asks the policy:
//
//	d, err := catalog.KasbonRequest.Evaluate(ctx, q, facts)
//	if err != nil { … }          // could not load the policy state
//	if err := d.Err(); err != nil { … }  // refused: *RefusalError, errors.Is(err, policy.ErrRefused)
//
// Evaluate reads the state through a short in-memory cache (cacheTTL), so a
// check costs no query on the hot path. Rows for a new policy or rule are
// created from the code on server start (Sync); until then, or if a row is
// missing, the code's defaults apply — a policy degrades to its rules, never
// to "no rules".
//
// Changing a policy:
//   - a threshold, or whether a rule refuses/warns/is ignored → no code change:
//     edit it on the Aturan Kebijakan page (PUT /api/hr/policies/{code});
//   - a new condition → add a Rule to the policy's file (it syncs as its
//     DefaultMode on the next start) and bump Version;
//   - a new policy → add a file to catalog with Register(...) and call it
//     where the action happens.
package policy

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Mode is how a rule is enforced.
type Mode string

const (
	ModeEnforce Mode = "enforce" // a failure refuses the action
	ModeWarn    Mode = "warn"    // a failure is reported; the action proceeds
	ModeOff     Mode = "off"     // not evaluated
)

// Valid reports whether m is one of the three modes.
func (m Mode) Valid() bool { return m == ModeEnforce || m == ModeWarn || m == ModeOff }

// ParamKind tells the UI how to show and edit a parameter. Every parameter is
// an integer underneath (money is whole rupiah).
type ParamKind string

const (
	KindNumber ParamKind = "number"
	KindMoney  ParamKind = "money"
)

// ParamDef declares one tunable value a policy's rules read.
type ParamDef struct {
	Key     string    `json:"key"`
	Label   string    `json:"label"`
	Hint    string    `json:"hint,omitempty"`
	Unit    string    `json:"unit,omitempty"` // shown after the input: "hari", "poin", "kali"
	Kind    ParamKind `json:"kind"`
	Default int64     `json:"default"`
	Min     int64     `json:"min"`
	Max     int64     `json:"max"` // 0 = no upper bound
}

// Params are a policy's resolved parameter values (defaults merged with the
// stored overrides).
type Params struct {
	policy string
	values map[string]int64
}

// Int returns a parameter. Asking for a key the policy does not declare is a
// programming error and panics, so a typo fails the policy's tests rather
// than silently reading 0.
func (p Params) Int(key string) int64 {
	v, ok := p.values[key]
	if !ok {
		panic(fmt.Sprintf("policy %s: undeclared parameter %q", p.policy, key))
	}
	return v
}

// Map is a copy of every value, keyed by parameter.
func (p Params) Map() map[string]int64 {
	out := make(map[string]int64, len(p.values))
	for k, v := range p.values {
		out[k] = v
	}
	return out
}

// Rule is one condition of a policy over facts F.
type Rule[F any] struct {
	Code        string
	Name        string
	Description string
	DefaultMode Mode
	// Check returns "" when the condition holds, otherwise the reason in
	// Indonesian, shown to the user as is.
	Check func(f F, p Params) string
}

// Def is the full definition of a policy over facts F.
type Def[F any] struct {
	Code        string // "<area>.<action>", e.g. "kasbon.request"
	Category    string // which admin area edits it, e.g. "hr"
	Name        string
	Description string
	// Version is bumped when the conditions change meaning; it is stored on
	// sync and shown next to the policy.
	Version int
	// RefusalMessage prefixes the reasons when the policy refuses.
	RefusalMessage string
	Params         []ParamDef
	Rules          []Rule[F]
	// Validate checks constraints between parameters (min ≤ max, …) when they
	// are saved. Returns "" when valid. Optional.
	Validate func(p Params) string
	// Outcome classifies an allowed action (e.g. the kasbon approval track).
	// Optional; not called when the policy refuses.
	Outcome func(f F, p Params) string
}

// Meta is the type-independent description of a registered policy.
type Meta struct {
	Code           string
	Category       string
	Name           string
	Description    string
	Version        int
	RefusalMessage string
	Params         []ParamDef
	Rules          []RuleMeta
	validate       func(p Params) string
}

// RuleMeta describes one rule without its check.
type RuleMeta struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
	DefaultMode Mode   `json:"default_mode"`
}

// Policy is a registered policy, ready to evaluate facts of type F.
type Policy[F any] struct {
	def  Def[F]
	meta *Meta
}

// Code is the policy's identifier.
func (p *Policy[F]) Code() string { return p.def.Code }

// Meta describes the policy.
func (p *Policy[F]) Meta() Meta { return *p.meta }

var (
	regMu    sync.RWMutex
	registry = map[string]*Meta{}

	policyCodeRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	identRe      = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// Register validates a definition and adds it to the registry. It panics on
// an invalid definition: policies are registered from package-level vars, so
// a mistake stops the server (and every test) instead of shipping.
func Register[F any](d Def[F]) *Policy[F] {
	if err := checkDef(d); err != nil {
		panic(fmt.Sprintf("policy.Register(%q): %v", d.Code, err))
	}
	m := &Meta{
		Code: d.Code, Category: d.Category, Name: d.Name, Description: d.Description,
		Version: d.Version, RefusalMessage: d.RefusalMessage,
		Params: append([]ParamDef(nil), d.Params...), validate: d.Validate,
	}
	for _, r := range d.Rules {
		m.Rules = append(m.Rules, RuleMeta{Code: r.Code, Name: r.Name, Description: r.Description, DefaultMode: r.DefaultMode})
	}
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := registry[d.Code]; dup {
		panic(fmt.Sprintf("policy.Register: %q registered twice", d.Code))
	}
	registry[d.Code] = m
	return &Policy[F]{def: d, meta: m}
}

func checkDef[F any](d Def[F]) error {
	switch {
	case !policyCodeRe.MatchString(d.Code):
		return errors.New(`code must look like "area.action" (lowercase, dots, underscores)`)
	case strings.TrimSpace(d.Category) == "" || strings.TrimSpace(d.Name) == "":
		return errors.New("category and name are required")
	case d.Version < 1:
		return errors.New("version must be ≥ 1")
	case strings.TrimSpace(d.RefusalMessage) == "":
		return errors.New("refusal message is required")
	case len(d.Rules) == 0:
		return errors.New("a policy needs at least one rule")
	}
	seen := map[string]bool{}
	for _, p := range d.Params {
		switch {
		case !identRe.MatchString(p.Key):
			return fmt.Errorf("param %q: key must be lowercase snake_case", p.Key)
		case seen["param:"+p.Key]:
			return fmt.Errorf("param %q declared twice", p.Key)
		case p.Kind != KindNumber && p.Kind != KindMoney:
			return fmt.Errorf("param %q: unknown kind %q", p.Key, p.Kind)
		case p.Max != 0 && p.Max < p.Min:
			return fmt.Errorf("param %q: max < min", p.Key)
		case p.Default < p.Min || (p.Max != 0 && p.Default > p.Max):
			return fmt.Errorf("param %q: default %d outside [%d, %d]", p.Key, p.Default, p.Min, p.Max)
		}
		seen["param:"+p.Key] = true
	}
	for _, r := range d.Rules {
		switch {
		case !identRe.MatchString(r.Code):
			return fmt.Errorf("rule %q: code must be lowercase snake_case", r.Code)
		case seen["rule:"+r.Code]:
			return fmt.Errorf("rule %q declared twice", r.Code)
		case strings.TrimSpace(r.Name) == "":
			return fmt.Errorf("rule %q: name is required", r.Code)
		case !r.DefaultMode.Valid():
			return fmt.Errorf("rule %q: invalid default mode %q", r.Code, r.DefaultMode)
		case r.Check == nil:
			return fmt.Errorf("rule %q: check is nil", r.Code)
		}
		seen["rule:"+r.Code] = true
	}
	if d.Validate != nil {
		if msg := d.Validate(defaultParams(d.Code, d.Params)); msg != "" {
			return fmt.Errorf("defaults fail Validate: %s", msg)
		}
	}
	return nil
}

// All lists every registered policy, ordered by category then code.
func All() []Meta {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]Meta, 0, len(registry))
	for _, m := range registry {
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// Lookup finds a registered policy by code.
func Lookup(code string) (Meta, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	m, ok := registry[code]
	if !ok {
		return Meta{}, false
	}
	return *m, true
}

func defaultParams(code string, defs []ParamDef) Params {
	p := Params{policy: code, values: make(map[string]int64, len(defs))}
	for _, d := range defs {
		p.values[d.Key] = d.Default
	}
	return p
}
