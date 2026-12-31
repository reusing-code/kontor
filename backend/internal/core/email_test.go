package core

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/config"
	"github.com/reusing-code/kontor/backend/internal/middleware"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
	"golang.org/x/crypto/bcrypt"
)

func TestNormalizeEmail(t *testing.T) {
	long := strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 58) + ".org"
	if len(long) != 255 {
		t.Fatalf("test address has %d bytes", len(long))
	}
	maxLen := long[:len(long)-4] + ".de"
	if len(maxLen) != 254 {
		t.Fatalf("test address has %d bytes", len(maxLen))
	}
	tests := []struct {
		in   string
		want string
	}{
		{"foo@example.com", "foo@example.com"},
		{"Foo@Example.COM", "foo@example.com"},
		{"  foo@example.com \t", "foo@example.com"},
		{"first.last+tag@sub.example.org", "first.last+tag@sub.example.org"},
		{maxLen, maxLen},
		{"Name <a@x.org>", ""},
		{"<a@x.org>", ""},
		{"a@x.org (comment)", ""},
		{"a@x.org, b@x.org", ""},
		{`"a b"@x.org`, ""},
		{"example.com", ""},
		{"foo", ""},
		{"@x.org", ""},
		{"a@", ""},
		{"a\r\n@x.org", ""},
		{"a@x.org\r\nBcc: b@x.org", ""},
		{"a@x\n.org", ""},
		{long, ""},
		{"", ""},
		{"   ", ""},
	}
	for _, tt := range tests {
		got, err := normalizeEmail(tt.in)
		if tt.want == "" {
			if err == nil {
				t.Errorf("normalizeEmail(%q) = %q, want an error", tt.in, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("normalizeEmail(%q) = %q, %v, want %q", tt.in, got, err, tt.want)
		}
	}
}

func postAuth(t *testing.T, mux http.Handler, path, email, password string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", path, jsonBody(map[string]string{"email": email, "password": password})))
	return rec
}

func TestRegisterAndLogin_NormalizeEmail(t *testing.T) {
	h, s := newTestHandler(t)
	h.SetRegistration(config.RegistrationOpen)
	mux := newAuthMux(h)

	rec := postAuth(t, mux, "/api/v1/auth/register", "Foo@Example.com", "password123")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body)
	}
	if got := decodeJSON[authResponse](t, rec).User.Email; got != "foo@example.com" {
		t.Errorf("registered email = %q", got)
	}
	if _, err := s.GetUserByEmail(t.Context(), "Foo@Example.com"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("verbatim key exists: %v", err)
	}

	if rec := postAuth(t, mux, "/api/v1/auth/login", " foo@example.com", "password123"); rec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rec.Code, rec.Body)
	}
	if rec := postAuth(t, mux, "/api/v1/auth/login", "FOO@example.com", "wrong-password"); rec.Code != http.StatusUnauthorized {
		t.Errorf("login with a wrong password = %d", rec.Code)
	}
	if rec := postAuth(t, mux, "/api/v1/auth/register", "foo@example.com", "password123"); rec.Code != http.StatusConflict {
		t.Errorf("second register = %d %s", rec.Code, rec.Body)
	}
}

func TestRegister_InvalidEmail(t *testing.T) {
	h, s := newTestHandler(t)
	mux := newAuthMux(h)
	for _, email := range []string{"Name <a@x.org>", "no-at-sign", "a@x.org\r\nBcc: b@x.org"} {
		rec := postAuth(t, mux, "/api/v1/auth/register", email, "password123")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid email") {
			t.Errorf("register %q = %d %s", email, rec.Code, rec.Body)
		}
	}
	if has, _ := s.HasUsers(t.Context()); has {
		t.Error("a user was created")
	}
}

func TestLogin_UnparseableEmailIsUnauthorized(t *testing.T) {
	h, s := newTestHandler(t)
	// even an old account stored under exactly this string is not looked up
	createRawUser(t, s, "Name <a@x.org>", "password123")
	mux := newAuthMux(h)
	if rec := postAuth(t, mux, "/api/v1/auth/login", "Name <a@x.org>", "password123"); rec.Code != http.StatusUnauthorized {
		t.Errorf("login = %d %s", rec.Code, rec.Body)
	}
	if keys := loginEmailKeys("Name <a@x.org>"); len(keys) != 0 {
		t.Errorf("loginEmailKeys = %q, want none", keys)
	}
}

