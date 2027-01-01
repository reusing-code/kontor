package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/llm"
	"github.com/reusing-code/kontor/backend/internal/llm/llmtest"
)

const resumeTestKey = "0123456789abcdef0123456789abcdef"

func scanStatus(t *testing.T, svc *EmailService, accountID uuid.UUID) LedgerEmailScanStatus {
	t.Helper()
	st, err := svc.ScanStatus(context.Background(), testUserID, accountID)
	if err != nil {
		t.Fatalf("ScanStatus: %v", err)
	}
	return st
}

func (e *emailScanTest) stored(t *testing.T) LedgerEmailAccount {
	t.Helper()
	account, err := e.store.GetLedgerEmailAccount(context.Background(), testUserID, e.account.ID)
	if err != nil {
		t.Fatalf("GetLedgerEmailAccount: %v", err)
	}
	return account
}

func (e *emailScanTest) scheduler() *EmailScanScheduler {
	return &EmailScanScheduler{store: e.store, service: e.svc, encryptionKey: []byte(resumeTestKey), interval: 6 * time.Hour, logger: slog.New(slog.DiscardHandler)}
}

// background scans the stored account like the scheduler and returns the
// account afterwards.
func (e *emailScanTest) background(t *testing.T) LedgerEmailAccount {
	t.Helper()
	e.scheduler().scanAccount(context.Background(), testUserID, e.stored(t))
	return e.stored(t)
}

// manual runs a scan started by the user to its end.
func (e *emailScanTest) manual(t *testing.T) LedgerEmailAccount {
	t.Helper()
	if _, err := e.svc.StartScan(testUserID, e.stored(t), []byte(resumeTestKey)); err != nil {
		t.Fatalf("StartScan: %v", err)
	}
	e.svc.wg.Wait()
	return e.stored(t)
}

func (e *emailScanTest) modify(t *testing.T, fn func(*LedgerEmailAccount)) {
	t.Helper()
	if _, err := e.store.ModifyLedgerEmailAccount(context.Background(), testUserID, e.account.ID, fn); err != nil {
		t.Fatalf("ModifyLedgerEmailAccount: %v", err)
	}
}

// update edits the account through the API.
func (e *emailScanTest) update(t *testing.T, change map[string]any) LedgerEmailAccount {
	t.Helper()
	h, _ := newTestHandler(t)
	h.store, h.ledgerEmail, h.encryptionKey = e.store, e.svc, []byte(resumeTestKey)
	a := e.stored(t)
	body := map[string]any{"name": a.Name, "imapHost": a.IMAPHost, "imapPort": a.IMAPPort, "username": a.Username,
		"security": a.Security, "folder": a.Folder, "scanSince": a.ScanSince}
	for k, v := range change {
		body[k] = v
	}
	rec := httptest.NewRecorder()
	newMux(h).ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/ledger/email-accounts/"+a.ID.String(), jsonBody(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	return e.stored(t)
}

func (e *emailScanTest) fetchedHeaders() []uint32 {
	var uids []uint32
	for _, c := range e.imap.sent("UID FETCH") {
		if strings.Contains(c, "HEADER") {
			uids = append(uids, fakeUIDArg(c))
		}
	}
	slices.Sort(uids)
	return uids
}

func uidRange(from, to uint32) []uint32 {
	var uids []uint32
	for uid := from; uid <= to; uid++ {
		uids = append(uids, uid)
	}
	return uids
}

// newPagedScanTest has n messages (uid 1..n, Message-IDs m1..mn, subject
// "Newsletter") that the router sends to none.
func newPagedScanTest(t *testing.T, n int) *emailScanTest {
	t.Helper()
	mails := make([]string, n)
	for i := range mails {
		mails[i] = plainMail(fmt.Sprintf("m%d", i+1), "Newsletter")
	}
	e := newEmailScanTest(t, mails...)
	e.svc.autoResume = true
	e.routeBySubject(map[string]string{"Newsletter": emailRouteNone, "Contract": emailRouteEntry})
	return e
}

func (e *emailScanTest) replaceMail(uid uint32, raw string) {
	e.imap.configure(func(f *fakeIMAP) { f.folders["Orders"][uid] = []byte(strings.ReplaceAll(raw, "\n", "\r\n")) })
}

