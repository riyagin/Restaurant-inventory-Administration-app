package handler

import (
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/service"
)

// Roster — GET /api/hr/attendance/roster?date=YYYY-MM-DD&branch_id=
//
// Every active employee with the day's shift, division and arrival state
// (service.LoadRoster), for the web "Per Shift / Divisi" view: unlike
// GET /api/hr/attendance it lists people who have not punched yet. The date
// defaults to today (WIB); a branch operator is forced onto their branch.
func (h *AttendanceHandler) Roster(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	date := service.TodayWIB()
	if v := strings.TrimSpace(q.Get("date")); v != "" {
		d, err := time.Parse("2006-01-02", v)
		if err != nil {
			respondError(w, http.StatusBadRequest, "format tanggal tidak valid (YYYY-MM-DD)")
			return
		}
		date = d
	}

	var branch pgtype.UUID
	if v := strings.TrimSpace(q.Get("branch_id")); v != "" {
		id, err := parseUUID(v)
		if err != nil {
			respondError(w, http.StatusBadRequest, "branch_id tidak valid")
			return
		}
		branch = pgtype.UUID{Bytes: id, Valid: true}
	}
	if b, ok := scopedBranch(r); ok {
		branch = b
	}

	now := time.Now()
	entries, err := service.LoadRoster(r.Context(), h.pool, branch, date, now)
	if err != nil {
		log.Printf("attendance roster: %v", err)
		respondError(w, http.StatusInternalServerError, "gagal mengambil daftar hadir")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"date":        date.Format("2006-01-02"),
		"server_time": service.InWIB(now).Format(time.RFC3339),
		"employees":   entries,
	})
}
