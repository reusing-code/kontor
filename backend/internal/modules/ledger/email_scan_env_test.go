package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/cryptoutil"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/extraction"
	"github.com/reusing-code/kontor/backend/internal/llm"
	"github.com/reusing-code/kontor/backend/internal/llm/llmtest"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

const (
	draftTestContractCat = "22222222-2222-2222-2222-222222222222"
	draftTestPurchaseCat = "33333333-3333-3333-3333-333333333333"
)

func plainMail(id, subject string) string {
	return fmt.Sprintf("Message-ID: <%s@example.org>\nFrom: Sender <s@example.org>\nSubject: %s\nDate: Mon, 02 Nov 2026 10:00:00 +0000\n\nBody of %s\n", id, subject, id)
}

// routerShim answers every routing request with one route for every listed
// message and passes all other requests on, so tests of the order side see
// only their own calls.
type routerShim struct {
	next  llm.Extractor
	route string
}

func routeAll(next llm.Extractor, route string) llm.Extractor {
	return routerShim{next: next, route: route}
}

func (r routerShim) Enabled() bool { return r.next.Enabled() }

func (r routerShim) Extract(ctx context.Context, req llm.Request) (json.RawMessage, error) {
	if req.Operation != operationEmailRoute {
		return r.next.Extract(ctx, req)
	}
	switch {
	case !r.next.Enabled():
		return nil, llm.ErrDisabled
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	return json.Marshal(routing(routeLines(req.Input), func(routeLine) string { return r.route }))
}

// routeLine is one line of a routing request.
type routeLine struct {
	index         int
	from, subject string
}

func routeLines(input string) []routeLine {
	var lines []routeLine
	for _, line := range strings.Split(input, "\n") {
		var l routeLine
		head, rest, _ := strings.Cut(line, " | From: ")
		if _, err := fmt.Sscanf(head, "%d", &l.index); err != nil {
			continue
		}
		l.from, l.subject, _ = strings.Cut(rest, " | Subject: ")
		lines = append(lines, l)
	}
	return lines
}

func routing(lines []routeLine, route func(routeLine) string) emailRouting {
	out := emailRouting{Verdicts: []emailRouteVerdict{}}
	for _, l := range lines {
		out.Verdicts = append(out.Verdicts, emailRouteVerdict{Index: l.index, Route: route(l)})
	}
	return out
}

// emailScanTest scans the folder "Orders" of a fake IMAP server (with
// "Done" and "Trash") with both sides enabled. The fake model answers per
// operation: route (default both), order (default not an order) and the
// classifier from a queue (an error when it is empty).
type emailScanTest struct {
	svc     *EmailService
	stores  *testStores
	store   *Store
	drafts  *drafts.Store
	llm     *llmtest.Fake
	imap    *fakeIMAP
	account LedgerEmailAccount
	logs    *bytes.Buffer
	hooks   EmailDraftHooks

	mu       sync.Mutex
	enabled  map[string]bool
	route    func(routeLine) string
	routeErr []error
	order    func(req llm.Request) (json.RawMessage, error)
	classify []llmtest.Response
}

func newEmailScanTest(t *testing.T, mails ...string) *emailScanTest {
	t.Helper()
	stores := newTestStore(t)
	s := stores.Store
	key, err := cryptoutil.NormalizeEncryptionKey("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	password, err := cryptoutil.EncryptString("secret", key)
	if err != nil {
		t.Fatal(err)
	}
	imap := newFakeIMAP(t)
	imap.addFolder("Orders", mails...)
	imap.addFolder("Done")
	imap.addFolder("Trash")
	host, port := imap.host()
	now := time.Now().UTC()
	account := LedgerEmailAccount{
		ID: uuid.New(), Name: "Mailbox", IMAPHost: host, IMAPPort: port, Security: EmailSecurityNone, Username: "u", EncryptedPassword: password,
		Folder: "Orders", ScanSince: "2026-01-01", CreatedAt: now, UpdatedAt: now,
	}
	if err := s.CreateLedgerEmailAccount(context.Background(), testUserID, account); err != nil {
		t.Fatal(err)
	}
	env := &emailScanTest{
		stores: stores, store: s, drafts: drafts.NewStore(s.e), imap: imap, account: account, logs: &bytes.Buffer{},
		enabled: map[string]bool{drafts.TargetPurchase: true, drafts.TargetContract: true, drafts.TargetCost: true},
		route:   func(routeLine) string { return emailRouteBoth },
		order: func(llm.Request) (json.RawMessage, error) {
			return json.Marshal(emailOrderExtraction{IsOrder: false})
		},
	}
	env.llm = &llmtest.Fake{Func: env.answer}
	logger := slog.New(slog.NewTextHandler(env.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	classifier := extraction.New(env.llm, extraction.Deps{
		TargetEnabled: func(_ context.Context, _ string, target string) (bool, error) {
			env.mu.Lock()
			defer env.mu.Unlock()
			return env.enabled[target], nil
		},
		Categories: func(_ context.Context, _ string, target string) ([]extraction.Option, error) {
			switch target {
			case drafts.TargetContract:
				return []extraction.Option{{ID: draftTestContractCat, Name: "Internet"}}, nil
			case drafts.TargetPurchase:
				return []extraction.Option{{ID: draftTestPurchaseCat, Name: "Computer"}}, nil
			}
			return nil, nil
		},
		Vehicles: func(context.Context, string) ([]extraction.Option, error) { return nil, nil },
	}, nil, logger)
	env.svc = NewEmailService(s, env.llm, nil, logger)
	env.svc.SetEntrySide(classifier, env.drafts)
	env.svc.actions.setEncryptionKey(key)
	env.hooks = EmailDraftHooks{store: s, logger: logger, actions: env.svc.actions}
	// decisions start mailbox work in the background; it must end before
	// the store is closed
	t.Cleanup(env.waitForActions)
	return env
}

func (e *emailScanTest) answer(req llm.Request) (json.RawMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch req.Operation {
	case operationEmailRoute:
		if len(e.routeErr) > 0 {
			err := e.routeErr[0]
			e.routeErr = e.routeErr[1:]
			return nil, err
		}
		return json.Marshal(routing(routeLines(req.Input), e.route))
	case operationExtractOrder:
		return e.order(req)
	case operationEmailDraft:
		if len(e.classify) == 0 {
			return nil, fmt.Errorf("unexpected classifier call")
		}
		next := e.classify[0]
		e.classify = e.classify[1:]
		return next.Output, next.Err
	}
	return nil, fmt.Errorf("unexpected operation %q", req.Operation)
}

// routeBySubject routes a message by the first keyword its subject contains;
// anything else is both.
func (e *emailScanTest) routeBySubject(routes map[string]string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.route = func(l routeLine) string {
		for keyword, route := range routes {
			if strings.Contains(l.subject, keyword) {
				return route
			}
		}
		return emailRouteBoth
	}
}

// orderFor answers the order extraction with an order for inputs that
// contain the keyword and with "not an order" otherwise.
func (e *emailScanTest) orderFor(keyword string, totalMinor int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.order = func(req llm.Request) (json.RawMessage, error) {
		if !strings.Contains(req.Input, keyword) {
			return json.Marshal(emailOrderExtraction{IsOrder: false})
		}
		return json.Marshal(emailOrderExtraction{IsOrder: true, Merchant: "Acme GmbH", PaymentMethod: "card",
			ExternalOrderID: "A-1", OrderDate: "2026-11-02", TotalMinor: totalMinor, Currency: "EUR"})
	}
}

// answerOrders scripts the order extraction answer by answer; after the
// last one it keeps giving the last.
func (e *emailScanTest) answerOrders(answers ...llmtest.Response) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.order = func(llm.Request) (json.RawMessage, error) {
		next := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return next.Output, next.Err
	}
}

func (e *emailScanTest) pushClassification(responses ...llmtest.Response) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.classify = append(e.classify, responses...)
}

func (e *emailScanTest) failRouting(errs ...error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.routeErr = append(e.routeErr, errs...)
}

func (e *emailScanTest) setEnabled(enabled map[string]bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.enabled = enabled
}

func (e *emailScanTest) scan(t *testing.T) LedgerEmailScanResult {
	t.Helper()
	result, err := e.svc.ScanMailbox(context.Background(), testUserID, e.account, "secret")
	if err != nil {
		t.Fatalf("ScanMailbox: %v", err)
	}
	return result
}

func (e *emailScanTest) setAction(t *testing.T, action string) {
	t.Helper()
	account, err := e.store.ModifyLedgerEmailAccount(context.Background(), testUserID, e.account.ID, func(a *LedgerEmailAccount) {
		a.ProcessedAction, a.ProcessedFolder = action, ""
		if action == EmailActionMove {
			a.ProcessedFolder = "Done"
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	e.account = account
}

// calls counts the requests per operation.
func (e *emailScanTest) calls(operation string) int {
	n := 0
	for _, r := range e.llm.Requests() {
		if r.Operation == operation {
			n++
		}
	}
	return n
}

func (e *emailScanTest) requests(operation string) []llm.Request {
	var out []llm.Request
	for _, r := range e.llm.Requests() {
		if r.Operation == operation {
			out = append(out, r)
		}
	}
	return out
}

// bodyFetches counts the full downloads of messages.
func (e *emailScanTest) bodyFetches() int {
	n := 0
	for _, c := range e.imap.sent("UID FETCH") {
		if strings.Contains(c, "BODY.PEEK[]") {
			n++
		}
	}
	return n
}

func (e *emailScanTest) pending(t *testing.T) []drafts.Draft {
	t.Helper()
	list, err := e.drafts.List(context.Background(), testUserID, drafts.StatusPending)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// pendingByID returns the pending drafts by the Message-ID local part of
// plainMail.
func (e *emailScanTest) pendingByID(t *testing.T) map[string]drafts.Draft {
	t.Helper()
	out := map[string]drafts.Draft{}
	for _, d := range e.pending(t) {
		_, key, _ := parseEmailDraftRef(d.Source.Ref)
		out[strings.TrimSuffix(strings.TrimPrefix(key, "<"), "@example.org>")] = d
	}
	return out
}

func (e *emailScanTest) orders(t *testing.T) []LedgerEmailOrder {
	t.Helper()
	orders, err := e.store.ListLedgerEmailOrders(context.Background(), testUserID)
	if err != nil {
		t.Fatal(err)
	}
	return orders
}

func (e *emailScanTest) seenReason(t *testing.T, key string) string {
	t.Helper()
	var seen ledgerEmailSeen
	err := e.store.e.View(func(txn *badger.Txn) error {
		err := storage.GetJSON(txn, idxLedEmailSeenKey(testUserID, e.account.ID, key), &seen)
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return seen.Reason
}

func (e *emailScanTest) routeOf(t *testing.T, key string) (ledgerEmailRoute, bool) {
	t.Helper()
	r, found, err := e.store.GetLedgerEmailRoute(context.Background(), testUserID, e.account.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	return r, found
}

func (e *emailScanTest) pendingActions(t *testing.T) []ledgerEmailPendingEntry {
	t.Helper()
	return pendingKeys(t, e.store, e.account)
}

func (e *emailScanTest) accept(t *testing.T, d drafts.Draft, entityType, entityID string) []string {
	t.Helper()
	warnings, err := e.hooks.OnAccept(context.Background(), testUserID, d, drafts.AcceptInput{EntityType: entityType, EntityID: entityID})
	if err != nil {
		t.Fatalf("OnAccept: %v", err)
	}
	return warnings
}

func (e *emailScanTest) reject(t *testing.T, d drafts.Draft) {
	t.Helper()
	if warnings := e.hooks.OnReject(context.Background(), testUserID, d); len(warnings) != 0 {
		t.Fatalf("OnReject = %q", warnings)
	}
}

func (e *emailScanTest) waitForActions() { e.svc.actions.wg.Wait() }

func contractClassification() extraction.Classification {
	price := 39.99
	return extraction.Classification{Kind: "contract", Confident: true, Contract: &extraction.ContractExtract{
		CategoryID: draftTestContractCat, Name: "Glasfaser Nord", Company: "Glasfaser Nord", Price: &price,
		Currency: "EUR", BillingInterval: "monthly", StartDate: "2026-11-01",
	}}
}

func purchaseClassification() extraction.Classification {
	price := 1299.0
	return extraction.Classification{Kind: "purchase", Confident: true, Purchase: &extraction.PurchaseExtract{
		CategoryID: draftTestPurchaseCat, ItemName: "Laptop", Price: &price, Currency: "EUR", PurchaseDate: "2026-11-02",
	}}
}

func noneClassification() llmtest.Response {
	return llmtest.JSON(extraction.Classification{Kind: "none"})
}
