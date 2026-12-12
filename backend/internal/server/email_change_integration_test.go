package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/reusing-code/kontor/backend/internal/core"
	"github.com/reusing-code/kontor/backend/internal/pat"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

func TestChangeEmail_KeepsSessionsAndNeedsJWT(t *testing.T) {
	a := newTestApp(t)
	userID, jwt := a.register(t, "Old@Example.com")
	a.register(t, "taken@example.com")
	_, allTok := a.newPAT(t, userID, nil, pat.ScopeRead, pat.ScopeDrafts, pat.ScopeLinks, pat.ScopeCategorize)
	store := core.NewStore(a.engine)

	status, body := a.request(t, "PUT", "/api/v1/settings/email", allTok, `{"currentPassword":"password123","newEmail":"pat@example.com"}`)
	if status != http.StatusForbidden || !strings.Contains(body, `"insufficient_scope"`) {
		t.Fatalf("change with a token = %d %s, want 403 insufficient_scope", status, body)
	}

	status, body = a.request(t, "PUT", "/api/v1/settings/email", jwt, `{"currentPassword":"password123","newEmail":"New@Example.com"}`)
	if status != http.StatusOK {
		t.Fatalf("change = %d %s", status, body)
	}
	var user struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	}
	if err := json.Unmarshal([]byte(body), &user); err != nil || user.ID != userID || user.Email != "new@example.com" {
		t.Fatalf("response = %s", body)
	}
	if _, err := store.GetUserByEmail(t.Context(), "old@example.com"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("old address: %v", err)
	}
	if got, err := store.GetUserByEmail(t.Context(), "new@example.com"); err != nil || got.ID.String() != userID {
		t.Errorf("new address = %+v, %v", got, err)
	}
	if status, body := a.request(t, "GET", "/api/v1/settings", jwt, ""); status != http.StatusOK {
		t.Errorf("JWT after the change = %d %s", status, body)
	}

	status, body = a.request(t, "PUT", "/api/v1/settings/email", jwt, `{"currentPassword":"password123","newEmail":"taken@example.com"}`)
	if status != http.StatusConflict || !strings.Contains(body, "email already registered") {
		t.Errorf("taken address = %d %s", status, body)
	}
	status, body = a.request(t, "PUT", "/api/v1/settings/email", jwt, `{"currentPassword":"wrong-password","newEmail":"other@example.com"}`)
	if status != http.StatusBadRequest || !strings.Contains(body, "current password is incorrect") {
		t.Errorf("wrong password = %d %s", status, body)
	}
	if got, _ := store.GetUserByID(t.Context(), userID); got.Email != "new@example.com" {
		t.Errorf("email after the failures = %q", got.Email)
	}

	if status, body := a.request(t, "POST", "/api/v1/auth/login", "", `{"email":"new@example.com","password":"password123"}`); status != http.StatusOK {
		t.Errorf("login with the new address = %d %s", status, body)
	}
	if status, _ := a.request(t, "POST", "/api/v1/auth/login", "", `{"email":"old@example.com","password":"password123"}`); status != http.StatusUnauthorized {
		t.Errorf("login with the old address = %d", status)
	}
}
