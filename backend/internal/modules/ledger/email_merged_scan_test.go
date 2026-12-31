package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/extraction"
	"github.com/reusing-code/kontor/backend/internal/llm"
	"github.com/reusing-code/kontor/backend/internal/llm/llmtest"
	"github.com/reusing-code/kontor/backend/internal/middleware"
)

// contractMail is an HTML-only message: the model must only get its text.
const contractMail = `Message-ID: <contract-1@provider.example>
From: Glasfaser Nord <service@provider.example>
Subject: Ihre Vertragsbestaetigung SECRETSUBJECT
Date: Sun, 01 Nov 2026 10:00:00 +0000
MIME-Version: 1.0
Content-Type: text/html; charset=utf-8

<html><head><style>.x{color:red}</style></head><body><p>Willkommen bei <b>Glasfaser Nord</b>.</p>
<p>Ihr Tarif SECRETBODY kostet 39,99 EUR im Monat.</p></body></html>
`

func TestMergedScan_LaptopReceiptRoutedBothGivesOrderAndPurchaseDraft(t *testing.T) {
	env := newEmailScanTest(t, plainMail("laptop", "Ihre Bestellung: Laptop"))
	env.orderFor("Laptop", 138899)
	env.pushClassification(llmtest.JSON(purchaseClassification()))

	res := env.scan(t)
	if res.OrdersNew != 1 || res.DraftsCreated != 1 || res.RoutedOut != 0 || !res.Complete() {
		t.Fatalf("result = %+v", res)
	}
	if orders := env.orders(t); len(orders) != 1 || orders[0].TotalMinor != 138899 {
		t.Fatalf("orders = %+v", orders)
	}
	pending := env.pending(t)
	if len(pending) != 1 || pending[0].TargetType != drafts.TargetPurchase || pending[0].ParentID != draftTestPurchaseCat {
		t.Fatalf("drafts = %+v", pending)
	}
	if env.calls(operationEmailRoute) != 1 || env.calls(operationExtractOrder) != 1 || env.calls(operationEmailDraft) != 1 {
		t.Errorf("calls: route %d, order %d, draft %d", env.calls(operationEmailRoute), env.calls(operationExtractOrder), env.calls(operationEmailDraft))
	}
	if n := env.bodyFetches(); n != 1 {
		t.Errorf("body fetched %d times, want once for both sides", n)
	}
	if _, found := env.routeOf(t, "<laptop@example.org>"); found {
		t.Error("the route of a finished message is kept")
	}

	again := env.scan(t)
	if again.OrdersFound != 1 || again.OrdersNew != 0 || again.DraftsCreated != 0 || len(env.llm.Requests()) != 3 {
		t.Fatalf("rescan = %+v, requests = %d", again, len(env.llm.Requests()))
	}
}

func TestMergedScan_ContractConfirmationRoutedEntryGivesContractDraftOnly(t *testing.T) {
	env := newEmailScanTest(t, contractMail)
	env.routeBySubject(map[string]string{"Vertrag": emailRouteEntry})
	env.pushClassification(llmtest.JSON(contractClassification()))

	res := env.scan(t)
	if res.OrdersNew != 0 || res.DraftsCreated != 1 || res.RoutedOut != 0 {
		t.Fatalf("result = %+v", res)
	}
	if env.calls(operationExtractOrder) != 0 {
		t.Error("the order extraction ran for a message routed entry")
	}
	if reason := env.seenReason(t, "<contract-1@provider.example>"); reason != EmailSeenRoutedOut {
		t.Errorf("order side marker = %q, want %q", reason, EmailSeenRoutedOut)
	}
	if d := env.pending(t); len(d) != 1 || d[0].TargetType != drafts.TargetContract {
		t.Fatalf("drafts = %+v", d)
	}
	if _, found := env.routeOf(t, "<contract-1@provider.example>"); found {
		t.Error("the route is kept although both sides are done")
	}
	if env.scan(t); len(env.llm.Requests()) != 2 {
		t.Errorf("rescan asked the model again: %d requests", len(env.llm.Requests()))
	}
}

