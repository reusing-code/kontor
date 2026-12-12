package ledger

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/cryptoutil"
	"github.com/reusing-code/kontor/backend/internal/llm/llmtest"
	"github.com/reusing-code/kontor/backend/internal/module"
)

// securityAccount is an account of the fake server in the given mode.
func securityAccount(server *fakeIMAP, security EmailSecurity) LedgerEmailAccount {
	host, port := server.host()
	return LedgerEmailAccount{ID: uuid.New(), Name: "M", IMAPHost: host, IMAPPort: port, Security: security, Username: "u", Folder: "Orders"}
}

func securityService(t *testing.T, tlsConfig *tls.Config) *EmailService {
	t.Helper()
	svc := NewEmailService(newTestStore(t).Store, llmtest.New(), nil, nil)
	svc.tlsConfig = tlsConfig
	return svc
}

func (f *fakeIMAP) loginCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.logins)
}

func TestSTARTTLS_UpgradesBeforeLogin(t *testing.T) {
	for _, greetingCaps := range []bool{false, true} {
		t.Run(map[bool]string{false: "CAPABILITY command", true: "greeting capabilities"}[greetingCaps], func(t *testing.T) {
			server, clientTLS := newFakeIMAPTLS(t)
			server.configure(func(f *fakeIMAP) { f.greetingCaps = greetingCaps })
			if err := securityService(t, clientTLS).TestConnection(securityAccount(server, EmailSecurityStartTLS), "pw"); err != nil {
				t.Fatalf("TestConnection: %v", err)
			}
			server.mu.Lock()
			defer server.mu.Unlock()
			if !slices.Equal(server.loginsTLS, []bool{true}) {
				t.Errorf("logins over TLS = %v, want exactly one, over TLS", server.loginsTLS)
			}
			want := []string{"CAPABILITY", "STARTTLS", "CAPABILITY", "SELECT"}
			if greetingCaps {
				want = want[1:]
			}
			if got := server.commands[:min(len(want), len(server.commands))]; !slices.EqualFunc(got, want, strings.HasPrefix) {
				t.Errorf("commands = %q, want them to start with %q", server.commands, want)
			}
		})
	}
}

func TestSTARTTLS_RefusesWithoutUpgrade(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*fakeIMAP)
		want  error
	}{
		{"not offered", func(f *fakeIMAP) { f.preAuthCaps = "IMAP4rev1" }, ErrIMAPStartTLSUnavailable},
		{"refused with NO", func(f *fakeIMAP) { f.refuse["STARTTLS"] = true }, ErrIMAPStartTLSUnavailable},
		{"line injected with the OK", func(f *fakeIMAP) { f.afterSTARTTLS = "* OK [CAPABILITY IMAP4rev1 AUTH=PLAIN]\r\n" }, errIMAPSTARTTLSInjected},
		{"PREAUTH greeting", func(f *fakeIMAP) { f.preAuth = true }, errIMAPPreAuth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, clientTLS := newFakeIMAPTLS(t)
			server.configure(tt.setup)
			err := securityService(t, clientTLS).TestConnection(securityAccount(server, EmailSecurityStartTLS), "pw")
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if n := server.loginCount(); n != 0 {
				t.Errorf("%d LOGIN commands reached the server", n)
			}
		})
	}
}

func TestSTARTTLS_RejectsAnUntrustedCertificate(t *testing.T) {
	server, _ := newFakeIMAPTLS(t)
	if err := securityService(t, nil).TestConnection(securityAccount(server, EmailSecurityStartTLS), "pw"); err == nil {
		t.Fatal("connected with a certificate no root signed")
	}
	if n := server.loginCount(); n != 0 {
		t.Errorf("%d LOGIN commands reached the server", n)
	}
}

