package ledger

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/llm/llmtest"
	"github.com/reusing-code/kontor/backend/internal/modules/contracts"
	"github.com/reusing-code/kontor/backend/internal/modules/purchases"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
)

func (s *testStores) addPurchase(t *testing.T, userID string) uuid.UUID {
	t.Helper()
	now := time.Now().UTC()
	id := uuid.New()
	if err := s.CreatePurchase(context.Background(), userID, purchases.Purchase{ID: id, CategoryID: uuid.New(), ItemName: "Laptop", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (s *testStores) addContract(t *testing.T, userID string) uuid.UUID {
	t.Helper()
	now := time.Now().UTC()
	id := uuid.New()
	if err := s.CreateContract(context.Background(), userID, contracts.Contract{
		ID: id, CategoryID: uuid.New(), Name: "Music", BillingInterval: contracts.BillingMonthly, StartDate: "2026-11-01", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *emailScanTest) createPurchase(t *testing.T) uuid.UUID {
	t.Helper()
	return e.stores.addPurchase(t, testUserID)
}

func (e *emailScanTest) createContract(t *testing.T) uuid.UUID {
	t.Helper()
	return e.stores.addContract(t, testUserID)
}

func (e *emailScanTest) transaction(t *testing.T, accountID uuid.UUID, amountMinor int64) uuid.UUID {
	t.Helper()
	id := uuid.New()
	commitTransactions(t, e.stores, accountID, LedgerTransaction{
		ID: id, AccountID: accountID, BookingDate: "2026-11-03", AmountMinor: amountMinor, Currency: "EUR", CounterpartyName: "Acme GmbH",
	})
	return id
}

func (e *emailScanTest) references(t *testing.T, txnID uuid.UUID) []LedgerTransactionReference {
	t.Helper()
	txn, err := e.store.GetLedgerTransaction(context.Background(), testUserID, txnID)
	if err != nil {
		t.Fatal(err)
	}
	return txn.References
}

func (e *emailScanTest) purchaseLinks(t *testing.T, id uuid.UUID) []uuid.UUID {
	t.Helper()
	p, err := e.stores.GetPurchase(context.Background(), testUserID, id)
	if err != nil {
		t.Fatal(err)
	}
	return p.LinkedTransactionIDs
}

func TestEmailLinking_AcceptLinksTheEntityToTheOrdersTransactions(t *testing.T) {
	env := newEmailScanTest(t, plainMail("laptop", "Laptop"))
	accountID := addAccount(t, env.stores, "Card")
	txnID := env.transaction(t, accountID, -129900)
	env.orderFor("Laptop", 129900)
	env.pushClassification(llmtest.JSON(purchaseClassification()))
	if res := env.scan(t); res.OrdersLinked != 1 || res.DraftsCreated != 1 {
		t.Fatalf("scan = %+v", res)
	}

	purchaseID := env.createPurchase(t)
	if warnings := env.accept(t, env.pendingByID(t)["laptop"], drafts.TargetPurchase, purchaseID.String()); len(warnings) != 0 {
		t.Fatalf("warnings = %q", warnings)
	}
	want := LedgerTransactionReference{Type: EmailLinkPurchase, TargetID: purchaseID}
	if refs := env.references(t, txnID); !slices.Contains(refs, want) {
		t.Errorf("transaction references = %+v, want the purchase", refs)
	}
	if links := env.purchaseLinks(t, purchaseID); !slices.Equal(links, []uuid.UUID{txnID}) {
		t.Errorf("purchase links = %v, want the transaction", links)
	}
}

func TestEmailLinking_OrderLinkedLaterLinksTheEntityThen(t *testing.T) {
	env := newEmailScanTest(t, plainMail("bill", "Rechnung Abo"))
	env.orderFor("Rechnung", 1799)
	env.pushClassification(llmtest.JSON(contractClassification()))
	if res := env.scan(t); res.OrdersNew != 1 || res.OrdersLinked != 0 || res.DraftsCreated != 1 {
		t.Fatalf("scan = %+v", res)
	}
	contractID := env.createContract(t)
	if warnings := env.accept(t, env.pendingByID(t)["bill"], drafts.TargetContract, contractID.String()); len(warnings) != 0 {
		t.Fatalf("warnings = %q", warnings)
	}

	accountID := addAccount(t, env.stores, "Giro")
	first := env.transaction(t, accountID, -1799)
	second := env.transaction(t, accountID, -1799)
	order := env.orders(t)[0]
	ctx := context.Background()
	want := LedgerTransactionReference{Type: EmailLinkContract, TargetID: contractID}

	if _, err := env.store.LinkLedgerEmailOrder(ctx, testUserID, order.ID, LedgerEmailOrderLinkInput{TransactionIDs: []uuid.UUID{first}}); err != nil {
		t.Fatal(err)
	}
	if refs := env.references(t, first); !slices.Contains(refs, want) {
		t.Fatalf("references after the manual link = %+v", refs)
	}
	contract, err := env.stores.GetContract(ctx, testUserID, contractID)
	if err != nil || !slices.Equal(contract.LinkedTransactionIDs, []uuid.UUID{first}) {
		t.Fatalf("contract links = %v, %v", contract.LinkedTransactionIDs, err)
	}

	// relinking and rejecting only ever add
	if _, err := env.store.LinkLedgerEmailOrder(ctx, testUserID, order.ID, LedgerEmailOrderLinkInput{TransactionIDs: []uuid.UUID{second}}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.RejectLedgerEmailOrder(ctx, testUserID, order.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{first, second} {
		if refs := env.references(t, id); !slices.Contains(refs, want) {
			t.Errorf("transaction %s lost or lacks the contract: %+v", id, refs)
		}
	}
}

func TestEmailLinking_OrderLinkedLaterSkipsDeletedEntities(t *testing.T) {
	env := newEmailScanTest(t, plainMail("laptop", "Laptop"))
	env.orderFor("Laptop", 129900)
	env.pushClassification(llmtest.JSON(purchaseClassification()))
	env.scan(t)
	purchaseID := env.createPurchase(t)
	env.accept(t, env.pendingByID(t)["laptop"], drafts.TargetPurchase, purchaseID.String())
	if err := env.stores.DeletePurchase(context.Background(), testUserID, purchaseID); err != nil {
		t.Fatal(err)
	}
	txnID := env.transaction(t, addAccount(t, env.stores, "Card"), -129900)
	if _, err := env.store.LinkLedgerEmailOrder(context.Background(), testUserID, env.orders(t)[0].ID, LedgerEmailOrderLinkInput{TransactionIDs: []uuid.UUID{txnID}}); err != nil {
		t.Fatalf("link with a deleted entity: %v", err)
	}
	if refs := env.references(t, txnID); len(refs) != 0 {
		t.Errorf("references = %+v", refs)
	}
}

func TestEmailLinking_MissingTransactionOrEntityIsAWarning(t *testing.T) {
	env := newEmailScanTest(t, plainMail("laptop", "Laptop"))
	accountID := addAccount(t, env.stores, "Card")
	txnID := env.transaction(t, accountID, -129900)
	env.orderFor("Laptop", 129900)
	env.pushClassification(llmtest.JSON(purchaseClassification()))
	env.scan(t)
	ctx := context.Background()

	// the order still names a transaction that is gone
	order := env.orders(t)[0]
	order.LinkedTransactionIDs = []uuid.UUID{txnID, uuid.New()}
	order.MatchStatus = LedgerEmailOrderStatusMatched
	if err := env.store.e.Update(func(txn *badger.Txn) error { return storeLedgerEmailOrder(txn, testUserID, order) }); err != nil {
		t.Fatal(err)
	}
	purchaseID := env.createPurchase(t)
	warnings := env.accept(t, env.pendingByID(t)["laptop"], drafts.TargetPurchase, purchaseID.String())
	if len(warnings) != 1 || !strings.Contains(warnings[0], "1 transaction(s) of the email's order no longer exist") {
		t.Fatalf("warnings = %q", warnings)
	}
	if refs := env.references(t, txnID); !slices.Contains(refs, LedgerTransactionReference{Type: EmailLinkPurchase, TargetID: purchaseID}) {
		t.Errorf("the remaining transaction was not linked: %+v", refs)
	}

	// an entity that does not exist (a draft accepted with an unchecked ID)
	// gets no email link: nothing would ever delete it
	const key = "<laptop@example.org>"
	if err := env.store.putLedgerEmailDraftMessage(t.Context(), testUserID, env.account.ID, key, ledgerEmailDraftMessage{MessageID: key}); err != nil {
		t.Fatal(err)
	}
	missing := uuid.NewString()
	res, err := env.store.AcceptLedgerEmailDraft(ctx, testUserID, env.account.ID, key, EmailLinkContract, missing)
	if err != nil || !res.EntityMissing || res.Linked || res.MissingTransactions != 0 {
		t.Fatalf("accept of a missing entity = %+v, %v", res, err)
	}
	if links, err := env.store.ListLedgerEmailLinks(ctx, testUserID, EmailLinkContract, missing); err != nil || len(links) != 0 {
		t.Errorf("links of the missing entity = %+v, %v", links, err)
	}
	if seen, _ := env.store.HasLedgerEmailDraftSeen(ctx, testUserID, env.account.ID, key); !seen {
		t.Error("the decided message has no marker")
	}
}

func TestEmailLinking_IndexIsPerMessageAndDeletedWithTheAccount(t *testing.T) {
	env := newEmailScanTest(t)
	ctx := context.Background()
	const key = "<a/b@example.org>"
	other := key + "/" + EmailLinkContract + "/" + uuid.NewString()
	for _, k := range []string{key, other} {
		if err := env.store.putLedgerEmailDraftMessage(t.Context(), testUserID, env.account.ID, k, ledgerEmailDraftMessage{MessageID: k}); err != nil {
			t.Fatal(err)
		}
	}
	entityID := env.createPurchase(t).String()
	if _, err := env.store.AcceptLedgerEmailDraft(ctx, testUserID, env.account.ID, key, EmailLinkPurchase, entityID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.AcceptLedgerEmailDraft(ctx, testUserID, env.account.ID, other, EmailLinkContract, env.createContract(t).String()); err != nil {
		t.Fatal(err)
	}
	var got []ledgerEmailLinkedEntity
	if err := env.store.e.View(func(txn *badger.Txn) error {
		var err error
		got, err = emailLinkedEntities(txn, testUserID, env.account.ID, key)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (ledgerEmailLinkedEntity{EntityType: EmailLinkPurchase, EntityID: entityID}) {
		t.Fatalf("entities of %s = %+v", key, got)
	}

	if err := env.store.DeleteLedgerEmailAccount(ctx, testUserID, env.account.ID); err != nil {
		t.Fatal(err)
	}
	if err := env.store.e.View(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.IteratorOptions{Prefix: idxLedEmailLinkMsgAccountPrefix(testUserID, env.account.ID)})
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			t.Errorf("left over: %s", it.Item().Key())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The order is the message's, whatever account scanned it: an entity created
// from the same Message-ID in another account is linked too.
func TestEmailLinking_OrderLinkedLaterFindsEntitiesOfEveryAccount(t *testing.T) {
	env := newEmailScanTest(t, plainMail("laptop", "Laptop"))
	env.orderFor("Laptop", 129900)
	env.route = func(routeLine) string { return emailRouteOrder }
	env.scan(t)
	ctx := context.Background()

	now := time.Now().UTC()
	second := LedgerEmailAccount{ID: uuid.New(), Name: "Second", IMAPHost: "h", IMAPPort: 993, Username: "u", Folder: "Kontor", CreatedAt: now, UpdatedAt: now}
	if err := env.store.CreateLedgerEmailAccount(ctx, testUserID, second); err != nil {
		t.Fatal(err)
	}
	const key = "<laptop@example.org>"
	purchaseID := env.createPurchase(t)
	if err := env.store.putLedgerEmailDraftMessage(t.Context(), testUserID, second.ID, key, ledgerEmailDraftMessage{MessageID: key}); err != nil {
		t.Fatal(err)
	}
	if res, err := env.store.AcceptLedgerEmailDraft(ctx, testUserID, second.ID, key, EmailLinkPurchase, purchaseID.String()); err != nil || !res.Linked {
		t.Fatalf("accept = %+v, %v", res, err)
	}

	txnID := env.transaction(t, addAccount(t, env.stores, "Card"), -129900)
	if _, err := env.store.LinkLedgerEmailOrder(ctx, testUserID, env.orders(t)[0].ID, LedgerEmailOrderLinkInput{TransactionIDs: []uuid.UUID{txnID}}); err != nil {
		t.Fatal(err)
	}
	if refs := env.references(t, txnID); !slices.Contains(refs, LedgerTransactionReference{Type: EmailLinkPurchase, TargetID: purchaseID}) {
		t.Errorf("references = %+v, want the purchase of the other account", refs)
	}
}

// conflictingTarget writes the transaction from another badger transaction
// the first time a link is added, so the linking transaction conflicts.
type conflictingTarget struct {
	link.Target
	store *Store
	txnID uuid.UUID
	calls *int
}

func (c conflictingTarget) AddLink(txn *badger.Txn, userID string, targetID, transactionID uuid.UUID) error {
	*c.calls++
	if *c.calls == 1 {
		if err := c.store.e.Update(func(other *badger.Txn) error {
			t, err := loadLedgerTransaction(other, userID, c.txnID)
			if err != nil {
				return err
			}
			t.Note = "edited meanwhile"
			return storeLedgerTransaction(other, userID, t)
		}); err != nil {
			return err
		}
	}
	return c.Target.AddLink(txn, userID, targetID, transactionID)
}

func TestEmailLinking_ConflictDuringTheAutoLinkIsRetried(t *testing.T) {
	env := newEmailScanTest(t, plainMail("laptop", "Laptop"))
	env.orderFor("Laptop", 129900)
	env.route = func(routeLine) string { return emailRouteOrder }
	ctx := context.Background()
	const key = "<laptop@example.org>"
	purchaseID := env.createPurchase(t)
	if err := env.store.putLedgerEmailDraftMessage(t.Context(), testUserID, env.account.ID, key, ledgerEmailDraftMessage{MessageID: key}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.AcceptLedgerEmailDraft(ctx, testUserID, env.account.ID, key, EmailLinkPurchase, purchaseID.String()); err != nil {
		t.Fatal(err)
	}
	txnID := env.transaction(t, addAccount(t, env.stores, "Card"), -129900)
	inner, err := env.store.links.Target(link.RefPurchase)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	env.store.links.RegisterTarget(link.RefPurchase, conflictingTarget{Target: inner, store: env.store, txnID: txnID, calls: &calls})

	res := env.scan(t)
	if res.OrdersNew != 1 || res.OrdersLinked != 1 || !res.Complete() {
		t.Fatalf("scan = %+v", res)
	}
	if calls < 2 {
		t.Fatalf("AddLink calls = %d, want a retry after the conflict", calls)
	}
	txn, err := env.store.GetLedgerTransaction(ctx, testUserID, txnID)
	if err != nil || txn.Note != "edited meanwhile" || len(txn.EmailOrderIDs) != 1 ||
		!slices.Contains(txn.References, LedgerTransactionReference{Type: EmailLinkPurchase, TargetID: purchaseID}) {
		t.Errorf("transaction = %+v, %v", txn, err)
	}
	if links := env.purchaseLinks(t, purchaseID); !slices.Equal(links, []uuid.UUID{txnID}) {
		t.Errorf("purchase links = %v", links)
	}
}
