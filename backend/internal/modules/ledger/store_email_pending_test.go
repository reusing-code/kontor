package ledger

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

func newPendingTestAccount(t *testing.T, s *Store, action string) LedgerEmailAccount {
	t.Helper()
	now := time.Now().UTC()
	a := LedgerEmailAccount{ID: uuid.New(), Name: "Mail", IMAPHost: "h", IMAPPort: 993, Username: "u",
		Folder: "Orders", ProcessedAction: action, ProcessedFolder: "Done", CreatedAt: now, UpdatedAt: now}
	if err := s.CreateLedgerEmailAccount(context.Background(), "test-user", a); err != nil {
		t.Fatalf("CreateLedgerEmailAccount: %v", err)
	}
	return a
}

// pendingKeys lists the pending actions of an account of testUserID.
func pendingKeys(t *testing.T, s *Store, account LedgerEmailAccount) []ledgerEmailPendingEntry {
	t.Helper()
	return pendingKeysOf(t, s, testUserID, account)
}

func pendingKeysOf(t *testing.T, s *Store, userID string, account LedgerEmailAccount) []ledgerEmailPendingEntry {
	t.Helper()
	entries, err := s.ListLedgerEmailPending(context.Background(), userID, account.ID)
	if err != nil {
		t.Fatalf("ListLedgerEmailPending: %v", err)
	}
	return entries
}

func scannedOrder(account LedgerEmailAccount, key string) LedgerEmailOrder {
	now := time.Now().UTC()
	return LedgerEmailOrder{ID: uuid.New(), EmailAccountID: account.ID, ImporterID: LedgerEmailImporterLLM, OrderDate: "2026-11-01",
		TotalMinor: 100, Currency: "EUR", EmailMessageID: key, MatchStatus: LedgerEmailOrderStatusUnmatched, CreatedAt: now, UpdatedAt: now}
}

func TestLedgerEmailPending_QueuedWithOrdersAndMarkers(t *testing.T) {
	s := newTestStore(t).Store
	ctx := context.Background()
	account := newPendingTestAccount(t, s, EmailActionMove)
	ref := &emailMailboxRef{UID: 7, UIDValidity: 3}

	if err := s.CreateScannedLedgerEmailOrder(ctx, "test-user", scannedOrder(account, "<order/1@example.org>"), ref); err != nil {
		t.Fatalf("CreateScannedLedgerEmailOrder: %v", err)
	}
	if err := s.MarkLedgerEmailsProcessed(ctx, "test-user", account.ID, EmailSeenNotOrder,
		emailProcessed{Key: "<news@example.org>", Mailbox: &emailMailboxRef{UID: 8, UIDValidity: 3}},
		emailProcessed{Key: "<upload@example.org>"}); err != nil {
		t.Fatalf("MarkLedgerEmailsProcessed: %v", err)
	}
	// markers of messages Kontor could not handle queue nothing
	if err := s.MarkLedgerEmailsSeen(ctx, "test-user", account.ID, EmailSeenUnusable, "<broken@example.org>"); err != nil {
		t.Fatalf("MarkLedgerEmailsSeen: %v", err)
	}
	// an uploaded order has no mailbox message
	if err := s.CreateScannedLedgerEmailOrder(ctx, "test-user", scannedOrder(account, "<order/2@example.org>"), nil); err != nil {
		t.Fatalf("CreateScannedLedgerEmailOrder: %v", err)
	}

	got := pendingKeysOf(t, s, "test-user", account)
	if len(got) != 2 || got[0].Key != "<order/1@example.org>" || got[0].UID != 7 || got[0].UIDValidity != 3 ||
		got[1].Key != "<news@example.org>" || got[1].UID != 8 {
		t.Fatalf("pending = %+v", got)
	}
	for _, key := range []string{"<news@example.org>", "<upload@example.org>", "<broken@example.org>"} {
		if seen, _ := s.HasLedgerEmailSeen(ctx, "test-user", account.ID, key); !seen {
			t.Errorf("%s has no marker", key)
		}
	}
}

