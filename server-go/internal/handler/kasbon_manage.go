package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// Manager-only kasbon edit / cancel (routes behind RequireManager, so manager
// and superuser). Unlike PUT /api/hr/kasbons/{id} and POST …/cancel, these
// also reach a processed (disbursed) kasbon — see service/kasbon_manage.go.

type kasbonManageBody struct {
	kasbonBody
	Reason string `json:"reason"`
}

func (h *KasbonHandler) loadManageable(w http.ResponseWriter, r *http.Request) (*db.Kasbon, bool) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return nil, false
	}
	k, err := h.queries.GetKasbonByID(r.Context(), pgtype.UUID{Bytes: id, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "kasbon tidak ditemukan")
			return nil, false
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil kasbon")
		return nil, false
	}
	if !service.CanManage(k.Status) {
		respondError(w, http.StatusBadRequest, "kasbon yang sudah lunas, ditolak atau dibatalkan tidak dapat diubah")
		return nil, false
	}
	return k, true
}

// Manage — PUT /api/hr/kasbons/{id}/manage
// Body: the usual kasbon fields + reason. For a processed kasbon,
// installments are the new schedule of what is still owed (amount − repaid).
func (h *KasbonHandler) Manage(w http.ResponseWriter, r *http.Request) {
	k, ok := h.loadManageable(w, r)
	if !ok {
		return
	}
	var body kasbonManageBody
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	body.Reason = strings.TrimSpace(body.Reason)
	if body.Reason == "" {
		respondError(w, http.StatusBadRequest, service.ErrKasbonReason.Error())
		return
	}
	ctx := r.Context()
	by := middleware.UserIDFromCtx(ctx)
	byID := pgtype.UUID{Bytes: by, Valid: by != [16]byte{}}

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	var updated *db.Kasbon
	if k.Status == "processed" {
		fundID, err := parseUUID(strings.TrimSpace(body.FundSourceAccountID))
		if err != nil {
			respondError(w, http.StatusBadRequest, "sumber dana tidak valid")
			return
		}
		if _, err := h.queries.GetAccountByID(ctx, pgtype.UUID{Bytes: fundID, Valid: true}); err != nil {
			respondError(w, http.StatusBadRequest, "akun sumber dana tidak ditemukan")
			return
		}
		body.Details, body.SendingMethod = strings.TrimSpace(body.Details), strings.TrimSpace(body.SendingMethod)
		if body.Amount <= 0 || body.Details == "" || body.SendingMethod == "" {
			respondError(w, http.StatusBadRequest, "jumlah, keterangan dan metode pengiriman wajib diisi")
			return
		}
		ins := make([]service.InstallmentInput, 0, len(body.Installments))
		for _, raw := range body.Installments {
			dm, err := parseMonth(raw.DueMonth)
			if err != nil {
				respondError(w, http.StatusBadRequest, "format bulan cicilan tidak valid")
				return
			}
			ins = append(ins, service.InstallmentInput{DueMonth: dm, Amount: raw.Amount})
		}
		updated, err = service.EditProcessedKasbon(ctx, qtx, k, service.KasbonEdit{
			Amount: body.Amount, Details: body.Details, SendingMethod: body.SendingMethod,
			FundSourceAccountID: pgtype.UUID{Bytes: fundID, Valid: true},
			Installments: ins, Reason: body.Reason, By: byID, Today: today(),
		})
		if err != nil {
			if errors.Is(err, service.ErrPiutangAccountMissing) {
				respondError(w, http.StatusInternalServerError, err.Error())
				return
			}
			respondError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		fundID, resolutionMonth, installments, ok := h.validateKasbonEdit(w, r, k, &body.kasbonBody)
		if !ok {
			return
		}
		updated, err = qtx.UpdateKasbon(ctx, &db.UpdateKasbonParams{
			Amount: body.Amount, Details: body.Details, SendingMethod: body.SendingMethod,
			FundSourceAccountID: pgtype.UUID{Bytes: fundID, Valid: true},
			ResolutionMonth:     pgtype.Date{Time: resolutionMonth, Valid: true},
			ID:                  k.ID,
		})
		if err != nil {
			respondError(w, http.StatusInternalServerError, "gagal memperbarui kasbon")
			return
		}
		if err := qtx.DeleteKasbonInstallments(ctx, k.ID); err != nil {
			respondError(w, http.StatusInternalServerError, "gagal memperbarui cicilan kasbon")
			return
		}
		for _, ins := range installments {
			if _, err := qtx.CreateKasbonInstallment(ctx, &db.CreateKasbonInstallmentParams{
				KasbonID: k.ID, DueMonth: pgtype.Date{Time: service.FirstOfMonth(ins.DueMonth), Valid: true}, Amount: ins.Amount,
			}); err != nil {
				respondError(w, http.StatusInternalServerError, "gagal menyimpan cicilan kasbon")
				return
			}
		}
	}

	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID: by, Username: middleware.UsernameFromCtx(ctx),
		Action: "UPDATE", EntityType: "kasbon", EntityID: k.ID.Bytes,
		Description: fmt.Sprintf("Mengubah kasbon %s (%s): %d → %d. Alasan: %s", k.KasbonNumber, k.Status, k.Amount, body.Amount, body.Reason),
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan data")
		return
	}
	respondJSON(w, http.StatusOK, updated)
}

// Void — POST /api/hr/kasbons/{id}/void {reason}
// Cancels a pending, approved or processed kasbon. A processed one returns
// what is still owed to its fund source; deducted installments stay repaid.
func (h *KasbonHandler) Void(w http.ResponseWriter, r *http.Request) {
	k, ok := h.loadManageable(w, r)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	body.Reason = strings.TrimSpace(body.Reason)
	if body.Reason == "" {
		respondError(w, http.StatusBadRequest, service.ErrKasbonReason.Error())
		return
	}
	ctx := r.Context()
	by := middleware.UserIDFromCtx(ctx)

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	var updated *db.Kasbon
	var returned int64
	if k.Status == "processed" {
		updated, returned, err = service.CancelProcessedKasbon(ctx, qtx, k, body.Reason,
			pgtype.UUID{Bytes: by, Valid: by != [16]byte{}}, today())
	} else {
		updated, err = qtx.SetKasbonCancelled(ctx, k.ID)
	}
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal membatalkan kasbon")
		return
	}

	desc := fmt.Sprintf("Membatalkan kasbon %s (%s). Alasan: %s", k.KasbonNumber, k.Status, body.Reason)
	if returned > 0 {
		desc += fmt.Sprintf(" — sisa %d dikembalikan ke sumber dana", returned)
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID: by, Username: middleware.UsernameFromCtx(ctx),
		Action: "UPDATE", EntityType: "kasbon", EntityID: k.ID.Bytes, Description: desc,
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan data")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"kasbon": updated, "returned": returned})
}