func assertDueAt(t *testing.T, e *emailScanTest, a LedgerEmailAccount, wantSoon bool) {
	t.Helper()
	if got := accountDue(a, a.LastScanAttemptAt.Add(emailScanResumeDelay), e.scheduler().interval); got != wantSoon {
		t.Errorf("due after the resume delay = %v, want %v", got, wantSoon)
	}
}

func assertAnchor(t *testing.T, a LedgerEmailAccount, want uint32) {
	t.Helper()
	var got uint32
	if a.ScanAnchor != nil {
		got = a.ScanAnchor.UID
	}
	if got != want {
		t.Errorf("anchor = %d, want %d", got, want)
	}
}

func TestScanCap_WorksThroughTheListingOldestFirst(t *testing.T) {
	e := newPagedScanTest(t, 300)

	first := e.background(t)
	if got := e.fetchedHeaders(); !slices.Equal(got, uidRange(1, 250)) {
		t.Fatalf("first scan listed %d messages (%v…), want uid 1 to 250", len(got), got[:min(len(got), 3)])
	}
	assertAnchor(t, first, 0)
	if first.LastScanAt != nil || first.ScanCursor == nil || *first.ScanCursor != (emailScanCursor{UIDValidity: 1, UID: 250}) {
		t.Fatalf("after the first page: LastScanAt = %v, cursor = %+v", first.LastScanAt, first.ScanCursor)
	}
	assertDueAt(t, e, first, true)
	if !strings.Contains(first.LastScanStatusMessage, "more messages follow") {
		t.Errorf("status = %q", first.LastScanStatusMessage)
	}
	if st := scanStatus(t, e.svc, e.account.ID); st.State != EmailScanStatePartial || !st.More || !st.Resumes || len(st.Warnings) != 0 {
		t.Errorf("scan status = %+v", st)
	}

	second := e.background(t)
	if got := e.fetchedHeaders(); !slices.Equal(got, uidRange(1, 300)) {
		t.Fatalf("both scans listed %d messages, want each of the 300 once", len(got))
	}
	assertAnchor(t, second, 300)
	if second.LastScanAt == nil || second.ScanCursor != nil || second.ScanResumePending {
		t.Errorf("after the last page: %+v", second)
	}
	if st := scanStatus(t, e.svc, e.account.ID); st.State != EmailScanStateDone || st.More || st.RoutedOut != 50 {
		t.Errorf("scan status = %+v", st)
	}
}

func TestScanCap_ManualAndScheduledScansShareTheCursor(t *testing.T) {
	e := newPagedScanTest(t, 520)
	first := e.manual(t)
	if first.ScanCursor == nil || first.ScanCursor.UID != 250 || first.LastScanAt != nil || !first.ScanResumePending ||
		!strings.Contains(first.LastScanStatusMessage, "more messages follow") {
		t.Fatalf("after the manual scan: %+v", first)
	}
	if second := e.background(t); second.ScanCursor == nil || second.ScanCursor.UID != 500 || second.LastScanAt != nil {
		t.Fatalf("after the scheduled scan: %+v", second)
	}
	if last := e.manual(t); last.ScanCursor != nil || last.LastScanAt == nil || last.ScanResumePending {
		t.Fatalf("after the last scan: %+v", last)
	}
	if got := e.fetchedHeaders(); !slices.Equal(got, uidRange(1, 520)) {
		t.Errorf("listed %d messages, want each of the 520 once", len(got))
	}
}

func TestScanCap_SkippedMessageOfAnEarlierPageHoldsTheAnchor(t *testing.T) {
	e := newPagedScanTest(t, 300)
	e.replaceMail(7, plainMail("m7", "Contract"))
	down := llmtest.Error(&llm.APIError{StatusCode: 503})
	e.pushClassification(down)

	first := e.background(t)
	if first.ScanCursor == nil || first.ScanCursor.Hold != 7 || first.LastScanAt != nil {
		t.Fatalf("after the first page: %+v, cursor %+v", first, first.ScanCursor)
	}
	assertDueAt(t, e, first, true)

	// the second page alone is clean
	second := e.background(t)
	assertAnchor(t, second, 6)
	if second.LastScanAt != nil || second.ScanCursor != nil {
		t.Fatalf("after the last page: LastScanAt = %v, cursor = %+v; want the anchor held and a new round", second.LastScanAt, second.ScanCursor)
	}
	assertDueAt(t, e, second, false)
	if !strings.Contains(second.LastScanStatusMessage, "skipped earlier are retried on the next run") {
		t.Errorf("status = %q", second.LastScanStatusMessage)
	}
	if st := scanStatus(t, e.svc, e.account.ID); st.State != EmailScanStatePartial || st.More || st.Resumes {
		t.Errorf("scan status = %+v", st)
	}

	// the next round reaches the message again and completes
	e.pushClassification(noneClassification())
	e.background(t)
	last := e.background(t)
	if last.LastScanAt == nil || last.ScanCursor != nil || len(e.pending(t)) != 1 {
		t.Errorf("after the second round: %+v, drafts = %d", last, len(e.pending(t)))
	}
	assertAnchor(t, last, 300)
}

