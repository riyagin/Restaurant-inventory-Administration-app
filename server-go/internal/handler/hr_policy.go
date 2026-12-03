package handler

import (
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// Kebijakan HRD settings (migration 088): the payroll cut-off day. One
// singleton row, edited from HR Settings. Kebijakan Kasbon is a registered
// policy (migration 097, PUT /api/hr/policies/kasbon.request).

// GetPolicySettings — GET /api/hr/policy-settings
func (h *HRWagesHandler) GetPolicySettings(w http.ResponseWriter, r *http.Request) {
	s, err := service.LoadPolicySettings(r.Context(), h.queries)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat pengaturan kebijakan")
		return
	}
	respondJSON(w, http.StatusOK, s)
}

// policySettingsBody: only the payroll cut-off. kasbon_* fields sent by an
// older client are ignored.
type policySettingsBody struct {
	PayrollCutoffDay int32 `json:"payroll_cutoff_day"`
}

func (b policySettingsBody) validate() string {
	if b.PayrollCutoffDay < 0 || b.PayrollCutoffDay > 28 {
		return "tanggal cut-off harus 0 (bulan kalender) atau 1–28"
	}
	return ""
}

// SavePolicySettings — PUT /api/hr/policy-settings
func (h *HRWagesHandler) SavePolicySettings(w http.ResponseWriter, r *http.Request) {
	var b policySettingsBody
	if err := parseBody(r, &b); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	if msg := b.validate(); msg != "" {
		respondError(w, http.StatusBadRequest, msg)
		return
	}
	ctx := r.Context()
	userID := middleware.UserIDFromCtx(ctx)
	s, err := h.queries.UpdateHRPolicySettings(ctx, &db.UpdateHRPolicySettingsParams{
		PayrollCutoffDay: b.PayrollCutoffDay,
		UpdatedBy:        pgtype.UUID{Bytes: userID, Valid: userID != [16]byte{}},
	})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan kebijakan")
		return
	}
	_ = service.LogActivity(ctx, h.queries, service.LogParams{
		UserID:      userID,
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "hr_policy_settings",
		Description: fmt.Sprintf("Mengubah kebijakan HRD: cut-off gaji tgl %d", b.PayrollCutoffDay),
	})
	respondJSON(w, http.StatusOK, s)
}
