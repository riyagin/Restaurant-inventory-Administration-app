package policy

import (
	"context"
	"errors"
	"strings"
	"time"

	"inventory-app/server-go/internal/db"
)

// State is what the database holds for one policy. A zero State (no row)
// means "as defined in code": enabled, default params, default modes.
type State struct {
	Exists        bool
	Enabled       bool
	Version       int
	Params        map[string]int64 // overrides; unknown keys are ignored
	Modes         map[string]Mode  // per rule; missing → the rule's default
	UpdatedAt     *time.Time
	UpdatedByName string
}

// Resolved is a policy with its state applied.
type Resolved struct {
	Meta    Meta
	Enabled bool
	Params  Params
	Modes   map[string]Mode
}

// Resolve merges a stored state over the definition. Stored values that no
// longer fit the definition (a parameter removed from code, a value outside
// its bounds, an unknown mode) fall back to the default.
func Resolve(m Meta, st State) Resolved {
	r := Resolved{Meta: m, Enabled: !st.Exists || st.Enabled, Params: defaultParams(m.Code, m.Params), Modes: map[string]Mode{}}
	for _, pd := range m.Params {
		if v, ok := st.Params[pd.Key]; ok && v >= pd.Min && (pd.Max == 0 || v <= pd.Max) {
			r.Params.values[pd.Key] = v
		}
	}
	for _, rule := range m.Rules {
		mode := rule.DefaultMode
		if sm, ok := st.Modes[rule.Code]; ok && sm.Valid() {
			mode = sm
		}
		r.Modes[rule.Code] = mode
	}
	return r
}

// Finding is one failed rule.
type Finding struct {
	Rule    string `json:"rule"`
	Name    string `json:"name"`
	Message string `json:"message"`
}

// Decision is the result of checking facts against a policy.
type Decision struct {
	Policy     string           `json:"policy"`
	Version    int              `json:"version"`
	Enabled    bool             `json:"enabled"`
	Outcome    string           `json:"outcome"`    // set only when allowed
	Violations []Finding        `json:"violations"` // failed 'enforce' rules
	Warnings   []Finding        `json:"warnings"`   // failed 'warn' rules
	Params     map[string]int64 `json:"params"`
	Modes      map[string]Mode  `json:"modes"`

	refusal string
}

// Allowed reports whether no enforced rule failed.
func (d Decision) Allowed() bool { return len(d.Violations) == 0 }

// Err is nil when allowed, otherwise a *RefusalError.
func (d Decision) Err() error {
	if d.Allowed() {
		return nil
	}
	return &RefusalError{Policy: d.Policy, Prefix: d.refusal, Violations: d.Violations}
}

// ErrRefused matches every policy refusal: errors.Is(err, policy.ErrRefused).
var ErrRefused = errors.New("ditolak oleh kebijakan")

// RefusalError carries every enforced rule that failed. Handlers answer it
// with 422 (handler.respondPolicyRefusal).
type RefusalError struct {
	Policy     string
	Prefix     string
	Violations []Finding
}

func (e *RefusalError) Error() string {
	msgs := make([]string, len(e.Violations))
	for i, v := range e.Violations {
		msgs[i] = v.Message
	}
	return e.Prefix + ": " + strings.Join(msgs, "; ")
}

func (e *RefusalError) Is(target error) bool { return target == ErrRefused }

// Option narrows an evaluation.
type Option func(*evalOpts)

type evalOpts struct{ only map[string]bool }

// Only evaluates just the named rules — e.g. re-checking the installment rule
// when an approver changes the split, without re-judging the whole request.
func Only(rules ...string) Option {
	return func(o *evalOpts) {
		if o.only == nil {
			o.only = map[string]bool{}
		}
		for _, r := range rules {
			o.only[r] = true
		}
	}
}

// Evaluate loads the policy's state (cached) and decides. The error is only
// for failing to load the state; a refusal is in the Decision (d.Err()).
func (p *Policy[F]) Evaluate(ctx context.Context, q *db.Queries, f F, opts ...Option) (Decision, error) {
	st, err := stateOf(ctx, q, p.def.Code)
	if err != nil {
		return Decision{}, err
	}
	return p.Decide(st, f, opts...), nil
}

// Decide applies a given state — pure, for tests and previews.
func (p *Policy[F]) Decide(st State, f F, opts ...Option) Decision {
	var o evalOpts
	for _, opt := range opts {
		opt(&o)
	}
	r := Resolve(*p.meta, st)
	d := Decision{
		Policy: p.def.Code, Version: p.def.Version, Enabled: r.Enabled,
		Violations: []Finding{}, Warnings: []Finding{},
		Params: r.Params.Map(), Modes: r.Modes, refusal: p.def.RefusalMessage,
	}
	if r.Enabled {
		for _, rule := range p.def.Rules {
			mode := r.Modes[rule.Code]
			if mode == ModeOff || (o.only != nil && !o.only[rule.Code]) {
				continue
			}
			msg := rule.Check(f, r.Params)
			if msg == "" {
				continue
			}
			fd := Finding{Rule: rule.Code, Name: rule.Name, Message: msg}
			if mode == ModeEnforce {
				d.Violations = append(d.Violations, fd)
			} else {
				d.Warnings = append(d.Warnings, fd)
			}
		}
	}
	if d.Allowed() && p.def.Outcome != nil {
		d.Outcome = p.def.Outcome(f, r.Params)
	}
	return d
}

// Defaults is the state a policy has before anyone changes it.
func Defaults() State { return State{} }
