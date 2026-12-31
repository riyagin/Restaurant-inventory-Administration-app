package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// ── Hari tutup cabang (migration 107, service/branch_closure.go) ─────────────
//
// Every day is a work day unless the employee is on leave or their branch is
// closed. A closure set here (one branch, or every branch) makes the day
// 'closed' instead of Alpa and free for leave. A day before today is
// re-evaluated with its points period at once; refused once that payroll
// period is no longer open.

type closureDay struct {
	ID         pgtype.UUID `json:"id"`
	BranchID   pgtype.UUID `json:"branch_id"` // null = every branch
	BranchName string      `json:"branch_name"`
	Date       string      `json:"date"`
	Reason     string      `json:"reason"`
	CreatedBy  string      `json:"created_by"`
}

type holidayDay struct {
	ID   pgtype.UUID `json:"id"`
	Date string      `json:"date"`
	Name string      `json:"name"`
}

// ListClosures — GET /api/hr/attendance/closures?from=YYYY-MM-DD&to=YYYY-MM-DD
// The calendar's data: the closures in the window, and the public holidays
// (pay only — a weekday holiday worked doubles that day's uang makan).
func (h *AttendanceHandler) ListClosures(w http.ResponseWriter, r *http.Request) {
	from, err1 := time.Parse("2006-01-02", strings.TrimSpace(r.URL.Query().Get("from")))
	to, err2 := time.Parse("2006-01-02", strings.TrimSpace(r.URL.Query().Get("to")))
	if err1 != nil || err2 != nil || to.Before(from) || to.Sub(from) > 400*24*time.Hour {
		respondError(w, http.StatusBadRequest, "rentang tanggal tidak valid (from, to: YYYY-MM-DD, maks. 400 hari)")
		return
	}
	ctx := r.Context()
	pgFrom, pgTo := pgtype.Date{Time: from, Valid: true}, pgtype.Date{Time: to, Valid: true}
	rows, err := h.queries.ListBranchClosuresInRange(ctx, &db.ListBranchClosuresInRangeParams{FromDate: pgFrom, ToDate: pgTo})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil hari tutup")
		return
	}
	closures := make([]closureDay, 0, len(rows))
	for _, c := range rows {
		closures = append(closures, closureDay{ID: c.ID, BranchID: c.BranchID, BranchName: c.BranchName,
			Date: c.Date.Time.Format("2006-01-02"), Reason: c.Reason, CreatedBy: c.CreatedByName})
	}
	holidays := []holidayDay{}
	hrows, err := h.pool.Query(ctx, `SELECT id, date, name FROM public_holidays WHERE date >= $1 AND date <= $2 ORDER BY date`, pgFrom, pgTo)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil hari libur nasional")
		return
	}
	defer hrows.Close()
	for hrows.Next() {
		var id pgtype.UUID
		var d pgtype.Date
		var name string
		if err := hrows.Scan(&id, &d, &name); err != nil {
			respondError(w, http.StatusInternalServerError, "gagal mengambil hari libur nasional")
			return
		}
		holidays = append(holidays, holidayDay{ID: id, Date: d.Time.Format("2006-01-02"), Name: name})
	}
	if hrows.Err() != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil hari libur nasional")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"closures": closures, "holidays": holidays})
}

// closurePayrollOpen refuses a past day whose payroll period is closed: its
// lines are frozen, so lifting or adding Alpa there would silently disagree.
func closurePayrollOpen(r *http.Request, qtx *db.Queries, date time.Time) (bool, string, error) {
	if !date.Before(service.TodayWIB()) {
		return true, "", nil
	}
	cutoff, err := service.LeaveCutoffDay(r.Context(), qtx)
	if err != nil {
		return false, "", err
	}
	label := service.LeavePeriodOf(date, cutoff)
	closed, err := service.PayrollClosedForPeriod(r.Context(), qtx, label)
	if err != nil {
		return false, "", err
	}
	if closed {
		return false, fmt.Sprintf("periode gaji %s sudah ditutup — hari tutup tidak dapat diubah", label.Format("01/2006")), nil
	}
	return true, "", nil
}