func TestScanCap_PermanentlySkippedMessageIsNoHotLoop(t *testing.T) {
	e := newPagedScanTest(t, 300)
	e.replaceMail(7, plainMail("m7", "Contract"))
	for round := range 3 {
		e.pushClassification(llmtest.Error(&llm.APIError{StatusCode: 503}))
		assertDueAt(t, e, e.background(t), true)
		end := e.background(t)
		assertDueAt(t, e, end, false)
		if end.LastScanAt != nil || end.ScanCursor != nil {
			t.Fatalf("round %d: %+v", round, end)
		}
	}
}

func TestScanCap_SkippedMessageOfTheLastPageHoldsTheAnchor(t *testing.T) {
	e := newPagedScanTest(t, 300)
	e.replaceMail(280, plainMail("m280", "Contract"))
	e.pushClassification(llmtest.Error(&llm.APIError{StatusCode: 503}))
	e.background(t)
	last := e.background(t)
	if last.LastScanAt != nil || last.ScanCursor != nil || !strings.Contains(last.LastScanStatusMessage, "1 skipped and retried on the next run") {
		t.Errorf("account = %+v", last)
	}
	assertAnchor(t, last, 279)
	assertDueAt(t, e, last, false)
}

func TestScanCap_PartialScanRepeatsThePage(t *testing.T) {
	down := &llm.APIError{StatusCode: 503}
	t.Run("repeated LLM failures", func(t *testing.T) {
		e := newPagedScanTest(t, 300)
		e.failRouting(down, down, down)
		if got := e.background(t); got.ScanCursor != nil || got.LastScanAt != nil || !got.ScanResumePending {
			t.Fatalf("after the failed first page: %+v", got)
		}
		cursor := e.background(t).ScanCursor
		if cursor == nil || cursor.UID != 250 || cursor.Hold != 0 {
			t.Fatalf("cursor = %+v, want the repeated page to be clean", cursor)
		}
		for uid := uint32(251); uid <= 253; uid++ {
			e.replaceMail(uid, plainMail(fmt.Sprintf("m%d", uid), "Contract"))
			e.pushClassification(llmtest.Error(down))
		}
		if got := e.background(t); got.ScanCursor == nil || *got.ScanCursor != *cursor || got.LastScanAt != nil {
			t.Fatalf("after the failed second page: %+v, cursor %+v", got, got.ScanCursor)
		}
	})
	t.Run("dropped connection", func(t *testing.T) {
		e := newPagedScanTest(t, 300)
		cursor := *e.background(t).ScanCursor
		e.imap.set(e.imap.dropOnHeader, 260)
		got := e.background(t)
		if got.ScanCursor == nil || *got.ScanCursor != cursor || got.LastScanAt != nil {
			t.Fatalf("account = %+v, cursor %+v", got, got.ScanCursor)
		}
	})
	t.Run("unreachable server", func(t *testing.T) {
		e := newPagedScanTest(t, 300)
		cursor := *e.background(t).ScanCursor
		e.imap.ln.Close()
		if got := e.background(t); got.ScanCursor == nil || *got.ScanCursor != cursor {
			t.Fatalf("cursor = %+v", got.ScanCursor)
		}
	})
	t.Run("time limit", func(t *testing.T) {
		old := emailScanTimeout
		t.Cleanup(func() { emailScanTimeout = old })
		e := newPagedScanTest(t, 300)
		cursor := *e.background(t).ScanCursor
		e.replaceMail(290, plainMail("m290", "Order"))
		e.order = func(llm.Request) (json.RawMessage, error) {
			time.Sleep(700 * time.Millisecond)
			return nil, context.DeadlineExceeded
		}
		emailScanTimeout = 500 * time.Millisecond
		got := e.background(t)
		if got.ScanCursor == nil || *got.ScanCursor != cursor || got.LastScanAt != nil || !got.ScanResumePending {
			t.Fatalf("account = %+v, cursor %+v", got, got.ScanCursor)
		}
	})
}

