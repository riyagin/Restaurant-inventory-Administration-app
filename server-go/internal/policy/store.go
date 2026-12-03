package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// cacheTTL bounds how stale a check can be on another server instance after
// a policy is edited. The instance that saves invalidates at once.
const cacheTTL = 30 * time.Second

var cache struct {
	mu     sync.Mutex
	states map[string]State
	at     time.Time
}

// Invalidate drops the cached state; the next check reloads it.
func Invalidate() {
	cache.mu.Lock()
	cache.states = nil
	cache.mu.Unlock()
}

func stateOf(ctx context.Context, q *db.Queries, code string) (State, error) {
	all, err := loadStates(ctx, q)
	if err != nil {
		return State{}, err
	}
	return all[code], nil
}

func loadStates(ctx context.Context, q *db.Queries) (map[string]State, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.states != nil && time.Since(cache.at) < cacheTTL {
		return cache.states, nil
	}
	states, err := readStates(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("memuat status kebijakan: %w", err)
	}
	cache.states, cache.at = states, time.Now()
	return states, nil
}

func readStates(ctx context.Context, q *db.Queries) (map[string]State, error) {
	rows, err := q.ListPolicyStates(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]State, len(rows))
	for _, r := range rows {
		st := State{Exists: true, Enabled: r.Enabled, Version: int(r.Version), Modes: map[string]Mode{}, UpdatedByName: r.UpdatedByName}
		if len(r.Params) > 0 {
			// A malformed value is ignored key by key: decode into json.Number
			// so "abc" or 1.5 cannot zero the others.
			var raw map[string]json.Number
			if err := json.Unmarshal(r.Params, &raw); err == nil {
				st.Params = make(map[string]int64, len(raw))
				for k, v := range raw {
					if n, err := v.Int64(); err == nil {
						st.Params[k] = n
					}
				}
			}
		}
		if r.UpdatedAt.Valid {
			t := r.UpdatedAt.Time
			st.UpdatedAt = &t
		}
		out[r.Code] = st
	}
	modes, err := q.ListPolicyRuleModes(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range modes {
		if st, ok := out[m.PolicyCode]; ok {
			st.Modes[m.RuleCode] = Mode(m.Mode)
		}
	}
	return out, nil
}

// Sync writes every registered policy and rule into the tables: new ones are
// created at their defaults, existing ones get fresh labels and version. The
// state an admin set is never overwritten, and rows for a policy or rule no
// longer in code are left alone (an older binary must not wipe the config of
// a newer one). Called once on server start.
func Sync(ctx context.Context, q *db.Queries) error {
	for _, m := range All() {
		if err := syncOne(ctx, q, m); err != nil {
			return err
		}
	}
	Invalidate()
	return nil
}

func syncOne(ctx context.Context, q *db.Queries, m Meta) error {
	if err := q.SyncPolicy(ctx, &db.SyncPolicyParams{
		Code: m.Code, Category: m.Category, Name: m.Name, Description: m.Description, Version: int32(m.Version),
	}); err != nil {
		return fmt.Errorf("sync policy %s: %w", m.Code, err)
	}
	for i, r := range m.Rules {
		if err := q.SyncPolicyRule(ctx, &db.SyncPolicyRuleParams{
			PolicyCode: m.Code, RuleCode: r.Code, Name: r.Name, Description: r.Description,
			SortOrder: int32(i + 1), DefaultMode: string(r.DefaultMode),
		}); err != nil {
			return fmt.Errorf("sync rule %s/%s: %w", m.Code, r.Code, err)
		}
	}
	return nil
}

// ── Admin view & save ───────────────────────────────────────────────────────

// View is a policy as the admin page shows it.
type View struct {
	Code          string      `json:"code"`
	Category      string      `json:"category"`
	Name          string      `json:"name"`
	Description   string      `json:"description"`
	Version       int         `json:"version"`
	Enabled       bool        `json:"enabled"`
	Params        []ParamView `json:"params"`
	Rules         []RuleView  `json:"rules"`
	UpdatedAt     *time.Time  `json:"updated_at"`
	UpdatedByName string      `json:"updated_by_name"`
}

// ParamView is a parameter with its current value.
type ParamView struct {
	ParamDef
	Value int64 `json:"value"`
}

// RuleView is a rule with its current mode.
type RuleView struct {
	RuleMeta
	Mode Mode `json:"mode"`
}

