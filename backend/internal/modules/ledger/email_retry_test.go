package ledger

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/reusing-code/kontor/backend/internal/llm"
	"github.com/reusing-code/kontor/backend/internal/llm/llmtest"
)

// brokenMail has readable headers and a body that cannot be decoded.
func brokenMail(id, subject string) string {
	return "Message-ID: <" + id + "@example.org>\nFrom: Sender <s@example.org>\nSubject: " + subject +
		"\nDate: Mon, 02 Nov 2026 10:00:00 +0000\nContent-Transfer-Encoding: base64\n\n!not base64!\n"
}

func assertHeld(t *testing.T, scan int, a LedgerEmailAccount) {
	t.Helper()
	if a.LastScanAt != nil || a.LastScanAttemptAt == nil || a.ScanResumePending {
		t.Fatalf("scan %d: account = %+v, want an incomplete scan that waits for the interval", scan, a)
	}
	if !strings.Contains(a.LastScanStatusMessage, "1 skipped and retried on the next run") {
		t.Errorf("scan %d: status = %q", scan, a.LastScanStatusMessage)
	}
}

func assertCompleted(t *testing.T, a LedgerEmailAccount) {
	t.Helper()
	if a.LastScanAt == nil {
		t.Fatalf("the scan did not complete: %+v", a)
	}
}

func TestRetry_UnparseableMessageHoldsTheAnchorUntilTheLimit(t *testing.T) {
	for _, route := range []string{emailRouteBoth, emailRouteEntry} {
		t.Run(route, func(t *testing.T) {
			e := newEmailScanTest(t, brokenMail("broken", "Rechnung"))
			e.setAction(t, EmailActionMove)
			e.routeBySubject(map[string]string{"Rechnung": route})
			for scan := 1; scan < defaultMaxExtractionFailures; scan++ {
				assertHeld(t, scan, e.background(t))
				if _, found := e.routeOf(t, "<broken@example.org>"); !found {
					t.Fatalf("scan %d: the route is gone", scan)
				}
			}
			assertCompleted(t, e.background(t))
			if got := e.seenReason(t, "<broken@example.org>"); got != EmailSeenUnreadable {
				t.Errorf("marker = %q", got)
			}
			if _, found := e.routeOf(t, "<broken@example.org>"); found {
				t.Error("the route is kept")
			}
			if n := keysWith(t, e.stores, "/idx/efail/"); n != 0 {
				t.Errorf("%d failure counter(s) left", n)
			}
			if got := e.pendingActions(t); len(got) != 0 {
				t.Errorf("mailbox action queued: %+v", got)
			}
			bodies := e.bodyFetches()
			assertCompleted(t, e.background(t))
			if e.bodyFetches() != bodies {
				t.Error("an ignored message is downloaded again")
			}
		})
	}
}

func TestRetry_UnusableOrderOutputHoldsTheAnchorUntilTheLimit(t *testing.T) {
	for name, answer := range map[string]llmtest.Response{
		"unusable":   llmtest.Error(llm.ErrInvalidOutput),
		"incomplete": llmtest.JSON(emailOrderExtraction{IsOrder: true, Currency: "EUR"}),
	} {
		t.Run(name, func(t *testing.T) {
			e := newEmailScanTest(t, plainMail("bill", "Rechnung"))
			e.setAction(t, EmailActionMove)
			e.answerOrders(answer)
			e.pushClassification(llmtest.JSON(contractClassification()))
			for scan := 1; scan < defaultMaxExtractionFailures; scan++ {
				assertHeld(t, scan, e.background(t))
				if r, found := e.routeOf(t, "<bill@example.org>"); !found || !r.Open.Order || r.Open.Entry {
					t.Fatalf("scan %d: route = %+v, %v; want only the order side open", scan, r, found)
				}
			}
			assertCompleted(t, e.background(t))
			if got := e.seenReason(t, "<bill@example.org>"); got != EmailSeenUnusable {
				t.Errorf("marker = %q", got)
			}
			if len(e.pending(t)) != 1 || e.calls(operationEmailDraft) != 1 || e.calls(operationExtractOrder) != defaultMaxExtractionFailures {
				t.Errorf("drafts = %d, classifier calls = %d, order calls = %d", len(e.pending(t)), e.calls(operationEmailDraft), e.calls(operationExtractOrder))
			}
			if got := e.pendingActions(t); len(got) != 0 {
				t.Errorf("mailbox action queued: %+v", got)
			}
		})
	}
}