func TestScanCap_ChangedUIDValidityStartsOver(t *testing.T) {
	e := newPagedScanTest(t, 300)
	e.modify(t, func(a *LedgerEmailAccount) {
		a.ScanCursor = &emailScanCursor{UIDValidity: 1, UID: 290, Hold: 20}
	})
	e.imap.configure(func(f *fakeIMAP) { f.uidValidity = 2 })
	got := e.background(t)
	if got.ScanCursor == nil || *got.ScanCursor != (emailScanCursor{UIDValidity: 2, UID: 250}) {
		t.Fatalf("cursor = %+v, want the first page of the new numbering", got.ScanCursor)
	}
	if got := e.background(t); got.LastScanAt == nil || got.ScanCursor != nil {
		t.Errorf("account = %+v", got)
	}

	// also when the scan with the new numbering does not finish its page
	e.modify(t, func(a *LedgerEmailAccount) { a.ScanCursor = &emailScanCursor{UIDValidity: 1, UID: 290} })
	e.imap.set(e.imap.dropOnHeader, 1)
	if got := e.background(t); got.ScanCursor != nil {
		t.Errorf("stale cursor kept: %+v", got.ScanCursor)
	}
}

func TestScanCap_RemainingMessagesGoneEndsTheRound(t *testing.T) {
	e := newPagedScanTest(t, 260)
	e.background(t)
	e.imap.configure(func(f *fakeIMAP) {
		for uid := uint32(251); uid <= 260; uid++ {
			delete(f.folders["Orders"], uid)
		}
	})
	if got := e.background(t); got.LastScanAt == nil || got.ScanCursor != nil {
		t.Errorf("account = %+v", got)
	}
}

// A mail moved into the folder keeps its arrival date, which can be far
// before the last scan.
func TestScan_MailFiledLongAfterItsArrivalIsProcessed(t *testing.T) {
	e := newPagedScanTest(t, 3)
	if got := e.background(t); got.LastScanAt == nil {
		t.Fatalf("first scan is incomplete: %+v", got)
	}
	uid := e.imap.file("Orders", plainMail("late", "Contract"), time.Now().AddDate(0, 0, -30))
	e.pushClassification(noneClassification())
	e.background(t)
	if got := e.fetchedHeaders(); !slices.Contains(got, uid) || len(e.pending(t)) != 1 {
		t.Fatalf("listed %v, drafts = %d; want uid %d processed", got, len(e.pending(t)), uid)
	}
	assertAnchor(t, e.stored(t), uid)
	// the start date stays the lower bound
	old := e.imap.file("Orders", plainMail("old", "Contract"), time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC))
	e.background(t)
	if got := e.fetchedHeaders(); slices.Contains(got, old) {
		t.Errorf("listed %v, want uid %d left out", got, old)
	}
}

// Nothing new: n:* still answers the last message, which is not listed again.
func TestScan_NothingAboveTheAnchor(t *testing.T) {
	e := newPagedScanTest(t, 3)
	e.background(t)
	got := e.background(t)
	assertAnchor(t, got, 3)
	if sent := e.imap.sent("UID SEARCH"); sent[len(sent)-1] != "UID SEARCH UID 4:* SINCE 1-Jan-2026" {
		t.Errorf("searches = %q", sent)
	}
	if headers := e.fetchedHeaders(); !slices.Equal(headers, uidRange(1, 3)) || got.LastScanAt == nil {
		t.Errorf("listed %v, account = %+v", headers, got)
	}
	// an empty folder keeps the anchor
	e.imap.configure(func(f *fakeIMAP) { clear(f.folders["Orders"]) })
	assertAnchor(t, e.background(t), 3)
}