// CreateClosure — POST /api/hr/attendance/closures {date, branch_id|null, reason}
func (h *AttendanceHandler) CreateClosure(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Date     string  `json:"date"`
		BranchID *string `json:"branch_id"`
		Reason   string  `json:"reason"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	date, err := time.Parse("2006-01-02", strings.TrimSpace(body.Date))
	if err != nil {
		respondError(w, http.StatusBadRequest, "tanggal wajib diisi (YYYY-MM-DD)")
		return
	}
	body.Reason = strings.TrimSpace(body.Reason)
	if body.Reason == "" {
		respondError(w, http.StatusBadRequest, "alasan tutup wajib diisi")
		return
	}
	var branchID pgtype.UUID
	if body.BranchID != nil && strings.TrimSpace(*body.BranchID) != "" {
		if branchID, err = uuidOrNull(*body.BranchID); err != nil {
			respondError(w, http.StatusBadRequest, "cabang tidak valid")
			return
		}
	}

	ctx := r.Context()
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	scope := "semua cabang"
	if branchID.Valid {
		b, err := qtx.GetBranchByID(ctx, branchID)
		if err != nil {
			respondError(w, http.StatusBadRequest, "cabang tidak ditemukan")
			return
		}
		scope = "cabang " + b.Name
	}
	existing, err := service.LoadClosuresOnDate(ctx, qtx, date)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memeriksa hari tutup")
		return
	}
	// Every branch closed already covers this one; a branch closure under a
	// company-wide one would only duplicate it.
	if existing.Closed(pgtype.UUID{}) || (branchID.Valid && existing.Closed(branchID)) {
		respondError(w, http.StatusConflict, "hari itu sudah ditandai tutup")
		return
	}
	if ok, msg, err := closurePayrollOpen(r, qtx, date); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memeriksa periode gaji")
		return
	} else if !ok {
		respondError(w, http.StatusConflict, msg)
		return
	}

	c, err := qtx.CreateBranchClosure(ctx, &db.CreateBranchClosureParams{
		BranchID:  branchID,
		Date:      pgtype.Date{Time: date, Valid: true},
		Reason:    body.Reason,
		CreatedBy: pgtype.UUID{Bytes: middleware.UserIDFromCtx(ctx), Valid: middleware.UserIDFromCtx(ctx) != uuid.Nil},
	})
	if err != nil {
		respondError(w, http.StatusConflict, "hari itu sudah ditandai tutup")
		return
	}
	if err := service.ApplyClosureChange(ctx, qtx, date); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengevaluasi ulang kehadiran")
		return
	}
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "CREATE",
		EntityType:  "branch_closure",
		EntityID:    c.ID.Bytes,
		Description: fmt.Sprintf("Menandai %s tutup pada %s: %s%s", scope, body.Date, body.Reason, closureBackdatedTag(date)),
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan data")
		return
	}
	respondJSON(w, http.StatusCreated, c)
}

// DeleteClosure — DELETE /api/hr/attendance/closures/{id}
// The day becomes a normal work day again: on a past day, whoever did not
// punch is Alpa.
func (h *AttendanceHandler) DeleteClosure(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "ID tidak valid")
		return
	}
	ctx := r.Context()
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.queries.WithTx(tx)

	pgID := pgtype.UUID{Bytes: id, Valid: true}
	c, err := qtx.GetBranchClosure(ctx, pgID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondError(w, http.StatusNotFound, "hari tutup tidak ditemukan")
		return
	} else if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengambil hari tutup")
		return
	}
	if ok, msg, err := closurePayrollOpen(r, qtx, c.Date.Time); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memeriksa periode gaji")
		return
	} else if !ok {
		respondError(w, http.StatusConflict, msg)
		return
	}
	if err := qtx.DeleteBranchClosure(ctx, pgID); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menghapus hari tutup")
		return
	}
	if err := service.ApplyClosureChange(ctx, qtx, c.Date.Time); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal mengevaluasi ulang kehadiran")
		return
	}
	scope := "semua cabang"
	if c.BranchID.Valid {
		if b, err := qtx.GetBranchByID(ctx, c.BranchID); err == nil {
			scope = "cabang " + b.Name
		}
	}
	date := c.Date.Time.Format("2006-01-02")
	_ = service.LogActivity(ctx, qtx, service.LogParams{
		UserID:      middleware.UserIDFromCtx(ctx),
		Username:    middleware.UsernameFromCtx(ctx),
		Action:      "DELETE",
		EntityType:  "branch_closure",
		EntityID:    id,
		Description: fmt.Sprintf("Membuka kembali %s pada %s (sebelumnya tutup: %s)%s", scope, date, c.Reason, closureBackdatedTag(c.Date.Time)),
	})
	if err := tx.Commit(ctx); err != nil {
		respondError(w, http.StatusInternalServerError, "gagal menyimpan data")
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"message": "hari tutup dihapus"})
}

// closureBackdatedTag marks a change to a day already past in the activity log.
func closureBackdatedTag(date time.Time) string {
	if date.Before(service.TodayWIB()) {
		return " — MUNDUR TANGGAL"
	}
	return ""
}
