package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Data Historis rewrites history: only the superuser passes, not even admin
// or manager.
func TestRequireSuperuser(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := RequireSuperuser(ok)
	for role, want := range map[string]int{
		RoleSuperuser: http.StatusOK, RoleAdmin: http.StatusForbidden, RoleManager: http.StatusForbidden,
		RoleStaff: http.StatusForbidden, RoleHR: http.StatusForbidden, RoleBranchOperator: http.StatusForbidden,
		RoleStoreManager: http.StatusForbidden, "": http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/hr/backfill", nil)
		req = req.WithContext(context.WithValue(req.Context(), userClaimsKey, &Claims{Role: role}))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != want {
			t.Errorf("role %q: got %d, want %d", role, rr.Code, want)
		}
	}
}