// An account from before the anchor, and a folder with new UIDs, are listed
// in full once; what was handled before is not handled twice.
func TestScan_FullPassRepeatsNoResult(t *testing.T) {
	for name, change := range map[string]func(*emailScanTest){
		"no anchor yet": func(e *emailScanTest) { e.modify(t, func(a *LedgerEmailAccount) { a.ScanAnchor = nil }) },
		"new UIDVALIDITY": func(e *emailScanTest) {
			e.imap.configure(func(f *fakeIMAP) { f.uidValidity = 2 })
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newPagedScanTest(t, 3)
			e.replaceMail(2, plainMail("m2", "Contract"))
			e.pushClassification(noneClassification())
			e.background(t)
			change(e)
			calls := len(e.llm.Requests())
			got := e.background(t)
			assertAnchor(t, got, 3)
			if headers := e.fetchedHeaders(); len(headers) != 6 {
				t.Errorf("listed %v, want all 3 twice", headers)
			}
			if n := len(e.llm.Requests()); n != calls || len(e.pending(t)) != 1 {
				t.Errorf("LLM calls %d -> %d, drafts = %d; want nothing repeated", calls, n, len(e.pending(t)))
			}
		})
	}
}

func TestScan_RefusedHeaderHoldsTheAnchor(t *testing.T) {
	e := newPagedScanTest(t, 5)
	e.imap.set(e.imap.rejectHeader, 3)
	for i := 1; i < maxFetchRejections; i++ {
		assertAnchor(t, e.background(t), 2)
	}
	assertAnchor(t, e.background(t), 5)
}

func TestScan_NoAnchorWithoutUIDValidity(t *testing.T) {
	e := newPagedScanTest(t, 3)
	e.imap.configure(func(f *fakeIMAP) { f.uidValidity = 0 })
	assertAnchor(t, e.background(t), 0)
}

// The markers of handled messages are not exported, so the anchor has to be.
func TestExport_KeepsTheScanAnchor(t *testing.T) {
	e := newPagedScanTest(t, 3)
	e.background(t)
	data, err := (&Module{store: e.store}).ExportSection(t.Context(), testUserID)
	if err != nil {
		t.Fatal(err)
	}
	var section struct {
		EmailAccounts []exportedEmailAccount `json:"emailAccounts"`
	}
	if err := json.Unmarshal(data, &section); err != nil || len(section.EmailAccounts) != 1 {
		t.Fatalf("section: %v, %+v", err, section)
	}
	restored, err := validImportedEmailAccount(section.EmailAccounts[0])
	if err != nil {
		t.Fatal(err)
	}
	assertAnchor(t, restored, 3)
}