// The entry side stays open when the order side is given up.
func TestRetry_UnusableOrderKeepsTheOpenEntrySide(t *testing.T) {
	e := newEmailScanTest(t, plainMail("bill", "Rechnung"))
	e.answerOrders(llmtest.Error(llm.ErrInvalidOutput))
	for range defaultMaxExtractionFailures {
		e.pushClassification(llmtest.Error(&llm.APIError{StatusCode: 503}))
		assertHeld(t, 0, e.background(t))
	}
	if r, found := e.routeOf(t, "<bill@example.org>"); !found || r.Open.Order || !r.Open.Entry {
		t.Fatalf("route = %+v, %v; want only the entry side open", r, found)
	}
	e.pushClassification(llmtest.JSON(contractClassification()))
	assertCompleted(t, e.background(t))
	if len(e.pending(t)) != 1 {
		t.Error("no draft from the entry side")
	}
}

func TestRetry_RejectedOrderRequestHoldsTheAnchorWithoutALimit(t *testing.T) {
	e := newEmailScanTest(t, plainMail("a", "Order"), plainMail("b", "Order"))
	e.routeBySubject(map[string]string{"Order": emailRouteOrder})
	e.answerOrders(llmtest.Error(&llm.APIError{StatusCode: 404}))
	for scan := range defaultMaxExtractionFailures + 1 {
		if got := e.background(t); got.LastScanAt != nil || got.ScanResumePending {
			t.Fatalf("scan %d: %+v", scan, got)
		}
		st := scanStatus(t, e.svc, e.account.ID)
		if st.State != EmailScanStatePartial || st.Skipped != 2 || len(st.Warnings) != 3 || st.Warnings[0] != "2 LLM requests were rejected; check the LLM configuration" {
			t.Fatalf("scan %d: status = %+v", scan, st)
		}
	}
	if n := keysWith(t, e.stores, "/idx/efail/") + keysWith(t, e.stores, "/idx/eseen/"); n != 0 {
		t.Errorf("%d counters or markers after rejected requests", n)
	}

	e.orderFor("Order", 999)
	assertCompleted(t, e.background(t))
	if len(e.orders(t)) != 2 {
		t.Errorf("orders = %d, want 2", len(e.orders(t)))
	}
}

func TestRetry_TransientOrderFailureStillResumes(t *testing.T) {
	e := newEmailScanTest(t, plainMail("a", "Order"), plainMail("b", "Order"), plainMail("c", "Order"))
	e.routeBySubject(map[string]string{"Order": emailRouteOrder})
	e.answerOrders(llmtest.Error(&llm.APIError{StatusCode: 503}))
	e.svc.autoResume = true
	if got := e.background(t); got.LastScanAt != nil || !got.ScanResumePending {
		t.Fatalf("account = %+v", got)
	}
	if st := scanStatus(t, e.svc, e.account.ID); st.State != EmailScanStatePartial || !st.Resumes {
		t.Errorf("status = %+v", st)
	}
	e.order = func(llm.Request) (json.RawMessage, error) {
		return json.Marshal(emailOrderExtraction{IsOrder: false})
	}
	assertCompleted(t, e.background(t))
}

func TestRetry_UnreadableHeadersHoldTheAnchorUntilTheLimit(t *testing.T) {
	e := newEmailScanTest(t, "no header line here\n\nBody\n", plainMail("ok", "Newsletter"))
	e.routeBySubject(map[string]string{"Newsletter": emailRouteNone})
	for scan := 1; scan < maxFetchRejections; scan++ {
		assertHeld(t, scan, e.background(t))
		if st := scanStatus(t, e.svc, e.account.ID); len(st.Warnings) != 1 || st.Warnings[0] != "uid 1: could not read message headers" {
			t.Fatalf("scan %d: warnings = %q", scan, st.Warnings)
		}
	}
	assertCompleted(t, e.background(t))
	if got := e.seenReason(t, "uid:1"); got != EmailSeenUnreadable {
		t.Errorf("marker = %q", got)
	}
	if last := e.background(t); last.LastScanAt == nil || len(scanStatus(t, e.svc, e.account.ID).Warnings) != 0 {
		t.Errorf("the message is still reported: %+v", scanStatus(t, e.svc, e.account.ID))
	}
}
