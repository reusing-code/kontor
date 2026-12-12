package core

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/reusing-code/kontor/backend/internal/middleware"
	"github.com/reusing-code/kontor/backend/internal/pat"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

type resetHarness struct {
	h      *Handler
	s      *Store
	pats   *pat.Store
	user   User
	other  User
	oldJWT string
}

func newResetHarness(t *testing.T) *resetHarness {
	t.Helper()
	h, s := newTestHandler(t)
	r := &resetHarness{
		h:     h,
		s:     s,
		pats:  pat.NewStore(s.e, slog.New(slog.DiscardHandler)),
		user:  createRawUser(t, s, "reset@x.org", "old-password"),
		other: createRawUser(t, s, "other@x.org", "other-password"),
	}
	for _, u := range []User{r.user, r.user, r.other} {
		if _, _, err := r.pats.Create(t.Context(), u.ID.String(), pat.CreateInput{Name: "agent", Scopes: []string{pat.ScopeRead}}); err != nil {
			t.Fatal(err)
		}
	}
	jwt, err := h.issueToken(r.user)
	if err != nil {
		t.Fatal(err)
	}
	r.oldJWT = jwt
	return r
}

func (r *resetHarness) run(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := ResetPassword(t.Context(), r.s, r.pats, args, LinePasswordReader(strings.NewReader(input), &out), &out)
	return out.String(), err
}

func (r *resetHarness) canLogin(t *testing.T, email, password string) bool {
	t.Helper()
	_, ok, err := r.h.authenticate(t.Context(), email, password)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func (r *resetHarness) jwtStatus(t *testing.T, token string) int {
	t.Helper()
	protected := middleware.Auth(testJWTSecret, middleware.WithTokenVersions(r.s))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/settings", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	protected.ServeHTTP(rec, req)
	return rec.Code
}

// patHashOwners counts the pat_hash/ keys per user ID.
func (r *resetHarness) patHashOwners(t *testing.T) map[string]int {
	t.Helper()
	owners := map[string]int{}
	err := r.s.e.View(func(txn *badger.Txn) error {
		return storage.IteratePrefix(txn, []byte("pat_hash/"), func(_, val []byte) error {
			var idx struct {
				UserID string `json:"userId"`
			}
			if err := json.Unmarshal(val, &idx); err != nil {
				return err
			}
			owners[idx.UserID]++
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return owners
}

func TestResetPassword(t *testing.T) {
	r := newResetHarness(t)
	if r.jwtStatus(t, r.oldJWT) != http.StatusOK {
		t.Fatal("JWT before the reset is refused")
	}

	out, err := r.run(t, "new-password\nnew-password\n", "--email", " Reset@X.org")
	if err != nil {
		t.Fatalf("reset: %v (%s)", err, out)
	}
	if strings.Contains(out, "new-password") {
		t.Errorf("output contains the password: %s", out)
	}
	if !r.canLogin(t, "reset@x.org", "new-password") {
		t.Error("new password does not log in")
	}
	if r.canLogin(t, "reset@x.org", "old-password") {
		t.Error("old password still logs in")
	}
	if status := r.jwtStatus(t, r.oldJWT); status != http.StatusUnauthorized {
		t.Errorf("JWT from before the reset = %d", status)
	}
	if got := r.patHashOwners(t); got[r.user.ID.String()] != 2 || got[r.other.ID.String()] != 1 {
		t.Errorf("tokens without --revoke-tokens = %v", got)
	}
	if !r.canLogin(t, "other@x.org", "other-password") {
		t.Error("other user changed")
	}
}

func TestResetPassword_RevokeTokens(t *testing.T) {
	r := newResetHarness(t)
	out, err := r.run(t, "new-password\r\nnew-password", "--email", "reset@x.org", "--revoke-tokens")
	if err != nil {
		t.Fatalf("reset: %v (%s)", err, out)
	}
	if !strings.Contains(out, "Revoked 2 personal access tokens") {
		t.Errorf("output = %s", out)
	}
	if got := r.patHashOwners(t); got[r.user.ID.String()] != 0 || got[r.other.ID.String()] != 1 {
		t.Errorf("pat_hash owners = %v", got)
	}
	if toks, err := r.pats.List(t.Context(), r.user.ID.String()); err != nil || len(toks) != 0 {
		t.Errorf("tokens left = %v, %v", toks, err)
	}
	if !r.canLogin(t, "reset@x.org", "new-password") {
		t.Error("new password does not log in")
	}
}

func TestResetPassword_Failures(t *testing.T) {
	r := newResetHarness(t)
	over := strings.Repeat("x", 73)
	tests := []struct {
		name  string
		input string
		args  []string
	}{
		{"too short", "short12\nshort12\n", []string{"--email", "reset@x.org"}},
		{"over 72 bytes", over + "\n" + over + "\n", []string{"--email", "reset@x.org"}},
		{"mismatch", "new-password\nnew-passwort\n", []string{"--email", "reset@x.org"}},
		{"no input", "", []string{"--email", "reset@x.org"}},
		{"one line", "new-password\n", []string{"--email", "reset@x.org"}},
		{"unknown email", "new-password\nnew-password\n", []string{"--email", "nobody@x.org"}},
		{"no email", "new-password\nnew-password\n", nil},
		{"password flag", "", []string{"--email", "reset@x.org", "--password", "new-password"}},
		{"extra argument", "new-password\nnew-password\n", []string{"--email", "reset@x.org", "new-password"}},
	}
	for _, tt := range tests {
		if _, err := r.run(t, tt.input, tt.args...); err == nil {
			t.Errorf("%s: no error", tt.name)
		}
	}
	if !r.canLogin(t, "reset@x.org", "old-password") {
		t.Error("password changed by a failed reset")
	}
	if r.jwtStatus(t, r.oldJWT) != http.StatusOK {
		t.Error("a failed reset ended the session")
	}
}

func TestResetPassword_LooksUpLikeLogin(t *testing.T) {
	r := newResetHarness(t)
	createRawUser(t, r.s, "A@x.org", "upper-password")
	lower := createRawUser(t, r.s, "a@x.org", "lower-password")
	createRawUser(t, r.s, "B@x.org", "b-password")
	createRawUser(t, r.s, "Name <c@x.org>", "c-password")

	// the normalized address wins a collision
	if _, err := r.run(t, "new-password\nnew-password\n", "--email", "A@x.org"); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.s.GetUserByEmail(t.Context(), "a@x.org"); got.ID != lower.ID {
		t.Fatal("lookup changed")
	}
	if !r.canLogin(t, "a@x.org", "new-password") || !r.canLogin(t, "A@x.org", "upper-password") {
		t.Error("the reset did not hit the account of the normalized address")
	}

	// the exact spelling when no account has the normalized address
	if _, err := r.run(t, "new-password\nnew-password\n", "--email", "B@x.org"); err != nil {
		t.Fatalf("verbatim-only account: %v", err)
	}
	if !r.canLogin(t, "B@x.org", "new-password") {
		t.Error("verbatim-only account not reset")
	}

	// an address that does not parse is unknown
	if _, err := r.run(t, "new-password\nnew-password\n", "--email", "Name <c@x.org>"); err == nil || !strings.Contains(err.Error(), "no user") {
		t.Errorf("unparseable address: %v", err)
	}
}