func TestLoginDisabled_RefusesLogin(t *testing.T) {
	for _, greetingCaps := range []bool{false, true} {
		server := newFakeIMAP(t)
		server.configure(func(f *fakeIMAP) { f.preAuthCaps, f.greetingCaps = "IMAP4rev1 LOGINDISABLED", greetingCaps })
		svc := securityService(t, nil)
		account := securityAccount(server, EmailSecurityNone)
		if err := svc.TestConnection(account, "pw"); !errors.Is(err, ErrIMAPLoginDisabled) {
			t.Errorf("TestConnection: err = %v, want ErrIMAPLoginDisabled", err)
		}
		if _, err := svc.ListFolders(account, "pw"); !errors.Is(err, ErrIMAPLoginDisabled) {
			t.Errorf("ListFolders: err = %v, want ErrIMAPLoginDisabled", err)
		}
		if n := server.loginCount(); n != 0 {
			t.Errorf("greeting capabilities %v: %d LOGIN commands reached the server", greetingCaps, n)
		}
	}
}

// securityRoutes answers the test and folders routes for an account of the
// fake server in the given mode.
func securityRoutes(t *testing.T, server *fakeIMAP, security EmailSecurity, clientTLS *tls.Config) (test, folders *httptest.ResponseRecorder) {
	t.Helper()
	h, s := newTestHandler(t)
	key := []byte("0123456789abcdef0123456789abcdef")
	h.encryptionKey = key
	h.ledgerEmail.tlsConfig = clientTLS
	encrypted, err := cryptoutil.EncryptString("pw", key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	account := securityAccount(server, security)
	account.EncryptedPassword, account.ScanSince, account.CreatedAt, account.UpdatedAt = encrypted, "2026-01-01", now, now
	if err := s.CreateLedgerEmailAccount(context.Background(), testUserID, account); err != nil {
		t.Fatal(err)
	}
	mux := newMux(h)
	test = httptest.NewRecorder()
	mux.ServeHTTP(test, httptest.NewRequest(http.MethodPost, "/api/v1/ledger/email-accounts/"+account.ID.String()+"/test", nil))
	folders = httptest.NewRecorder()
	mux.ServeHTTP(folders, httptest.NewRequest(http.MethodPost, "/api/v1/ledger/email-accounts/folders", jsonBody(map[string]any{
		"imapHost": account.IMAPHost, "imapPort": account.IMAPPort, "username": "u", "password": "pw", "security": security,
	})))
	return test, folders
}

func TestSecurityErrors_HaveFixedCodes(t *testing.T) {
	loginDisabled := newFakeIMAP(t)
	loginDisabled.configure(func(f *fakeIMAP) { f.preAuthCaps = "IMAP4rev1 LOGINDISABLED " + leakMarker })
	noSTARTTLS, clientTLS := newFakeIMAPTLS(t)
	noSTARTTLS.configure(func(f *fakeIMAP) { f.preAuthCaps = "IMAP4rev1 " + leakMarker })
	refusedSTARTTLS, refusedTLS := newFakeIMAPTLS(t)
	refusedSTARTTLS.setRefuse("STARTTLS", true)

	for _, tt := range []struct {
		name      string
		server    *fakeIMAP
		security  EmailSecurity
		clientTLS *tls.Config
		code      string
	}{
		{"none with LOGINDISABLED", loginDisabled, EmailSecurityNone, nil, "imap_login_disabled"},
		{"starttls not offered", noSTARTTLS, EmailSecurityStartTLS, clientTLS, "imap_starttls_unavailable"},
		{"starttls refused", refusedSTARTTLS, EmailSecurityStartTLS, refusedTLS, "imap_starttls_unavailable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			test, folders := securityRoutes(t, tt.server, tt.security, tt.clientTLS)
			for route, rec := range map[string]*httptest.ResponseRecorder{"test": test, "folders": folders} {
				if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"code":"`+tt.code+`"`) {
					t.Errorf("%s route: status = %d, body: %s", route, rec.Code, rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), leakMarker) {
					t.Errorf("%s route: body %s carries the server's text", route, rec.Body.String())
				}
			}
			if n := tt.server.loginCount(); n != 0 {
				t.Errorf("%d LOGIN commands reached the server", n)
			}
		})
	}
}

func TestSecurityErrors_ScanStatusShowsTheFixedText(t *testing.T) {
	server := newFakeIMAP(t)
	server.configure(func(f *fakeIMAP) { f.preAuthCaps = "IMAP4rev1 LOGINDISABLED" })
	x := newScanJobTest(t, server, llmtest.New())
	x.start(t)
	if st := x.waitFinished(t); st.State != EmailScanStateFailed || st.Error != imapFailureText {
		t.Fatalf("status = %+v", st)
	}
	status, _ := scanOutcome("F", LedgerEmailScanResult{}, imapError(ErrIMAPStartTLSUnavailable), false)
	if strings.Contains(status, "starttls") {
		t.Errorf("scheduler status = %q", status)
	}
}

func TestCapabilities_RefreshedAfterLogin(t *testing.T) {
	for _, greetingCaps := range []bool{false, true} {
		server := newFakeIMAP(t)
		server.addFolder("Archive")
		server.configure(func(f *fakeIMAP) {
			f.preAuthCaps, f.capabilities, f.greetingCaps = "IMAP4rev1", "IMAP4rev1 UIDPLUS MOVE", greetingCaps
			f.messages[1] = []byte("Message-ID: <a@b>\r\n\r\nbody")
		})
		host, port := server.host()
		client, err := newIMAPClient(host, port, EmailSecurityNone, nil)
		if err != nil {
			t.Fatal(err)
		}
		if caps, err := client.Capabilities(); err != nil || caps["MOVE"] {
			t.Fatalf("capabilities before login = %v, %v", caps, err)
		}
		if err := client.Login("u", "pw"); err != nil {
			t.Fatal(err)
		}
		if err := client.SelectFolder("INBOX"); err != nil {
			t.Fatal(err)
		}
		if err := client.Move(1, "Archive"); err != nil {
			t.Fatalf("Move: %v", err)
		}
		client.Close()
		if moves, copies := server.sent("UID MOVE"), server.sent("UID COPY"); len(moves) != 1 || len(copies) != 0 {
			t.Errorf("greeting capabilities %v: UID MOVE %q, UID COPY %q", greetingCaps, moves, copies)
		}
	}
}

func TestNewIMAPClient_RefusesAnUnknownMode(t *testing.T) {
	server := newFakeIMAP(t)
	host, port := server.host()
	if _, err := newIMAPClient(host, port, "ssl", nil); !errors.Is(err, errEmailSecurityInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateIMAPConnection_SecurityAndPort(t *testing.T) {
	for _, tt := range []struct {
		security EmailSecurity
		port     int
		wantMode EmailSecurity
		wantPort int
	}{
		{"", 0, EmailSecurityTLS, 993},
		{EmailSecurityTLS, 0, EmailSecurityTLS, 993},
		{EmailSecurityStartTLS, 0, EmailSecurityStartTLS, 143},
		{EmailSecurityNone, 0, EmailSecurityNone, 143},
		{EmailSecurityStartTLS, 587, EmailSecurityStartTLS, 587},
		{" starttls ", 0, EmailSecurityStartTLS, 143},
	} {
		security, port := tt.security, tt.port
		if err := validateIMAPConnection("h", &port, &security, "u", "p"); err != nil || security != tt.wantMode || port != tt.wantPort {
			t.Errorf("%q port %d: err = %v, mode %q, port %d", tt.security, tt.port, err, security, port)
		}
	}
	for _, bad := range []EmailSecurity{"ssl", "TLS", "plain", "true"} {
		security, port := bad, 0
		if err := validateIMAPConnection("h", &port, &security, "u", "p"); err == nil {
			t.Errorf("mode %q accepted", bad)
		}
	}
}

func TestEmailAccountStore_Security(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	for legacy, want := range map[string]EmailSecurity{`"useTls":true`: EmailSecurityTLS, `"useTls":false`: EmailSecurityNone} {
		id := uuid.New()
		raw := `{"id":"` + id.String() + `","name":"M","imapHost":"h","imapPort":993,"username":"u","encryptedPassword":"x",` + legacy + `,"folder":"INBOX","scanSince":"2026-01-01"}`
		if err := s.e.Update(func(txn *badger.Txn) error { return txn.Set(ledEmailAccKey("u1", id), []byte(raw)) }); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetLedgerEmailAccount(ctx, "u1", id)
		if err != nil || got.Security != want {
			t.Errorf("%s: security = %q, err = %v, want %q", legacy, got.Security, err, want)
		}
		// a write keeps the mode and drops the legacy flag
		if _, err := s.ModifyLedgerEmailAccount(ctx, "u1", id, func(a *LedgerEmailAccount) { a.Name = "N" }); err != nil {
			t.Fatal(err)
		}
		var stored map[string]any
		if err := s.e.View(func(txn *badger.Txn) error {
			item, err := txn.Get(ledEmailAccKey("u1", id))
			if err != nil {
				return err
			}
			return item.Value(func(v []byte) error { return json.Unmarshal(v, &stored) })
		}); err != nil {
			t.Fatal(err)
		}
		if _, ok := stored["useTls"]; ok || stored["security"] != string(want) {
			t.Errorf("%s: stored after a write = %v", legacy, stored)
		}
	}
	listed, err := s.ListLedgerEmailAccounts(ctx, "u1")
	if err != nil || len(listed) != 2 || listed[0].Security == "" || listed[1].Security == "" {
		t.Errorf("listed = %+v, %v", listed, err)
	}
	// an account without a mode is stored as TLS
	account := LedgerEmailAccount{ID: uuid.New(), Name: "M", IMAPHost: "h", IMAPPort: 993, Username: "u"}
	if err := s.CreateLedgerEmailAccount(ctx, "u2", account); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetLedgerEmailAccount(ctx, "u2", account.ID); got.Security != EmailSecurityTLS {
		t.Errorf("security of an account stored without one = %q", got.Security)
	}
}

func TestEmailAccountExport_Security(t *testing.T) {
	src := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, security := range []EmailSecurity{EmailSecurityTLS, EmailSecurityStartTLS, EmailSecurityNone} {
		if err := src.CreateLedgerEmailAccount(ctx, "u1", LedgerEmailAccount{ID: uuid.New(), Name: string(security), IMAPHost: "h", IMAPPort: 993,
			Username: "u", Security: security, Folder: "INBOX", ScanSince: "2026-01-01", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := (&Module{store: src.Store}).ExportSection(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "useTls") {
		t.Errorf("export writes useTls: %s", data)
	}
	dst := newTestStore(t)
	if err := (&Module{store: dst.Store}).ImportSection(ctx, "u2", data, module.NewImportResult()); err != nil {
		t.Fatalf("ImportSection: %v", err)
	}
	imported, err := dst.ListLedgerEmailAccounts(ctx, "u2")
	if err != nil || len(imported) != 3 {
		t.Fatalf("imported = %+v, %v", imported, err)
	}
	for _, a := range imported {
		if string(a.Security) != a.Name {
			t.Errorf("account %q imported with security %q", a.Name, a.Security)
		}
	}
}

func TestEmailAccountImport_LegacyAndUnknownSecurity(t *testing.T) {
	section := func(accounts ...string) []byte {
		return []byte(`{"schemaVersion":0,"accounts":[{"id":"` + uuid.NewString() + `","name":"Main","bank":"DKB","currency":"EUR"}],"categories":[],"imports":[],"transactions":[],` +
			`"emailAccounts":[` + strings.Join(accounts, ",") + `],"emailOrders":[]}`)
	}
	account := func(name, fields string) string {
		return `{"id":"` + uuid.NewString() + `","name":"` + name + `","imapHost":"h","imapPort":993,"username":"u","folder":"INBOX",` + fields + `}`
	}
	ctx := context.Background()
	dst := newTestStore(t)
	if err := (&Module{store: dst.Store}).ImportSection(ctx, "u1", section(
		account("tls", `"useTls":true`), account("none", `"useTls":false`), account("starttls", `"security":"starttls","useTls":false`),
	), module.NewImportResult()); err != nil {
		t.Fatalf("ImportSection: %v", err)
	}
	imported, _ := dst.ListLedgerEmailAccounts(ctx, "u1")
	if len(imported) != 3 {
		t.Fatalf("imported = %+v", imported)
	}
	for _, a := range imported {
		if string(a.Security) != a.Name {
			t.Errorf("account %q imported with security %q", a.Name, a.Security)
		}
	}

	err := (&Module{store: dst.Store}).ImportSection(ctx, "u2", section(account("ok", `"useTls":true`), account("bad", `"security":"ssl"`)), module.NewImportResult())
	if !errors.Is(err, module.ErrInvalidSection) {
		t.Fatalf("err = %v, want ErrInvalidSection", err)
	}
	if accounts, _ := dst.ListLedgerAccounts(ctx, "u2"); len(accounts) != 0 {
		t.Errorf("ledger accounts were imported: %+v", accounts)
	}
	if emailAccounts, _ := dst.ListLedgerEmailAccounts(ctx, "u2"); len(emailAccounts) != 0 {
		t.Errorf("email accounts were imported: %+v", emailAccounts)
	}
}

func TestEmailAccountHandlers_Security(t *testing.T) {
	h, s := newTestHandlerWithEmailKey(t)
	mux := newMux(h)
	send := func(method, path string, body map[string]any) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, jsonBody(body)))
		return rec
	}
	create := map[string]any{"name": "M", "imapHost": "imap.example.com", "imapPort": 0, "username": "u", "password": "pw", "folder": "INBOX", "scanSince": "2026-01-01"}

	rec := send(http.MethodPost, "/api/v1/ledger/email-accounts", create)
	created := decodeJSON[LedgerEmailAccount](t, rec)
	if rec.Code != http.StatusCreated || created.Security != EmailSecurityTLS || created.IMAPPort != 993 {
		t.Fatalf("create without security: %d %+v", rec.Code, created)
	}
	if strings.Contains(rec.Body.String(), "useTls") {
		t.Errorf("view carries useTls: %s", rec.Body.String())
	}
	withMode := func(body map[string]any, security any) map[string]any {
		out := map[string]any{"security": security}
		for k, v := range body {
			out[k] = v
		}
		return out
	}
	if rec := send(http.MethodPost, "/api/v1/ledger/email-accounts", withMode(create, "starttls")); rec.Code != http.StatusCreated ||
		decodeJSON[LedgerEmailAccount](t, rec).IMAPPort != 143 {
		t.Errorf("create with starttls: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(http.MethodPost, "/api/v1/ledger/email-accounts", map[string]any{"useTls": true, "name": "M"}); rec.Code != http.StatusBadRequest {
		t.Errorf("create with useTls: %d %s", rec.Code, rec.Body.String())
	}
	for _, req := range []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodPost, "/api/v1/ledger/email-accounts", create},
		{http.MethodPut, "/api/v1/ledger/email-accounts/" + created.ID.String(), create},
		{http.MethodPost, "/api/v1/ledger/email-accounts/folders", map[string]any{"imapHost": "h", "username": "u", "password": "pw"}},
	} {
		if rec := send(req.method, req.path, withMode(req.body, "ssl")); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "security") {
			t.Errorf("%s %s with an unknown security: %d %s", req.method, req.path, rec.Code, rec.Body.String())
		}
	}

	attempt := time.Now().UTC().Add(-time.Hour)
	if _, err := s.ModifyLedgerEmailAccount(context.Background(), testUserID, created.ID, func(a *LedgerEmailAccount) { a.LastScanAttemptAt = &attempt }); err != nil {
		t.Fatal(err)
	}
	update := withMode(create, nil)
	delete(update, "security")
	delete(update, "password")
	update["imapPort"] = 993
	if rec := send(http.MethodPut, "/api/v1/ledger/email-accounts/"+created.ID.String(), update); rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := s.GetLedgerEmailAccount(context.Background(), testUserID, created.ID); got.LastScanAttemptAt == nil || got.Security != EmailSecurityTLS {
		t.Errorf("an update without security changed it or cleared the attempt: %+v", got)
	}
	update["security"] = "none"
	if rec := send(http.MethodPut, "/api/v1/ledger/email-accounts/"+created.ID.String(), update); rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := s.GetLedgerEmailAccount(context.Background(), testUserID, created.ID); got.LastScanAttemptAt != nil || got.Security != EmailSecurityNone {
		t.Errorf("changing security to none: %+v", got)
	}
}
