package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"inventory-app/server-go/internal/testutil"
)

// TestRequestsList runs the merged request query against the real database
// with every filter combination the two pages send, and checks the paging
// arithmetic: pages never overlap and add up to the total.
func TestRequestsList(t *testing.T) {
	pool := testutil.OpenDB(t)
	h := NewRequestsHandler(pool)

	get := func(t *testing.T, query string) (rows []requestRow, total int) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.List(rec, httptest.NewRequest(http.MethodGet, "/api/hr/requests?"+query, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", query, rec.Code, rec.Body.String())
		}
		var body struct {
			Data  []requestRow `json:"data"`
			Total int          `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Data, body.Total
	}

	for _, q := range []string{
		"",
		"status=pending&sort=asc",
		"types=leave,overtime,permission&status=approved",
		"types=shift",
		"month=2026-07",
		"q=a",
		"q=100%25_x", // LIKE metacharacters are literal
	} {
		rows, total := get(t, q+"&limit=100")
		if len(rows) > total {
			t.Errorf("%q: %d rows but total %d", q, len(rows), total)
		}
	}

	// Pages: disjoint and complete.
	_, total := get(t, "limit=100")
	t.Logf("%d requests in the database", total)
	seen := map[string]bool{}
	const size = 7
	for page := 1; (page-1)*size < total && page <= 50; page++ {
		rows, _ := get(t, "limit=7&page="+itoa(page))
		for _, r := range rows {
			k := r.Type + r.ID
			if seen[k] {
				t.Fatalf("row %s appears on two pages", k)
			}
			seen[k] = true
		}
	}
	if total <= 50*size && len(seen) != total {
		t.Errorf("paged through %d rows, total says %d", len(seen), total)
	}

	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/hr/requests?types=kasbon", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unknown type: status %d, want 400", rec.Code)
	}
}
