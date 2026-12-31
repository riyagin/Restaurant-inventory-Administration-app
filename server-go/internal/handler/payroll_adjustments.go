package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

type lineAdjustmentBody struct {
	Amount int64  `json:"amount"`
	Note   string `json:"note"`
}

var adjustKindLabel = map[string]string{
	service.AdjustKasbon:        "Kasbon",
	service.AdjustUnpaidLeave:   "Libur/Alpha tidak dibayar",
	service.AdjustHalfDay:       "Setengah hari",
	service.AdjustAttendanceCut: "Telat/pulang awal",
}

// SetLineAdjustment — PUT /api/hr/payroll/lines/{id}/adjustments/{kind}
// ({amount, note}) overrides one cut of an open line; DELETE restores the
// calculated figure. See service.SetLineAdjustment.
func (h *PayrollHandler) SetLineAdjustment(w http.ResponseWriter, r *http.Request) {
	h.lineAdjustment(w, r, false)
}

// ClearLineAdjustment — DELETE /api/hr/payroll/lines/{id}/adjustments/{kind}
func (h *PayrollHandler) ClearLineAdjustment(w http.ResponseWriter, r *http.Request) {
	h.lineAdjustment(w, r, true)
}

func (h *PayrollHandler) lineAdjustment(w http.ResponseWriter, r *http.Request, clear bool) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	kind := chi.URLParam(r, "kind")
	if !service.ValidAdjustKind(kind) {
		respondError(w, http.StatusBadRequest, "jenis potongan tidak dikenal")
		return
	}
	var body lineAdjustmentBody
	if !clear {
		if err := parseBody(r, &body); err != nil {
			respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
			return
		}
		body.Note = strings.TrimSpace(body.Note)
		if body.Note == "" {
			respondError(w, http.StatusBadRequest, service.ErrAdjustmentNote.Error())
			return
		}
		if body.Amount < 0 {
			respondError(w, http.StatusBadRequest, "potongan tidak boleh negatif")
			return
		}
	}

	ctx := r.Context()
	pgID := pgtype.UUID{Bytes: id, Valid: true}
	line, err := h.queries.GetPayrollLineByID(ctx, pgID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondError(w, http.StatusNotFound, "baris penggajian tidak ditemukan")
			return
		}
		respondError(w, http.StatusInternalServerError, "gagal mengambil baris penggajian")
		return
	}
	period, err := h.queries.GetPayrollPeriodByID(ctx, line.PayrollPeriodID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil periode penggajian")
		return
	}
	if period.Status != "open" {
		respondError(w, http.StatusConflict, service.ErrPeriodLocked.Error())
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
	updated, err := service.SetLineAdjustment(ctx, qtx, line, period.PeriodMonth.Time, service.SetLineAdjustmentInput{
		Kind: kind, Amount: body.Amount, Note: body.Note, Clear: clear,
		UpdatedBy: pgtype.UUID{Bytes: userID, Valid: userID != [16]byte{}},
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrKasbonOverOutstanding), errors.Is(err, service.ErrAdjustmentNote):
			respondError(w, http.StatusBadRequest, err.Error())
		default:
			respondError(w, http.StatusInternalServerError, "gagal menyimpan perubahan potongan")
		}
		return
	}

	desc := fmt.Sprintf("Mengubah potongan %s menjadi %d (%s)", adjustKindLabel[kind], body.Amount, body.Note)
	if clear {
		desc = fmt.Sprintf("Mengembalikan potongan %s ke hitungan sistem", adjustKindLabel[kind])
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      userID,
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "payroll_line",
		EntityID:    id,
		Description: desc,
	})

	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan data")
		return
	}
	respondJSON(w, http.StatusOK, updated)
}