func TestMergedScan_NewsletterRoutedNoneIsNeverDownloaded(t *testing.T) {
	env := newEmailScanTest(t, plainMail("news", "Newsletter SECRETSUBJECT"))
	env.routeBySubject(map[string]string{"Newsletter": emailRouteNone})

	res := env.scan(t)
	if res.RoutedOut != 1 || res.OrdersNew != 0 || res.DraftsCreated != 0 || !res.Complete() {
		t.Fatalf("result = %+v", res)
	}
	if env.bodyFetches() != 0 || env.calls(operationExtractOrder) != 0 || env.calls(operationEmailDraft) != 0 {
		t.Errorf("a message routed none was processed: fetches %d, requests %d", env.bodyFetches(), len(env.llm.Requests()))
	}
	if reason := env.seenReason(t, "<news@example.org>"); reason != EmailSeenRoutedOut {
		t.Errorf("marker = %q", reason)
	}
	if _, found := env.routeOf(t, "<news@example.org>"); found {
		t.Error("a message routed none has a route")
	}
	if res := env.scan(t); res.RoutedOut != 0 || env.calls(operationEmailRoute) != 1 {
		t.Errorf("rescan = %+v, route calls = %d", res, env.calls(operationEmailRoute))
	}
}

func TestMergedScan_ClassifierNoneDependsOnTheRoute(t *testing.T) {
	env := newEmailScanTest(t, plainMail("both", "Rechnung"), plainMail("entry", "Vertragsunterlagen"))
	env.routeBySubject(map[string]string{"Rechnung": emailRouteBoth, "Vertrag": emailRouteEntry})
	env.orderFor("Rechnung", 4999)
	// newest first: "entry" (uid 2) is classified before "both"
	env.pushClassification(noneClassification(), noneClassification())

	res := env.scan(t)
	if res.OrdersNew != 1 || res.DraftsCreated != 1 {
		t.Fatalf("result = %+v", res)
	}
	found := env.pendingByID(t)
	if len(found) != 1 || found["entry"].TargetType != drafts.TargetNone || found["entry"].Note != extraction.NoteUnclassified {
		t.Fatalf("drafts = %+v, want one none draft for the message routed entry", found)
	}
	for _, key := range []string{"<both@example.org>", "<entry@example.org>"} {
		if _, open := env.routeOf(t, key); open {
			t.Errorf("%s keeps a route", key)
		}
	}
}

// A classifier that failed on a message routed both did not say "nothing":
// the user gets a none draft with the reason, next to the stored order.
func TestMergedScan_ClassifierFailureAfterRouteBothGivesANoneDraft(t *testing.T) {
	for name, tc := range map[string]struct {
		answer llmtest.Response
		note   string
	}{
		"unusable output":  {llmtest.Error(llm.ErrInvalidOutput), extraction.NoteLLMInvalidOutput},
		"rejected request": {llmtest.Error(&llm.APIError{StatusCode: 400}), extraction.NoteLLMRequestRejected},
	} {
		t.Run(name, func(t *testing.T) {
			env := newEmailScanTest(t, plainMail("bill", "Rechnung"))
			env.orderFor("Rechnung", 4999)
			env.pushClassification(tc.answer)
			res := env.scan(t)
			if res.OrdersNew != 1 || res.DraftsCreated != 1 || !res.Complete() {
				t.Fatalf("result = %+v", res)
			}
			d := env.pendingByID(t)["bill"]
			if d.TargetType != drafts.TargetNone || d.Note != tc.note {
				t.Fatalf("draft = %+v, want a none draft with note %q", d, tc.note)
			}
			if _, open := env.routeOf(t, "<bill@example.org>"); open {
				t.Error("the route is kept")
			}
		})
	}
}

func TestMergedScan_TransientClassifierFailureRetriesOnlyTheClassifier(t *testing.T) {
	env := newEmailScanTest(t, plainMail("bill", "Rechnung Abo"))
	env.orderFor("Rechnung", 1799)
	env.pushClassification(llmtest.Error(&llm.APIError{StatusCode: 503, Message: "SECRET-UPSTREAM"}))

	res := env.scan(t)
	if res.OrdersNew != 1 || res.DraftsCreated != 0 || res.Skipped != 1 || res.Complete() {
		t.Fatalf("first scan = %+v", res)
	}
	r, found := env.routeOf(t, "<bill@example.org>")
	if !found || r.Open.Order || !r.Open.Entry || r.Route != emailRouteBoth {
		t.Fatalf("route = %+v, %v; want only the entry side open", r, found)
	}
	if strings.Contains(env.logs.String(), "SECRET-UPSTREAM") {
		t.Error("upstream error text was logged")
	}

	env.pushClassification(llmtest.JSON(contractClassification()))
	res = env.scan(t)
	if res.OrdersNew != 0 || res.OrdersFound != 1 || res.DraftsCreated != 1 || !res.Complete() {
		t.Fatalf("second scan = %+v", res)
	}
	if env.calls(operationEmailRoute) != 1 || env.calls(operationExtractOrder) != 1 || env.calls(operationEmailDraft) != 2 {
		t.Errorf("calls: route %d, order %d, draft %d; want 1, 1, 2",
			env.calls(operationEmailRoute), env.calls(operationExtractOrder), env.calls(operationEmailDraft))
	}
	if _, found := env.routeOf(t, "<bill@example.org>"); found {
		t.Error("the route is kept after the retry")
	}
}