// markedByUID gives the account a marker and a counter keyed by UID and
// ones keyed by Message-ID.
func (e *emailScanTest) markByUID(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if err := e.store.MarkLedgerEmailsSeen(ctx, testUserID, e.account.ID, EmailSeenUnreadable, "uid:4"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkLedgerEmailsSeen(ctx, testUserID, e.account.ID, EmailSeenNotOrder, "<seen@example.org>"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"uid:5", "<refused@example.org>"} {
		if _, err := e.store.RecordLedgerEmailRejection(ctx, testUserID, e.account.ID, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.RecordLedgerEmailRoutes(ctx, testUserID, e.account.ID, []emailRouted{{emailProcessed{Key: "<open@example.org>"}, emailRouteEntry}}); err != nil {
		t.Fatal(err)
	}
}

func (e *emailScanTest) assertMarkers(t *testing.T, wantUID bool) {
	t.Helper()
	want := 0
	if wantUID {
		want = 1
	}
	if seen, rejected := keysWith(t, e.stores, "/idx/eseen/"+e.account.ID.String()+"/uid:"), keysWith(t, e.stores, "/idx/erej/"+e.account.ID.String()+"/uid:"); seen != want || rejected != want {
		t.Errorf("uid markers = %d, counters = %d; want %d each", seen, rejected, want)
	}
	if e.seenReason(t, "<seen@example.org>") != EmailSeenNotOrder || e.seenReason(t, "<open@example.org>") != EmailSeenRoutedOut {
		t.Error("a Message-ID marker is gone")
	}
	if keysWith(t, e.stores, "/idx/erej/"+e.account.ID.String()+"/<refused@example.org>") != 1 {
		t.Error("a Message-ID counter is gone")
	}
	if r, found := e.routeOf(t, "<open@example.org>"); !found || !r.Open.Entry {
		t.Errorf("open route = %+v, %v", r, found)
	}
}

func TestUpdateEmailAccount_AnchorReset(t *testing.T) {
	sinceStart := "UID SEARCH SINCE 1-Jan-2026"
	tests := []struct {
		name      string
		change    map[string]any
		wantReset bool
		wantDue   bool
		wantUID   bool // the UID markers survive
		search    string
	}{
		{"folder", map[string]any{"folder": "Done"}, true, true, false, sinceStart},
		{"username", map[string]any{"username": "other"}, true, true, false, sinceStart},
		{"host", map[string]any{"imapHost": "localhost"}, true, true, false, sinceStart},
		{"port", map[string]any{"imapPort": 1}, true, true, false, ""},
		{"earlier scanSince", map[string]any{"scanSince": "2025-12-01"}, true, true, false, "UID SEARCH SINCE 1-Dec-2025"},
		{"later scanSince", map[string]any{"scanSince": "2026-02-01"}, false, false, true, ""},
		{"security", map[string]any{"security": "starttls"}, false, true, true, ""},
		{"password", map[string]any{"password": "secret"}, false, true, true, ""},
		{"name", map[string]any{"name": "Renamed"}, false, false, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEmailScanTest(t)
			last, cursor := time.Now().UTC().Add(-time.Hour), emailScanCursor{UIDValidity: 1, UID: 9, Hold: 4}
			e.modify(t, func(a *LedgerEmailAccount) {
				a.LastScanAt, a.LastScanAttemptAt, a.ScanCursor, a.ScanResumePending = &last, &last, &cursor, true
				a.ScanAnchor = &emailScanAnchor{UIDValidity: 1, UID: 3}
			})
			e.markByUID(t)

			got := e.update(t, tt.change)
			if reset := got.LastScanAt == nil && got.ScanCursor == nil; reset != tt.wantReset {
				t.Errorf("reset = %v (LastScanAt %v, cursor %+v), want %v", reset, got.LastScanAt, got.ScanCursor, tt.wantReset)
			}
			if !tt.wantReset && (got.LastScanAt == nil || !got.LastScanAt.Equal(last) || got.ScanCursor == nil || *got.ScanCursor != cursor) {
				t.Errorf("anchor or cursor changed: %v, %+v", got.LastScanAt, got.ScanCursor)
			}
			wantAnchor := uint32(3)
			if tt.wantReset {
				wantAnchor = 0
			}
			assertAnchor(t, got, wantAnchor)
			if due := got.LastScanAttemptAt == nil && !got.ScanResumePending; due != tt.wantDue {
				t.Errorf("made due = %v, want %v", due, tt.wantDue)
			}
			e.assertMarkers(t, tt.wantUID)
			if tt.search != "" {
				e.background(t)
				if sent := e.imap.sent("UID SEARCH"); len(sent) != 1 || sent[0] != tt.search {
					t.Errorf("searches = %q, want %q", sent, tt.search)
				}
			}
		})
	}
}

// A scan that started before an edit must not write its anchor, cursor or
// UID markers over the reset.
func TestScan_EditDuringTheScanWins(t *testing.T) {
	for name, start := range map[string]func(*emailScanTest, *testing.T) LedgerEmailAccount{
		"scheduled": (*emailScanTest).background, "manual": (*emailScanTest).manual,
	} {
		for _, tt := range []struct {
			name   string
			mails  int
			change map[string]any
			reset  bool
		}{
			{"folder, complete scan", 1, map[string]any{"folder": "Done"}, true},
			{"folder, cut listing", 300, map[string]any{"folder": "Done"}, true},
			{"earlier scanSince, cut listing", 300, map[string]any{"scanSince": "2025-12-01"}, true},
			{"later scanSince, cut listing", 300, map[string]any{"scanSince": "2026-02-01"}, false},
			{"security, complete scan", 1, map[string]any{"security": "tls"}, false},
		} {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				e := newPagedScanTest(t, tt.mails)
				e.markByUID(t)
				var once sync.Once
				e.route = func(routeLine) string {
					once.Do(func() {
						e.update(t, tt.change)
						// what the running scan still learns about the old folder
						if _, err := e.store.RecordLedgerEmailRejection(context.Background(), testUserID, e.account.ID, "uid:5"); err != nil {
							t.Error(err)
						}
					})
					return emailRouteNone
				}
				got := start(e, t)
				if tt.reset {
					if got.LastScanAt != nil || got.ScanCursor != nil || got.ScanAnchor != nil || got.LastScanAttemptAt != nil || got.ScanResumePending {
						t.Errorf("the old scan wrote over the reset: %+v, cursor %+v", got, got.ScanCursor)
					}
				} else if (got.LastScanAt != nil) != (tt.mails == 1) || (got.ScanCursor != nil) != (tt.mails > 1) || got.LastScanAttemptAt == nil {
					t.Errorf("the scan outcome is lost: %+v, cursor %+v", got, got.ScanCursor)
				}
				if tt.reset {
					e.assertMarkers(t, false)
				}
				if got.LastScanStatusMessage == "" {
					t.Error("no status message")
				}
			})
		}
	}
}