func viewOf(m Meta, st State) View {
	r := Resolve(m, st)
	v := View{
		Code: m.Code, Category: m.Category, Name: m.Name, Description: m.Description, Version: m.Version,
		Enabled: r.Enabled, Params: []ParamView{}, Rules: []RuleView{},
		UpdatedAt: st.UpdatedAt, UpdatedByName: st.UpdatedByName,
	}
	for _, p := range m.Params {
		v.Params = append(v.Params, ParamView{ParamDef: p, Value: r.Params.Int(p.Key)})
	}
	for _, rule := range m.Rules {
		v.Rules = append(v.Rules, RuleView{RuleMeta: rule, Mode: r.Modes[rule.Code]})
	}
	return v
}

// Views lists the registered policies of a category with their current state,
// read fresh (not from the cache) since this is the page that edits them.
func Views(ctx context.Context, q *db.Queries, category string) ([]View, error) {
	states, err := readStates(ctx, q)
	if err != nil {
		return nil, err
	}
	out := []View{}
	for _, m := range All() {
		if category == "" || m.Category == category {
			out = append(out, viewOf(m, states[m.Code]))
		}
	}
	return out, nil
}

// GetView is one policy's View, read fresh.
func GetView(ctx context.Context, q *db.Queries, code string) (View, error) {
	m, ok := Lookup(code)
	if !ok {
		return View{}, ErrUnknownPolicy
	}
	states, err := readStates(ctx, q)
	if err != nil {
		return View{}, err
	}
	return viewOf(m, states[code]), nil
}

// ErrUnknownPolicy: no policy with that code is registered.
var ErrUnknownPolicy = errors.New("kebijakan tidak ditemukan")

// InvalidError is a rejected Update; the message is for the user.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Update is a full replacement of a policy's state. Params and Modes may omit
// keys: an omitted parameter is reset to its default, an omitted rule keeps
// its mode.
type Update struct {
	Enabled bool             `json:"enabled"`
	Params  map[string]int64 `json:"params"`
	Modes   map[string]Mode  `json:"modes"`
}

// Validate checks an update against the definition and returns the params
// to store (only the declared keys).
func (m Meta) ValidateUpdate(u Update) (map[string]int64, error) {
	declared := map[string]ParamDef{}
	for _, p := range m.Params {
		declared[p.Key] = p
	}
	for k := range u.Params {
		if _, ok := declared[k]; !ok {
			return nil, &InvalidError{fmt.Sprintf("parameter %q tidak dikenal", k)}
		}
	}
	rules := map[string]bool{}
	for _, r := range m.Rules {
		rules[r.Code] = true
	}
	for k, mode := range u.Modes {
		if !rules[k] {
			return nil, &InvalidError{fmt.Sprintf("aturan %q tidak dikenal", k)}
		}
		if !mode.Valid() {
			return nil, &InvalidError{fmt.Sprintf("mode %q tidak valid untuk aturan %q", mode, k)}
		}
	}
	p := defaultParams(m.Code, m.Params)
	stored := map[string]int64{}
	for _, pd := range m.Params {
		v, ok := u.Params[pd.Key]
		if !ok {
			continue
		}
		if v < pd.Min || (pd.Max != 0 && v > pd.Max) {
			if pd.Max != 0 {
				return nil, &InvalidError{fmt.Sprintf("%s harus antara %d dan %d", pd.Label, pd.Min, pd.Max)}
			}
			return nil, &InvalidError{fmt.Sprintf("%s minimal %d", pd.Label, pd.Min)}
		}
		p.values[pd.Key] = v
		stored[pd.Key] = v
	}
	if m.validate != nil {
		if msg := m.validate(p); msg != "" {
			return nil, &InvalidError{msg}
		}
	}
	return stored, nil
}

// Save validates and stores an update in q (pass a transaction's queries to
// make it atomic with an activity-log row), and drops the cache. The caller
// must commit before the change is visible to other connections.
func Save(ctx context.Context, q *db.Queries, code string, u Update, userID pgtype.UUID) error {
	m, ok := Lookup(code)
	if !ok {
		return ErrUnknownPolicy
	}
	params, err := m.ValidateUpdate(u)
	if err != nil {
		return err
	}
	// The row may not exist yet if the server has not synced since the policy
	// was added; make sure it does.
	if err := syncOne(ctx, q, m); err != nil {
		return err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if err := q.UpdatePolicyState(ctx, &db.UpdatePolicyStateParams{
		Code: code, Enabled: u.Enabled, Params: raw, UpdatedBy: userID,
	}); err != nil {
		return err
	}
	for rule, mode := range u.Modes {
		if err := q.UpdatePolicyRuleMode(ctx, &db.UpdatePolicyRuleModeParams{
			PolicyCode: code, RuleCode: rule, Mode: string(mode), UpdatedBy: userID,
		}); err != nil {
			return err
		}
	}
	Invalidate()
	return nil
}
