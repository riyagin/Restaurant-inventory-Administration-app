package handler

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/policy"
	"inventory-app/server-go/internal/service"
)

// respondPolicyRefusal answers a policy refusal (policy.ErrRefused) with 422:
//
//	{"error": "<prefix>: <reason>; <reason>", "policy": "kasbon.request",
//	 "violations": [{"rule", "name", "message"}, …]}
//
// "error" keeps the shape every page already shows. Returns false when err is
// not a refusal, so the caller can answer 500.
func respondPolicyRefusal(w http.ResponseWriter, err error) bool {
	var re *policy.RefusalError
	if !errors.As(err, &re) {
		return false
	}
	respondJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"error":      re.Error(),
		"policy":     re.Policy,
		"violations": re.Violations,
	})
	return true
}

// PolicyHandler serves the policies of one category (Aturan Kebijakan page).
// Each admin area mounts its own instance behind its own role gate.
type PolicyHandler struct {
	pool     *pgxpool.Pool
	queries  *db.Queries
	category string
}

func NewPolicyHandler(pool *pgxpool.Pool, queries *db.Queries, category string) *PolicyHandler {
	return &PolicyHandler{pool: pool, queries: queries, category: category}
}

// List — GET /api/hr/policies
func (h *PolicyHandler) List(w http.ResponseWriter, r *http.Request) {
	views, err := policy.Views(r.Context(), h.queries, h.category)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat kebijakan")
		return
	}
	respondJSON(w, http.StatusOK, views)
}

// lookup finds a policy of this handler's category; false after answering 404.
func (h *PolicyHandler) lookup(w http.ResponseWriter, code string) (policy.Meta, bool) {
	m, ok := policy.Lookup(code)
	if !ok || m.Category != h.category {
		respondError(w, http.StatusNotFound, "kebijakan tidak ditemukan")
		return policy.Meta{}, false
	}
	return m, true
}

// Get — GET /api/hr/policies/{code}
func (h *PolicyHandler) Get(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	if _, ok := h.lookup(w, code); !ok {
		return
	}
	v, err := policy.GetView(r.Context(), h.queries, code)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat kebijakan")
		return
	}
	respondJSON(w, http.StatusOK, v)
}

// Save — PUT /api/hr/policies/{code}
// Body: {"enabled": bool, "params": {key: int}, "modes": {rule: "enforce"|"warn"|"off"}}
// A parameter left out returns to its default; a rule left out keeps its mode.
func (h *PolicyHandler) Save(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	m, ok := h.lookup(w, code)
	if !ok {
		return
	}
	var body policy.Update
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	ctx := r.Context()
	before, err := policy.GetView(ctx, h.queries, code)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat kebijakan")
		return
	}

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	userID := middleware.UserIDFromCtx(ctx)
	if err := policy.Save(ctx, qtx, code, body, pgtype.UUID{Bytes: userID, Valid: userID != [16]byte{}}); err != nil {
		var inv *policy.InvalidError
		if errors.As(err, &inv) {
			respondError(w, http.StatusBadRequest, inv.Msg)
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal menyimpan kebijakan")
		return
	}
	after, err := policy.GetView(ctx, qtx, code)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat kebijakan")
		return
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      userID,
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "policy",
		Description: fmt.Sprintf("Mengubah kebijakan %s (%s): %s", m.Name, code, describePolicyChange(before, after)),
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan kebijakan")
		return
	}
	// Save dropped the cache inside the transaction; drop it again now that
	// the change is committed, in case a check reloaded the old state between.
	policy.Invalidate()
	respondJSON(w, http.StatusOK, after)
}

var modeLabel = map[policy.Mode]string{
	policy.ModeEnforce: "wajib", policy.ModeWarn: "peringatan", policy.ModeOff: "nonaktif",
}

// describePolicyChange lists what differs between two views, for the log.
func describePolicyChange(before, after policy.View) string {
	var parts []string
	if before.Enabled != after.Enabled {
		parts = append(parts, map[bool]string{true: "diaktifkan", false: "dinonaktifkan"}[after.Enabled])
	}
	prev := map[string]int64{}
	for _, p := range before.Params {
		prev[p.Key] = p.Value
	}
	for _, p := range after.Params {
		if prev[p.Key] != p.Value {
			parts = append(parts, fmt.Sprintf("%s %d → %d", p.Label, prev[p.Key], p.Value))
		}
	}
	prevMode := map[string]policy.Mode{}
	for _, rv := range before.Rules {
		prevMode[rv.Code] = rv.Mode
	}
	for _, rv := range after.Rules {
		if prevMode[rv.Code] != rv.Mode {
			parts = append(parts, fmt.Sprintf("aturan \"%s\" %s → %s", rv.Name, modeLabel[prevMode[rv.Code]], modeLabel[rv.Mode]))
		}
	}
	if len(parts) == 0 {
		return "tidak ada perubahan"
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}