func TestScanStatus_SurvivesARestart(t *testing.T) {
	e := newEmailScanTest(t, plainMail("bill", "Contract"), plainMail("news", "Newsletter"))
	e.routeBySubject(map[string]string{"Newsletter": emailRouteNone, "Contract": emailRouteEntry})
	e.pushClassification(noneClassification())
	e.background(t)
	want := scanStatus(t, e.svc, e.account.ID)
	if want.State != EmailScanStateDone || want.DraftsCreated != 1 || want.RoutedOut != 1 || want.Trigger != EmailScanTriggerScheduled {
		t.Fatalf("status = %+v", want)
	}

	restarted := NewEmailService(e.store, e.llm, nil, nil)
	got := scanStatus(t, restarted, e.account.ID)
	if got.State != want.State || got.DraftsCreated != 1 || got.RoutedOut != 1 || got.EmailsScanned != 2 || got.Warnings == nil ||
		got.FinishedAt == nil || !got.FinishedAt.Equal(*want.FinishedAt) || got.StartedAt == nil {
		t.Errorf("status after the restart = %+v, want %+v", got, want)
	}

	// without the scheduler nothing continues a cut scan
	st := want
	st.State, st.More, st.Resumes = EmailScanStatePartial, true, true
	if err := e.store.FinishLedgerEmailScan(context.Background(), testUserID, e.stored(t), st); err != nil {
		t.Fatal(err)
	}
	if got := scanStatus(t, restarted, e.account.ID); !got.More || got.Resumes {
		t.Errorf("status without the scheduler = %+v", got)
	}

	if err := e.store.DeleteLedgerEmailAccount(context.Background(), testUserID, e.account.ID); err != nil {
		t.Fatal(err)
	}
	// a scan that outlives its account stores nothing
	if err := e.store.FinishLedgerEmailScan(context.Background(), testUserID, e.account, st); err != nil {
		t.Fatal(err)
	}
	if n := keysWith(t, e.stores, "/escan/"); n != 0 {
		t.Errorf("%d scan status key(s) of the deleted account", n)
	}
}

func TestScan_ShutdownIsStoredAsInterrupted(t *testing.T) {
	for _, trigger := range []string{EmailScanTriggerManual, EmailScanTriggerScheduled} {
		t.Run(trigger, func(t *testing.T) {
			e := newPagedScanTest(t, 300)
			e.background(t)
			before := e.stored(t)
			ctx, cancel := context.WithCancel(context.Background())
			e.route = func(routeLine) string { cancel(); return emailRouteNone }

			var wg sync.WaitGroup
			e.svc.SetBackground(ctx, &wg)
			if trigger == EmailScanTriggerManual {
				if _, err := e.svc.StartScan(testUserID, before, []byte(resumeTestKey)); err != nil {
					t.Fatal(err)
				}
			} else {
				wg.Go(func() { e.scheduler().scanAccount(ctx, testUserID, before) })
			}
			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the scan did not end with the background context")
			}

			st := scanStatus(t, NewEmailService(e.store, e.llm, nil, nil), e.account.ID)
			if st.State != EmailScanStateFailed || st.Error != "interrupted" || st.Trigger != trigger || st.Resumes {
				t.Errorf("stored status = %+v", st)
			}
			if got := e.stored(t); got.LastScanAt != nil || got.ScanCursor == nil || *got.ScanCursor != *before.ScanCursor {
				t.Errorf("account = %+v, cursor %+v", got, got.ScanCursor)
			}
		})
	}
}

func TestExport_HasNoScanCursorOrStatus(t *testing.T) {
	e := newPagedScanTest(t, 251)
	if got := e.background(t); got.ScanCursor == nil {
		t.Fatal("no cursor stored")
	}
	data, err := (&Module{store: e.store}).ExportSection(t.Context(), testUserID)
	if err != nil {
		t.Fatal(err)
	}
	for _, internal := range []string{"ursor", "uidValidity", "emailsScanned"} {
		if strings.Contains(string(data), internal) {
			t.Errorf("export contains %q", internal)
		}
	}
}
