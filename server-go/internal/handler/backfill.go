package handler

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/middleware"
	"inventory-app/server-go/internal/service"
)

// BackfillHandler serves "Data Historis" (superuser only): recording what
// happened on the days before the attendance system was in use, and fixing a
// month's score when only the final result is known. See service/backfill.go.
type BackfillHandler struct {
	pool    *pgxpool.Pool
	queries *db.Queries
}

func NewBackfillHandler(pool *pgxpool.Pool, queries *db.Queries) *BackfillHandler {
	return &BackfillHandler{pool: pool, queries: queries}
}

// Month — GET /api/hr/backfill?month=YYYY-MM&branch_id=&q=
func (h *BackfillHandler) Month(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	month, err := service.ParseBackfillMonth(q.Get("month"))
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	var f service.BackfillFilter
	if v := strings.TrimSpace(q.Get("branch_id")); v != "" {
		id, err := parseUUID(v)
		if err != nil {
			respondError(w, http.StatusBadRequest, "cabang tidak valid")
			return
		}
		f.BranchID = pgtype.UUID{Bytes: id, Valid: true}
	}
	f.Search = q.Get("q")
	out, err := service.LoadBackfillMonth(r.Context(), h.pool, h.queries, month, f)
	if err != nil {
		log.Printf("backfill month: %v", err)
		respondError(w, http.StatusInternalServerError, "gagal memuat data historis")
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// Preview — POST /api/hr/backfill/preview: the same work as Apply, rolled back.
func (h *BackfillHandler) Preview(w http.ResponseWriter, r *http.Request) { h.run(w, r, false) }

// Apply — POST /api/hr/backfill/apply
func (h *BackfillHandler) Apply(w http.ResponseWriter, r *http.Request) { h.run(w, r, true) }

func (h *BackfillHandler) run(w http.ResponseWriter, r *http.Request, commit bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	var in service.BackfillInput
	if err := parseBody(r, &in); err != nil {
		respondError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	ctx := r.Context()
	uid := middleware.UserIDFromCtx(ctx)
	res, err := service.RunBackfill(ctx, h.pool, in,
		pgtype.UUID{Bytes: uid, Valid: uid != [16]byte{}}, middleware.UsernameFromCtx(ctx), commit)
	if err != nil {
		if errors.Is(err, service.ErrInvalidBackfill) {
			respondError(w, http.StatusBadRequest, err.Error())
			return
		}
		log.Printf("backfill run (commit=%v): %v", commit, err)
		respondError(w, http.StatusInternalServerError, "gagal memproses data historis")
		return
	}
	respondJSON(w, http.StatusOK, res)
}