func TestLoginEmailKeys(t *testing.T) {
	for in, want := range map[string][]string{
		"a@x.org":     {"a@x.org"},
		"A@x.org":     {"a@x.org", "A@x.org"},
		" a@x.org ":   {"a@x.org", " a@x.org "},
		"not-an-addr": nil,
	} {
		if got := loginEmailKeys(in); !slices.Equal(got, want) {
			t.Errorf("loginEmailKeys(%q) = %q, want %q", in, got, want)
		}
	}
}

// createRawUser stores a user with the address as given, like the code
// before normalization did.
func createRawUser(t *testing.T, s *Store, email, password string) User {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	u := User{ID: uuid.New(), Email: email, PasswordHash: string(hash), CreatedAt: time.Now().UTC()}
	if err := s.CreateUser(t.Context(), u); err != nil {
		t.Fatalf("creating user %q: %v", email, err)
	}
	return u
}

// dumpUsers returns every usr/ and usr_email/ key with its value.
func dumpUsers(t *testing.T, s *Store) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := s.e.View(func(txn *badger.Txn) error {
		for _, prefix := range []string{"usr/", "usr_email/"} {
			if err := storage.IteratePrefix(txn, []byte(prefix), func(key, val []byte) error {
				out[string(key)] = string(val)
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func emailKeyOwner(t *testing.T, s *Store, email string) (uuid.UUID, error) {
	t.Helper()
	var owner uuid.UUID
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		owner, err = emailOwner(txn, email)
		return err
	})
	return owner, err
}

func TestNormalizeEmailKeys_MovesVerbatimKey(t *testing.T) {
	s := newTestStore(t)
	u := createRawUser(t, s, "A@x.org", "password123")
	same := createRawUser(t, s, "b@x.org", "password123")

	if err := s.Migrate(t.Context(), slog.New(slog.DiscardHandler), link.NewRegistry()); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetUserByEmail(t.Context(), "a@x.org")
	if err != nil || got.ID != u.ID || got.Email != "a@x.org" {
		t.Fatalf("normalized lookup = %+v, %v", got, err)
	}
	if _, err := s.GetUserByEmail(t.Context(), "A@x.org"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("old key still there: %v", err)
	}
	if got, _ := s.GetUserByID(t.Context(), same.ID.String()); got.Email != "b@x.org" {
		t.Errorf("untouched user email = %q", got.Email)
	}

	var version uint64
	if err := s.e.View(func(txn *badger.Txn) error {
		item, err := txn.Get([]byte("_meta/schema/core"))
		if err != nil {
			return err
		}
		return item.Value(func(val []byte) error {
			if len(val) != 8 {
				return fmt.Errorf("version has %d bytes", len(val))
			}
			version = binary.BigEndian.Uint64(val)
			return nil
		})
	}); err != nil || version != 2 {
		t.Fatalf("_meta/schema/core = %d, %v", version, err)
	}
}

func TestNormalizeEmailKeys_KeyAlreadyOwnedBySameUser(t *testing.T) {
	s := newTestStore(t)
	u := createRawUser(t, s, "A@x.org", "password123")
	if err := s.e.Update(func(txn *badger.Txn) error {
		return txn.Set(usrEmailKey("a@x.org"), []byte(u.ID.String()))
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(t.Context(), slog.New(slog.DiscardHandler), link.NewRegistry()); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"usr_email/a@x.org": u.ID.String()}
	for k, v := range dumpUsers(t, s) {
		if strings.HasPrefix(k, "usr_email/") && want[k] != v {
			t.Errorf("unexpected key %s = %s", k, v)
		}
	}
	if got, _ := s.GetUserByID(t.Context(), u.ID.String()); got.Email != "a@x.org" {
		t.Errorf("email = %q", got.Email)
	}
}

func TestNormalizeEmailKeys_CollisionKeepsBothAccounts(t *testing.T) {
	h, s := newTestHandler(t)
	upper := createRawUser(t, s, "A@x.org", "upper-password")
	lower := createRawUser(t, s, "a@x.org", "lower-password")
	broken := createRawUser(t, s, "Name <c@x.org>", "broken-password")

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	if err := s.Migrate(t.Context(), logger, link.NewRegistry()); err != nil {
		t.Fatal(err)
	}

	if owner, err := emailKeyOwner(t, s, "A@x.org"); err != nil || owner != upper.ID {
		t.Errorf("A@x.org owner = %s, %v", owner, err)
	}
	if owner, err := emailKeyOwner(t, s, "a@x.org"); err != nil || owner != lower.ID {
		t.Errorf("a@x.org owner = %s, %v", owner, err)
	}
	if got, _ := s.GetUserByID(t.Context(), upper.ID.String()); got.Email != "A@x.org" {
		t.Errorf("colliding user email = %q", got.Email)
	}

	mux := newAuthMux(h)
	for _, c := range []struct {
		email, password string
		status          int
	}{
		{"A@x.org", "upper-password", http.StatusOK},
		{"a@x.org", "lower-password", http.StatusOK},
		{"Name <c@x.org>", "broken-password", http.StatusUnauthorized},
	} {
		if rec := postAuth(t, mux, "/api/v1/auth/login", c.email, c.password); rec.Code != c.status {
			t.Errorf("login %q = %d %s, want %d", c.email, rec.Code, rec.Body, c.status)
		}
	}
	if owner, err := emailKeyOwner(t, s, "Name <c@x.org>"); err != nil || owner != broken.ID {
		t.Errorf("unparseable account key owner = %s, %v", owner, err)
	}
	if rec := postAuth(t, mux, "/api/v1/auth/login", "A@X.org", "upper-password"); rec.Code != http.StatusUnauthorized {
		t.Errorf("login with another spelling of the colliding account = %d", rec.Code)
	}

	out := logs.String()
	if strings.Contains(out, "x.org") || strings.Contains(out, "@") {
		t.Errorf("log contains an address: %s", out)
	}
	for _, id := range []uuid.UUID{upper.ID, lower.ID, broken.ID} {
		if !strings.Contains(out, id.String()) {
			t.Errorf("log does not name user %s: %s", id, out)
		}
	}
}

func TestNormalizeEmailKeys_SecondRunChangesNothing(t *testing.T) {
	s := newTestStore(t)
	createRawUser(t, s, "A@x.org", "password123")
	createRawUser(t, s, "B@x.org", "password123")
	createRawUser(t, s, "b@x.org", "password123")
	logger := slog.New(slog.DiscardHandler)

	if err := s.Migrate(t.Context(), logger, link.NewRegistry()); err != nil {
		t.Fatal(err)
	}
	after := dumpUsers(t, s)
	if err := s.Migrate(t.Context(), logger, link.NewRegistry()); err != nil {
		t.Fatal(err)
	}
	// also without the version key
	if err := s.normalizeEmailKeys(t.Context(), logger); err != nil {
		t.Fatal(err)
	}
	again := dumpUsers(t, s)
	if len(again) != len(after) {
		t.Fatalf("keys changed: %v -> %v", after, again)
	}
	for k, v := range after {
		if again[k] != v {
			t.Errorf("%s changed: %s -> %s", k, v, again[k])
		}
	}
}

func newEmailMux(h *Handler, userID string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/settings/email", h.ChangeEmail)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(middleware.SetUserID(r.Context(), userID)))
	})
}

func putEmail(t *testing.T, mux http.Handler, currentPassword, newEmail string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	body := jsonBody(map[string]string{"currentPassword": currentPassword, "newEmail": newEmail})
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/settings/email", body))
	return rec
}

func TestChangeEmail(t *testing.T) {
	h, s := newTestHandler(t)
	u := createRawUser(t, s, "old@x.org", "password123")
	other := createRawUser(t, s, "other@x.org", "password123")
	mux := newEmailMux(h, u.ID.String())

	rec := putEmail(t, mux, "password123", " New@X.org ")
	if rec.Code != http.StatusOK {
		t.Fatalf("change = %d %s", rec.Code, rec.Body)
	}
	if got := decodeJSON[User](t, rec); got.ID != u.ID || got.Email != "new@x.org" {
		t.Errorf("response = %+v", got)
	}
	if _, err := s.GetUserByEmail(t.Context(), "old@x.org"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("old address: %v", err)
	}
	got, err := s.GetUserByEmail(t.Context(), "new@x.org")
	if err != nil || got.ID != u.ID || got.Email != "new@x.org" || got.TokenVersion != u.TokenVersion {
		t.Errorf("new address = %+v, %v", got, err)
	}

	before := dumpUsers(t, s)
	for name, c := range map[string]struct {
		password, email string
		status          int
		text            string
	}{
		"taken":          {"password123", "Other@x.org", http.StatusConflict, "email already registered"},
		"wrong password": {"wrong-password", "fresh@x.org", http.StatusBadRequest, "current password is incorrect"},
		"invalid":        {"password123", "Name <fresh@x.org>", http.StatusBadRequest, "invalid email"},
		"missing":        {"", "fresh@x.org", http.StatusBadRequest, "required"},
	} {
		rec := putEmail(t, mux, c.password, c.email)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.text) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	after := dumpUsers(t, s)
	if len(after) != len(before) {
		t.Errorf("keys changed: %v -> %v", before, after)
	}
	for k, v := range before {
		if after[k] != v {
			t.Errorf("%s changed", k)
		}
	}
	if owner, _ := emailKeyOwner(t, s, "other@x.org"); owner != other.ID {
		t.Errorf("other@x.org owner = %s", owner)
	}

	if rec := putEmail(t, mux, "password123", "new@x.org"); rec.Code != http.StatusOK {
		t.Errorf("change to the own address = %d %s", rec.Code, rec.Body)
	}
}

func TestChangeEmail_RaceForOneAddress(t *testing.T) {
	s := newTestStore(t)
	a := createRawUser(t, s, "a@x.org", "password123")
	b := createRawUser(t, s, "b@x.org", "password123")

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, u := range []User{a, b} {
		wg.Go(func() { _, errs[i] = s.ChangeEmail(t.Context(), u.ID.String(), "both@x.org") })
	}
	wg.Wait()

	won := 0
	for i, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrEmailTaken):
			t.Errorf("user %d: %v", i, err)
		}
	}
	if won != 1 {
		t.Fatalf("winners = %d, errors %v", won, errs)
	}
	owner, _ := emailKeyOwner(t, s, "both@x.org")
	winner, _ := s.GetUserByID(t.Context(), owner.String())
	if winner.Email != "both@x.org" {
		t.Errorf("winner email = %q", winner.Email)
	}
}

