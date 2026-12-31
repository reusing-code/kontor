package ledger

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

// newGivenUpTest has one processed message whose move the server refused
// until Kontor gave up.
func newGivenUpTest(t *testing.T) *emailScanTest {
	t.Helper()
	e := newEmailScanTest(t, plainMail("news", "Newsletter"))
	e.routeBySubject(map[string]string{"Newsletter": emailRouteNone})
	e.setAction(t, EmailActionMove)
	e.imap.setRefuse("UID MOVE", true)
	for range maxEmailActionAttempts {
		e.scan(t)
	}
	return e
}

func (e *emailScanTest) request(t *testing.T, method, path string) (int, ledgerEmailAccountView) {
	t.Helper()
	h, _ := newTestHandler(t)
	h.store, h.ledgerEmail = e.store, e.svc
	rec := httptest.NewRecorder()
	newMux(h).ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/ledger/email-accounts"+path, nil))
	var view ledgerEmailAccountView
	if path == "" {
		var list []ledgerEmailAccountView
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
			t.Fatalf("list = %s, %v", rec.Body.String(), err)
		}
		return rec.Code, list[0]
	}
	if rec.Code < 300 {
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
	}
	return rec.Code, view
}

func (e *emailScanTest) assertGivenUp(t *testing.T, want int) {
	t.Helper()
	for _, path := range []string{"", "/" + e.account.ID.String()} {
		if code, view := e.request(t, http.MethodGet, path); code != http.StatusOK || view.ID != e.account.ID || view.MailboxActionsGivenUp != want {
			t.Errorf("GET %q = %d, given up %d; want %d", path, code, view.MailboxActionsGivenUp, want)
		}
	}
}

func TestMailboxActionsRetry_MovesTheGivenUpMessage(t *testing.T) {
	e := newGivenUpTest(t)
	e.assertGivenUp(t, 1)

	// a draft decision of another message does not touch it
	connections := len(e.imap.sent("LOGIN"))
	e.svc.actions.Kick(testUserID, e.account.ID)
	e.waitForActions()
	if got := len(e.imap.sent("LOGIN")); got != connections {
		t.Error("the mailbox was opened for given-up actions only")
	}

	e.imap.setRefuse("UID MOVE", false)
	code, view := e.request(t, http.MethodPost, "/"+e.account.ID.String()+"/mailbox-actions/retry")
	if code != http.StatusAccepted || view.MailboxActionsGivenUp != 0 {
		t.Fatalf("retry = %d, %+v", code, view)
	}
	e.waitForActions()
	assertFolder(t, e.imap, "Orders", 0)
	assertFolder(t, e.imap, "Done", 1)
	e.assertGivenUp(t, 0)
	if n := keysWith(t, e.stores, "/idx/epend/"); n != 0 {
		t.Errorf("%d record(s) left", n)
	}
}

func TestMailboxActionsRetry_StartsWithAllAttemptsAgain(t *testing.T) {
	e := newGivenUpTest(t)
	if code, _ := e.request(t, http.MethodPost, "/"+e.account.ID.String()+"/mailbox-actions/retry"); code != http.StatusAccepted {
		t.Fatalf("retry = %d", code)
	}
	e.waitForActions()
	if got := e.pendingActions(t); len(got) != 1 || got[0].Attempts != 1 {
		t.Fatalf("pending = %+v, want one failed attempt", got)
	}
	for range maxEmailActionAttempts - 1 {
		e.assertGivenUp(t, 0)
		e.scan(t)
	}
	e.assertGivenUp(t, 1)
}

func TestMailboxActionsRetry_UnknownAccountIsNotFound(t *testing.T) {
	e := newEmailScanTest(t)
	if code, _ := e.request(t, http.MethodPost, "/"+uuid.NewString()+"/mailbox-actions/retry"); code != http.StatusNotFound {
		t.Errorf("unknown account = %d", code)
	}
	if code, _ := e.request(t, http.MethodPost, "/nope/mailbox-actions/retry"); code != http.StatusBadRequest {
		t.Errorf("invalid ID = %d", code)
	}
}

func TestMailboxActionsGivenUp_AreDroppedWithTheActionAndTheAccount(t *testing.T) {
	t.Run("keep", func(t *testing.T) {
		e := newGivenUpTest(t)
		e.setAction(t, EmailActionKeep)
		e.assertGivenUp(t, 0)
		if n := keysWith(t, e.stores, "/idx/epend/"); n != 0 {
			t.Errorf("%d record(s) left", n)
		}
	})
	t.Run("another target keeps them", func(t *testing.T) {
		e := newGivenUpTest(t)
		e.setAction(t, EmailActionDelete)
		e.assertGivenUp(t, 1)
	})
	t.Run("account", func(t *testing.T) {
		e := newGivenUpTest(t)
		if err := e.store.DeleteLedgerEmailAccount(context.Background(), testUserID, e.account.ID); err != nil {
			t.Fatal(err)
		}
		if n := keysWith(t, e.stores, "/idx/epend/"); n != 0 {
			t.Errorf("%d record(s) left", n)
		}
	})
}

// A new final result of the message queues its action afresh.
func TestMailboxActionsGivenUp_RequeueStartsOver(t *testing.T) {
	e := newGivenUpTest(t)
	msg := emailProcessed{Key: "<news@example.org>", Mailbox: &emailMailboxRef{UID: 7, UIDValidity: 2}}
	if err := e.store.CloseLedgerEmailSides(context.Background(), testUserID, e.account.ID, msg, emailSides{Entry: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.pendingActions(t); len(got) != 1 || got[0].Attempts != 0 || got[0].UID != 7 {
		t.Errorf("pending = %+v", got)
	}
	e.assertGivenUp(t, 0)
}
