package handler

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// ListBranchAttendanceModes — GET /api/hr/attendance/branch-modes
// Each branch's attendance source: live (kiosk, judged nightly) or batch
// (fingerprint file imported periodically, judged up to attendance_data_through).
func (h *AttendanceHandler) ListBranchAttendanceModes(w http.ResponseWriter, r *http.Request) {
	rows, err := h.queries.ListBranchAttendanceModes(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil sumber absensi cabang")
		return
	}
	if rows == nil {
		rows = []*db.ListBranchAttendanceModesRow{}
	}
	respondJSON(w, http.StatusOK, rows)
}

// SetBranchAttendanceMode — PUT /api/hr/attendance/branch-modes/{id}
// {mode: live|batch, data_through?: YYYY-MM-DD}. Switching re-evaluates from
// the start of the current points period (or the period holding the first
// newly pending/covered day, if earlier) to yesterday, so Alpa written on
// days the branch has no data for are removed and their penalties with them.
func (h *AttendanceHandler) SetBranchAttendanceMode(w http.ResponseWriter, r *http.Request) {
	branchUUID, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "cabang tidak valid")
		return
	}
	var body struct {
		Mode        string `json:"mode"`
		DataThrough string `json:"data_through"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	if body.Mode != service.AttendanceModeLive && body.Mode != service.AttendanceModeBatch {
		respondError(w, http.StatusBadRequest, "sumber absensi harus live atau batch")
		return
	}
	yesterday := service.TodayWIB().AddDate(0, 0, -1)
	var through pgtype.Date
	if s := strings.TrimSpace(body.DataThrough); s != "" && body.Mode == service.AttendanceModeBatch {
		d, perr := time.Parse("2006-01-02", s)
		if perr != nil {
			respondError(w, http.StatusBadRequest, "format tanggal tidak valid (YYYY-MM-DD)")
			return
		}
		if d.After(yesterday) {
			respondError(w, http.StatusBadRequest, "data lengkap paling lambat sampai kemarin")
			return
		}
		through = pgtype.Date{Time: d, Valid: true}
	}

	ctx := r.Context()
	branchID := pgtype.UUID{Bytes: branchUUID, Valid: true}
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	before, err := qtx.GetBranchAttendanceMode(ctx, branchID)
	if err != nil {
		respondError(w, http.StatusNotFound, "cabang tidak ditemukan")
		return
	}
	if err := qtx.SetBranchAttendanceMode(ctx, &db.SetBranchAttendanceModeParams{
		ID: branchID, AttendanceMode: body.Mode, DataThrough: through,
	}); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan sumber absensi")
		return
	}

	// Re-evaluate everything the change can affect: from the earliest of the
	// current period start, the day after the old date and the day after the new.
	cutoff, err := service.LeaveCutoffDay(ctx, qtx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal membaca periode poin")
		return
	}
	from := yesterday
	for _, d := range []pgtype.Date{before.AttendanceDataThrough, through} {
		if d.Valid {
			if next := d.Time.AddDate(0, 0, 1); next.Before(from) {
				from = next
			}
		}
	}
	_, periodStart, _ := service.PointPeriod(from, cutoff)
	if !periodStart.After(yesterday) {
		if err := service.ReevaluateRange(ctx, qtx, periodStart, yesterday); err != nil {
			respondError(w, http.StatusInternalServerError, "gagal mengevaluasi ulang kehadiran")
			return
		}
	}

	desc := fmt.Sprintf("Sumber absensi cabang %s: %s → %s", before.Name, before.AttendanceMode, body.Mode)
	if through.Valid {
		desc += ", data lengkap s/d " + through.Time.Format("2006-01-02")
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "UPDATE",
		EntityType:  "branch",
		EntityID:    branchUUID,
		Description: desc,
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan data")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"mode": body.Mode, "data_through": through, "reevaluated_from": periodStart.Format("2006-01-02"),
	})
}