func TestUpdateUserFn_ParallelPasswordAndEmailChange(t *testing.T) {
	s := newTestStore(t)
	u := createRawUser(t, s, "start@x.org", "password123")
	id := u.ID.String()

	for i := range 25 {
		hash := fmt.Sprintf("hash-%d", i)
		email := fmt.Sprintf("user%d@x.org", i)
		var wg sync.WaitGroup
		var pwErr, emailErr error
		wg.Go(func() {
			_, pwErr = s.UpdateUserFn(t.Context(), id, func(u *User) error {
				u.PasswordHash = hash
				u.TokenVersion++
				return nil
			})
		})
		wg.Go(func() { _, emailErr = s.ChangeEmail(t.Context(), id, email) })
		wg.Wait()
		if pwErr != nil || emailErr != nil {
			t.Fatalf("round %d: %v, %v", i, pwErr, emailErr)
		}

		got, err := s.GetUserByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.PasswordHash != hash || got.Email != email || got.TokenVersion != i+1 {
			t.Fatalf("round %d: user = %+v", i, got)
		}
		emails := 0
		for k, v := range dumpUsers(t, s) {
			if strings.HasPrefix(k, "usr_email/") {
				emails++
				if k != "usr_email/"+email || v != id {
					t.Fatalf("round %d: index %s = %s, email %s", i, k, v, email)
				}
			}
		}
		if emails != 1 {
			t.Fatalf("round %d: %d email keys", i, emails)
		}
	}
}

func TestUpdateUserFn_RefusesEmailChange(t *testing.T) {
	s := newTestStore(t)
	u := createRawUser(t, s, "a@x.org", "password123")
	_, err := s.UpdateUserFn(t.Context(), u.ID.String(), func(u *User) error {
		u.Email = "b@x.org"
		return nil
	})
	if !errors.Is(err, errUserIdentityChanged) {
		t.Fatalf("err = %v", err)
	}
	if got, _ := s.GetUserByID(t.Context(), u.ID.String()); got.Email != "a@x.org" {
		t.Errorf("email = %q", got.Email)
	}
	if _, err := s.UpdateUserFn(t.Context(), uuid.NewString(), func(*User) error { return nil }); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("unknown user: %v", err)
	}
}