func TestMergedScan_NoDraftBudgetPerScan(t *testing.T) {
	mails := make([]string, 12)
	for i := range mails {
		mails[i] = plainMail(fmt.Sprintf("m%d", i), "Vertrag")
	}
	env := newEmailScanTest(t, mails...)
	env.routeBySubject(map[string]string{"Vertrag": emailRouteEntry})
	for range mails {
		env.pushClassification(noneClassification())
	}
	if res := env.scan(t); res.DraftsCreated != len(mails) {
		t.Fatalf("result = %+v, want %d drafts in one scan", res, len(mails))
	}
}

func TestMergedScan_UnusableClassifierOutputBecomesNoneDraftAfterRouteEntry(t *testing.T) {
	env := newEmailScanTest(t, plainMail("a", "Vertrag"))
	env.routeBySubject(map[string]string{"Vertrag": emailRouteEntry})
	env.pushClassification(llmtest.Error(llm.ErrInvalidOutput))
	if res := env.scan(t); res.DraftsCreated != 1 {
		t.Fatalf("result = %+v", res)
	}
	if d := env.pending(t)[0]; d.TargetType != drafts.TargetNone || d.Note != extraction.NoteLLMInvalidOutput {
		t.Errorf("draft = %+v", d)
	}
}

func TestMergedScan_UnreadableMessageEndsEverySide(t *testing.T) {
	env := newEmailScanTest(t, plainMail("a", "Rechnung"))
	env.imap.set(env.imap.rejectBody, 1)
	for i := 1; i <= maxFetchRejections; i++ {
		res := env.scan(t)
		if i < maxFetchRejections && res.Skipped != 1 {
			t.Fatalf("scan %d = %+v", i, res)
		}
	}
	if reason := env.seenReason(t, "<a@example.org>"); reason != EmailSeenUnreadable {
		t.Fatalf("marker = %q", reason)
	}
	if _, found := env.routeOf(t, "<a@example.org>"); found {
		t.Error("an unreadable message keeps its route")
	}
	if res := env.scan(t); !res.Complete() || env.calls(operationEmailRoute) != 1 || env.calls(operationEmailDraft) != 0 {
		t.Errorf("scan after the limit = %+v", res)
	}
}

func TestMergedScan_KnownEntrySideIsMasked(t *testing.T) {
	env := newEmailScanTest(t, plainMail("decided", "Rechnung"), plainMail("pending", "Rechnung"), plainMail("notice", "Vertrag"))
	env.routeBySubject(map[string]string{"Rechnung": emailRouteBoth, "Vertrag": emailRouteEntry})
	env.orderFor("Rechnung", 999)
	ctx := context.Background()
	for _, key := range []string{"<decided@example.org>", "<notice@example.org>"} {
		if err := env.store.MarkLedgerEmailDraftSeen(ctx, testUserID, env.account.ID, EmailDraftSeenAccepted, key); err != nil {
			t.Fatal(err)
		}
	}
	d, err := drafts.New(drafts.Source{Kind: drafts.SourceEmail, Ref: emailDraftRef(env.account.ID, "<pending@example.org>"), Title: "x"}, drafts.TargetNone, "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.drafts.Create(ctx, testUserID, d); err != nil {
		t.Fatal(err)
	}

	res := env.scan(t)
	// both becomes order; entry becomes none, which the router did not say
	if res.OrdersNew != 2 || res.DraftsCreated != 0 || res.RoutedOut != 0 || env.calls(operationEmailDraft) != 0 {
		t.Fatalf("result = %+v, classifier calls = %d", res, env.calls(operationEmailDraft))
	}
	if reason := env.seenReason(t, "<notice@example.org>"); reason != EmailSeenRoutedOut {
		t.Errorf("masked entry mail marker = %q", reason)
	}
}