func TestLedgerEmailPending_NothingQueuedWhileTheActionIsKeep(t *testing.T) {
	s := newTestStore(t).Store
	ctx := context.Background()
	account := newPendingTestAccount(t, s, "")
	ref := &emailMailboxRef{UID: 1, UIDValidity: 1}
	const key = "<a@example.org>"

	if err := s.CreateScannedLedgerEmailOrder(ctx, "test-user", scannedOrder(account, key), ref); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkLedgerEmailsProcessed(ctx, "test-user", account.ID, EmailSeenNotOrder, emailProcessed{Key: "<b@example.org>", Mailbox: ref}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordLedgerEmailRoutes(ctx, "test-user", account.ID, []emailRouted{{emailProcessed{Key: "<c@example.org>", Mailbox: ref}, emailRouteNone}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideLedgerEmailDraft(ctx, "test-user", account.ID, key, EmailDraftSeenRejected); err != nil {
		t.Fatal(err)
	}
	if got := pendingKeysOf(t, s, "test-user", account); len(got) != 0 {
		t.Errorf("pending = %+v, want none", got)
	}
}

// The action waits until every result of the message is final.
func TestLedgerEmailPending_QueuedOnlyWhenEverySideIsDone(t *testing.T) {
	stores := newTestStore(t)
	s := stores.Store
	ctx := context.Background()
	account := newPendingTestAccount(t, s, EmailActionDelete)
	ref := &emailMailboxRef{UID: 4, UIDValidity: 9}
	pending := func() map[string]uint32 {
		t.Helper()
		got := map[string]uint32{}
		for _, e := range pendingKeysOf(t, s, "test-user", account) {
			got[e.Key] = e.UID
		}
		return got
	}
	route := func(key, r string) {
		t.Helper()
		if err := s.RecordLedgerEmailRoutes(ctx, "test-user", account.ID, []emailRouted{{emailProcessed{Key: key, Mailbox: ref}, r}}); err != nil {
			t.Fatal(err)
		}
	}
	closeEntry := func(key string) {
		t.Helper()
		if err := s.CloseLedgerEmailSides(ctx, "test-user", account.ID, emailProcessed{Key: key, Mailbox: ref}, emailSides{Entry: true}); err != nil {
			t.Fatal(err)
		}
	}

	// none: done at once
	route("<none@example.org>", emailRouteNone)
	// both: the order alone is not enough, the entry side closes it
	route("<both@example.org>", emailRouteBoth)
	if err := s.CreateScannedLedgerEmailOrder(ctx, "test-user", scannedOrder(account, "<both@example.org>"), ref); err != nil {
		t.Fatal(err)
	}
	if _, queued := pending()["<both@example.org>"]; queued {
		t.Fatal("queued while the entry side is open")
	}
	closeEntry("<both@example.org>")
	// entry with a draft: the pending draft holds the action until its decision
	route("<entry@example.org>", emailRouteEntry)
	if err := s.putLedgerEmailDraftMessage(t.Context(), "test-user", account.ID, "<entry@example.org>",
		ledgerEmailDraftMessage{MessageID: "<entry@example.org>", emailMailboxRef: emailMailboxRef{UID: 5, UIDValidity: 9}}); err != nil {
		t.Fatal(err)
	}
	closeEntry("<entry@example.org>")
	if _, queued := pending()["<entry@example.org>"]; queued {
		t.Fatal("queued while its draft is pending")
	}
	if res, err := s.AcceptLedgerEmailDraft(ctx, "test-user", account.ID, "<entry@example.org>", EmailLinkContract, stores.addContract(t, "test-user").String()); err != nil || !res.Linked {
		t.Fatalf("accept = %+v, %v", res, err)
	}
	// a draft of the former drafts folder from before positions were kept,
	// whose message the scan found in the folder (its entry side masked): the
	// action finds it by its Message-ID
	if err := s.putLedgerEmailDraftMessage(t.Context(), "test-user", account.ID, "<old@example.org>", ledgerEmailDraftMessage{MessageID: "<old@example.org>"}); err != nil {
		t.Fatal(err)
	}
	route("<old@example.org>", emailRouteNone)
	if _, queued := pending()["<old@example.org>"]; queued {
		t.Fatal("queued while its draft is pending")
	}
	if err := s.DecideLedgerEmailDraft(ctx, "test-user", account.ID, "<old@example.org>", EmailDraftSeenRejected); err != nil {
		t.Fatal(err)
	}
	// an uploaded message is in no mailbox
	route("<upload@example.org>", emailRouteEntry)
	if err := s.putLedgerEmailDraftMessage(t.Context(), "test-user", account.ID, "<upload@example.org>", ledgerEmailDraftMessage{Upload: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideLedgerEmailDraft(ctx, "test-user", account.ID, "<upload@example.org>", EmailDraftSeenRejected); err != nil {
		t.Fatal(err)
	}
	// a draft of the former drafts folder whose message the order scan has
	// not seen: its order side decides later
	if err := s.DecideLedgerEmailDraft(ctx, "test-user", account.ID, "<legacy@example.org>", EmailDraftSeenRejected); err != nil {
		t.Fatal(err)
	}

	got := pending()
	want := map[string]uint32{"<none@example.org>": 4, "<both@example.org>": 4, "<entry@example.org>": 5, "<old@example.org>": 0}
	if len(got) != len(want) {
		t.Fatalf("pending = %v, want %v", got, want)
	}
	for key, uid := range want {
		if u, ok := got[key]; !ok || u != uid {
			t.Errorf("%s: uid = %d (%v), want %d", key, u, ok, uid)
		}
	}
}

func TestLedgerEmailPending_FailureCountClearAndAccountDeletion(t *testing.T) {
	s := newTestStore(t).Store
	ctx := context.Background()
	account := newPendingTestAccount(t, s, EmailActionMove)
	ref := &emailMailboxRef{UID: 1, UIDValidity: 1}
	mark := func(keys ...string) {
		t.Helper()
		for _, key := range keys {
			if err := s.MarkLedgerEmailsProcessed(ctx, "test-user", account.ID, EmailSeenNotOrder, emailProcessed{Key: key, Mailbox: ref}); err != nil {
				t.Fatal(err)
			}
		}
	}
	mark("<a@example.org>", "<b@example.org>")

	for want := 1; want <= 2; want++ {
		if got, err := s.RecordLedgerEmailPendingFailure(ctx, "test-user", account.ID, "<a@example.org>"); err != nil || got != want {
			t.Fatalf("failure count = %d, %v; want %d", got, err, want)
		}
	}
	if got, err := s.RecordLedgerEmailPendingFailure(ctx, "test-user", account.ID, "<gone@example.org>"); err != nil || got != 0 {
		t.Fatalf("failure of an unknown record = %d, %v; want 0 and no new record", got, err)
	}
	if err := s.DeleteLedgerEmailPending(ctx, "test-user", account.ID, "<a@example.org>"); err != nil {
		t.Fatal(err)
	}
	if got := pendingKeysOf(t, s, "test-user", account); len(got) != 1 || got[0].Key != "<b@example.org>" || got[0].Attempts != 0 {
		t.Fatalf("pending = %+v", got)
	}
	if n, err := s.ClearLedgerEmailPending(ctx, "test-user", account.ID); err != nil || n != 1 {
		t.Fatalf("ClearLedgerEmailPending = %d, %v", n, err)
	}

	mark("<c@example.org>")
	if err := s.RecordLedgerEmailRoutes(ctx, "test-user", account.ID, []emailRouted{{emailProcessed{Key: "<open@example.org>", Mailbox: ref}, emailRouteBoth}}); err != nil {
		t.Fatal(err)
	}
	other := newPendingTestAccount(t, s, EmailActionMove)
	if err := s.MarkLedgerEmailsProcessed(ctx, "test-user", other.ID, EmailSeenNotOrder, emailProcessed{Key: "<c@example.org>", Mailbox: ref}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLedgerEmailAccount(ctx, "test-user", account.ID); err != nil {
		t.Fatal(err)
	}
	if got := pendingKeysOf(t, s, "test-user", account); len(got) != 0 {
		t.Errorf("pending actions survived the account: %+v", got)
	}
	if _, found, err := s.GetLedgerEmailRoute(ctx, "test-user", account.ID, "<open@example.org>"); err != nil || found {
		t.Errorf("route survived the account: %v, %v", found, err)
	}
	if got := pendingKeysOf(t, s, "test-user", other); len(got) != 1 {
		t.Errorf("another account lost its pending actions: %+v", got)
	}
}

// A scan can outlive its account; nothing it still wants to store may stay.
func TestScanWritesAfterTheAccountWasDeletedLeaveNothing(t *testing.T) {
	s := newTestStore(t).Store
	ctx := context.Background()
	account := newPendingTestAccount(t, s, EmailActionMove)
	if err := s.DeleteLedgerEmailAccount(ctx, "test-user", account.ID); err != nil {
		t.Fatal(err)
	}
	const key = "<late@example.org>"
	message := emailProcessed{Key: key, Mailbox: &emailMailboxRef{UID: 1, UIDValidity: 1}}
	now := time.Now().UTC()
	for name, write := range map[string]func() error{
		"processed": func() error {
			return s.MarkLedgerEmailsProcessed(ctx, "test-user", account.ID, EmailSeenNotOrder, message)
		},
		"seen": func() error { return s.MarkLedgerEmailsSeen(ctx, "test-user", account.ID, EmailSeenTooLarge, key) },
		"routes": func() error {
			return s.RecordLedgerEmailRoutes(ctx, "test-user", account.ID, []emailRouted{{message, emailRouteBoth}})
		},
		"rejection": func() error {
			_, err := s.RecordLedgerEmailRejection(ctx, "test-user", account.ID, key)
			return err
		},
		"extraction failure": func() error {
			_, err := s.RecordLedgerEmailExtractionFailure(ctx, "test-user", account.ID, key)
			return err
		},
		"order": func() error {
			return s.CreateScannedLedgerEmailOrder(ctx, "test-user", LedgerEmailOrder{ID: uuid.New(), EmailAccountID: account.ID, EmailMessageID: key, TotalMinor: 100, Currency: "EUR", CreatedAt: now, UpdatedAt: now}, nil)
		},
		"draft message": func() error {
			return s.putLedgerEmailDraftMessage(ctx, "test-user", account.ID, key, ledgerEmailDraftMessage{Subject: "Late"})
		},
		"draft marker": func() error {
			return s.MarkLedgerEmailDraftSeen(ctx, "test-user", account.ID, EmailSeenUnreadable, key)
		},
	} {
		if err := write(); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("%s = %v, want ErrNotFound", name, err)
		}
	}
	if err := s.CloseLedgerEmailSides(ctx, "test-user", account.ID, message, emailSides{Entry: true}); err != nil {
		t.Errorf("closing sides = %v", err)
	}
	if left := allKeysWith(t, s, ""); len(left) != 0 {
		t.Errorf("left: %q", left)
	}
}

// allKeysWith lists the keys of all users that contain sub.
func allKeysWith(t *testing.T, s *Store, sub string) []string {
	t.Helper()
	var keys []string
	if err := s.e.View(func(txn *badger.Txn) error {
		return storage.IteratePrefix(txn, []byte("u/"), func(key, _ []byte) error {
			if strings.Contains(string(key), sub) {
				keys = append(keys, string(key))
			}
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	return keys
}
