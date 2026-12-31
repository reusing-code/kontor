package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/pat"
)

// Routes that delete many records at once or for good need a session; no
// token scope opens them.
func TestDeleteRoutesNeedASession(t *testing.T) {
	a := newTestApp(t)
	userID, jwt := a.register(t, "deletes@example.com")
	_, allTok := a.newPAT(t, userID, nil, pat.ScopeRead, pat.ScopeDrafts, pat.ScopeLinks, pat.ScopeCategorize)

	for _, route := range []struct{ method, path string }{
		{"DELETE", "/api/v1/ledger/transactions/" + uuid.NewString()},
		{"GET", "/api/v1/ledger/imports/" + uuid.NewString() + "/delete-summary"},
		{"DELETE", "/api/v1/ledger/imports/" + uuid.NewString()},
		{"DELETE", "/api/v1/modules/recipes/data"},
	} {
		if status, body := a.request(t, route.method, route.path, allTok, ""); status != http.StatusForbidden || !strings.Contains(body, "insufficient_scope") {
			t.Errorf("%s %s with a token = %d %s", route.method, route.path, status, body)
		}
		if status, body := a.request(t, route.method, route.path, jwt, ""); status != http.StatusNotFound {
			t.Errorf("%s %s with a session = %d %s, want 404", route.method, route.path, status, body)
		}
	}
}