func TestMergedScan_UploadsAreRouted(t *testing.T) {
	env := newEmailScanTest(t)
	env.setAction(t, EmailActionMove)
	env.routeBySubject(map[string]string{"Newsletter": emailRouteNone, "Vertrag": emailRouteEntry})
	env.pushClassification(llmtest.JSON(contractClassification()))
	files := []UploadedMessage{
		{Filename: "news.eml", Reader: strings.NewReader(plainMail("news", "Newsletter"))},
		{Filename: "contract.eml", Reader: strings.NewReader(plainMail("contract", "Vertrag"))},
	}
	res, err := env.svc.ScanUploadedMessages(context.Background(), testUserID, env.account, files)
	if err != nil || res.RoutedOut != 1 || res.DraftsCreated != 1 || env.calls(operationExtractOrder) != 0 {
		t.Fatalf("upload = %+v, %v", res, err)
	}
	d := env.pendingByID(t)["contract"]
	env.accept(t, d, drafts.TargetContract, uuid.NewString())
	env.waitForActions()
	if got := env.pendingActions(t); len(got) != 0 {
		t.Errorf("an upload queued a mailbox action: %+v", got)
	}
	assertNoMailboxWrites(t, env.imap)
}

// TestMergedScan_EndToEnd scans against a fake IMAP server and a fake LLM
// and decides the drafts through the real draft inbox handler.
func TestMergedScan_EndToEnd(t *testing.T) {
	fixture, err := os.ReadFile(fixturePath("AmazonDE-1.eml"))
	if err != nil {
		t.Fatal(err)
	}
	env := newEmailScanTest(t, contractMail, string(fixture), plainMail("other", "Mitgliedschaft"))
	env.routeBySubject(map[string]string{"Vertrag": emailRouteEntry, "Bestellt": emailRouteOrder, "Mitglied": emailRouteEntry})
	ctx := context.Background()

	handler := drafts.NewHandler(env.drafts, slog.New(slog.DiscardHandler))
	handler.RegisterSource(drafts.SourceEmail, env.hooks)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/drafts/{id}/accept", handler.Accept)
	mux.HandleFunc("POST /api/v1/drafts/{id}/reject", handler.Reject)
	post := func(path string, body any) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, jsonBody(body))
		mux.ServeHTTP(rec, req.WithContext(middleware.SetUserID(req.Context(), testUserID)))
		return rec
	}

	// newest first: the other mail (uid 3), then the contract mail
	env.pushClassification(noneClassification(), llmtest.JSON(contractClassification()))
	if res := env.scan(t); res.DraftsCreated != 2 || res.OrdersNew != 0 || len(res.Warnings) != 0 {
		t.Fatalf("first scan = %+v", res)
	}
	var contract, unclassified drafts.Draft
	for _, d := range env.pending(t) {
		if d.Source.Kind != drafts.SourceEmail {
			t.Fatalf("source kind = %q", d.Source.Kind)
		}
		if d.TargetType == drafts.TargetContract {
			contract = d
		} else {
			unclassified = d
		}
	}
	wantRef := env.account.ID.String() + ":<contract-1@provider.example>"
	if contract.Source.Ref != wantRef || contract.Source.Title != "Ihre Vertragsbestaetigung SECRETSUBJECT" ||
		contract.ParentID != draftTestContractCat || contract.Source.URL != "" {
		t.Fatalf("contract draft = %+v", contract)
	}
	if unclassified.TargetType != drafts.TargetNone || unclassified.Note != extraction.NoteUnclassified || unclassified.Source.Title == "" {
		t.Fatalf("unclassified draft = %+v", unclassified)
	}

	// only sender, subject, date and the text of the body reach the classifier
	reqs := env.requests(operationEmailDraft)
	if len(reqs) != 2 {
		t.Fatalf("classifier requests = %d", len(reqs))
	}
	input := reqs[1].Input
	for _, want := range []string{"From: Glasfaser Nord <service@provider.example>", "Subject: Ihre Vertragsbestaetigung SECRETSUBJECT",
		"Date: 2026-11-01T10:00:00Z", "Ihr Tarif SECRETBODY kostet 39,99 EUR im Monat."} {
		if !strings.Contains(input, want) {
			t.Errorf("LLM input lacks %q", want)
		}
	}
	for _, unwanted := range []string{"<p>", "<b>", "color:red", "Message-ID", "MIME-Version"} {
		if strings.Contains(input, unwanted) {
			t.Errorf("LLM input contains %q", unwanted)
		}
	}
	if !strings.Contains(reqs[1].System, "untrusted data") {
		t.Error("system prompt does not treat the email as untrusted")
	}
	// the router got sender and subject only
	for _, r := range env.requests(operationEmailRoute) {
		if strings.Contains(r.Input, "SECRETBODY") || strings.Contains(r.Input, "Date:") {
			t.Errorf("router input = %q", r.Input)
		}
	}

	// a second scan proposes nothing new and asks the model nothing
	asked := len(env.llm.Requests())
	if res := env.scan(t); res.DraftsCreated != 0 || len(env.llm.Requests()) != asked {
		t.Fatalf("second scan = %+v, requests = %d", res, len(env.llm.Requests()))
	}

	// accept: the entity gets the email reference, the message is done
	entityID := env.createContract(t).String()
	rec := post("/api/v1/drafts/"+contract.ID.String()+"/accept", map[string]string{
		"entityType": "contract", "entityId": entityID, "entityUrl": "https://kontor.example/contracts/" + entityID,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	var decision struct {
		Draft    drafts.Draft `json:"draft"`
		Warnings []string     `json:"warnings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &decision); err != nil {
		t.Fatal(err)
	}
	if decision.Draft.Status != drafts.StatusAccepted || len(decision.Warnings) != 0 {
		t.Fatalf("decision = %+v", decision)
	}
	links, err := env.store.ListLedgerEmailLinks(ctx, testUserID, EmailLinkContract, entityID)
	if err != nil || len(links) != 1 {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if l := links[0]; l.MessageID != "<contract-1@provider.example>" || l.Subject != "Ihre Vertragsbestaetigung SECRETSUBJECT" ||
		l.From != "Glasfaser Nord <service@provider.example>" || l.AccountName != "Mailbox" || l.Date == nil ||
		!l.Date.Equal(time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("link = %+v", l)
	}

	// reject: the message is not proposed again
	if rec := post("/api/v1/drafts/"+unclassified.ID.String()+"/reject", nil); rec.Code != http.StatusOK {
		t.Fatalf("reject: %d %s", rec.Code, rec.Body.String())
	}
	if res := env.scan(t); res.DraftsCreated != 0 || len(env.pending(t)) != 0 || len(env.llm.Requests()) != asked {
		t.Fatalf("scan after the decisions = %+v, pending = %d, requests = %d", res, len(env.pending(t)), len(env.llm.Requests()))
	}
	// the mailbox was only read
	assertNoMailboxWrites(t, env.imap)

	// nothing from the emails is logged
	for _, secret := range []string{"SECRETSUBJECT", "SECRETBODY", "provider.example", "Glasfaser", "Amazon", "amazon", "Mitglied"} {
		if strings.Contains(env.logs.String(), secret) {
			t.Errorf("log contains %q:\n%s", secret, env.logs.String())
		}
	}
}

// The idx/dseen marker dedupes a decided message, not the decided draft, so
// a message whose draft was accepted or rejected and then pruned by the
// drafts retention is not proposed again.
func TestMergedScan_DecidedAndPrunedIsNotProposedAgain(t *testing.T) {
	env := newEmailScanTest(t, contractMail, plainMail("other", "Mitgliedschaft"))
	env.route = func(routeLine) string { return emailRouteEntry }
	env.pushClassification(noneClassification(), llmtest.JSON(contractClassification()))
	if res := env.scan(t); res.DraftsCreated != 2 {
		t.Fatalf("first scan = %+v", res)
	}
	for _, d := range env.pending(t) {
		status := drafts.StatusRejected
		if d.TargetType == drafts.TargetContract {
			env.accept(t, d, drafts.TargetContract, uuid.NewString())
			status = drafts.StatusAccepted
		} else {
			env.reject(t, d)
		}
		if _, err := env.drafts.Decide(context.Background(), testUserID, d.ID, status, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := env.drafts.PruneDecided(context.Background(), testUserID, time.Now().Add(time.Hour)); err != nil || n != 2 {
		t.Fatalf("PruneDecided = %d, %v; want 2", n, err)
	}
	asked := len(env.llm.Requests())
	if res := env.scan(t); res.DraftsCreated != 0 || len(env.pending(t)) != 0 || len(env.llm.Requests()) != asked {
		t.Fatalf("scan after pruning = %+v, pending = %d, requests = %d", res, len(env.pending(t)), len(env.llm.Requests()))
	}
}

func TestEmailDraftHooks_AccountGoneAndOtherTypes(t *testing.T) {
	env := newEmailScanTest(t, plainMail("a", "A"))
	env.route = func(routeLine) string { return emailRouteEntry }
	ctx := context.Background()
	env.pushClassification(noneClassification())
	env.scan(t)
	d := env.pending(t)[0]

	// accepted as a type emails are not linked to: done, no link
	warnings, err := env.hooks.OnAccept(ctx, testUserID, d, drafts.AcceptInput{EntityType: drafts.TargetVehicle, EntityID: uuid.NewString()})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("OnAccept = %v, %v", warnings, err)
	}
	if seen, _ := env.store.HasLedgerEmailDraftSeen(ctx, testUserID, env.account.ID, "<a@example.org>"); !seen {
		t.Error("message is not marked")
	}

	if err := env.store.DeleteLedgerEmailAccount(ctx, testUserID, env.account.ID); err != nil {
		t.Fatal(err)
	}
	warnings, err = env.hooks.OnAccept(ctx, testUserID, d, drafts.AcceptInput{EntityType: drafts.TargetContract, EntityID: uuid.NewString()})
	if err != nil || len(warnings) != 1 {
		t.Errorf("accept without the account = %v, %v; want one warning", warnings, err)
	}
	if warnings := env.hooks.OnReject(ctx, testUserID, d); len(warnings) != 0 {
		t.Errorf("reject without the account = %v", warnings)
	}

	d.Source.Ref = "garbage"
	if _, err := env.hooks.OnAccept(ctx, testUserID, d, drafts.AcceptInput{EntityType: drafts.TargetContract}); err == nil {
		t.Error("accept with an invalid ref must fail")
	}
}

func TestParseEmailDraftRef(t *testing.T) {
	id := uuid.New()
	for _, key := range []string{"<a:b@example.org>", "nomid:0123", "uid:5"} {
		gotID, gotKey, ok := parseEmailDraftRef(emailDraftRef(id, key))
		if !ok || gotID != id || gotKey != key {
			t.Errorf("round trip of %q = %v, %q, %v", key, gotID, gotKey, ok)
		}
	}
	for _, ref := range []string{"", "x", id.String(), id.String() + ":", "nope:key"} {
		if _, _, ok := parseEmailDraftRef(ref); ok {
			t.Errorf("parseEmailDraftRef(%q) accepted", ref)
		}
	}
}

func TestEmailLinksRoute(t *testing.T) {
	env := newEmailScanTest(t, plainMail("a", "A"))
	env.route = func(routeLine) string { return emailRouteEntry }
	env.pushClassification(noneClassification())
	env.scan(t)
	h, _ := newTestHandler(t)
	h.store = env.store
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/ledger/email-links/{entityType}/{entityId}", h.ListLedgerEmailLinks)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		mux.ServeHTTP(rec, req.WithContext(middleware.SetUserID(req.Context(), testUserID)))
		return rec
	}

	entityID := env.createPurchase(t).String()
	if _, err := env.store.AcceptLedgerEmailDraft(context.Background(), testUserID, env.account.ID, "<a@example.org>", EmailLinkPurchase, entityID); err != nil {
		t.Fatal(err)
	}
	rec := get("/api/v1/ledger/email-links/purchase/" + entityID)
	var links []LedgerEmailLink
	if err := json.Unmarshal(rec.Body.Bytes(), &links); err != nil || rec.Code != http.StatusOK || len(links) != 1 || links[0].Subject != "A" {
		t.Fatalf("links: %d %s", rec.Code, rec.Body.String())
	}
	if rec := get("/api/v1/ledger/email-links/contract/" + entityID); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("links of another type: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/api/v1/ledger/email-links/vehicle/" + entityID, "/api/v1/ledger/email-links/purchase/nope"} {
		if rec := get(path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", path, rec.Code)
		}
	}
}
