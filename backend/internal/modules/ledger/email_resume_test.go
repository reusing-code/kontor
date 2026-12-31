package ledger

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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
	st.State, st.Resumes = EmailScanStatePartial, true
	if err := e.store.FinishLedgerEmailScan(context.Background(), testUserID, e.account.ID, st); err != nil {
		t.Fatal(err)
	}
	if got := scanStatus(t, restarted, e.account.ID); got.State != EmailScanStatePartial || got.Resumes {
		t.Errorf("status without the scheduler = %+v", got)
	}

	if err := e.store.DeleteLedgerEmailAccount(context.Background(), testUserID, e.account.ID); err != nil {
		t.Fatal(err)
	}
	// a scan that outlives its account stores nothing
	if err := e.store.FinishLedgerEmailScan(context.Background(), testUserID, e.account.ID, st); err != nil {
		t.Fatal(err)
	}
	if n := keysWith(t, e.stores, "/escan/"); n != 0 {
		t.Errorf("%d scan status key(s) of the deleted account", n)
	}
}

func TestScan_ShutdownIsStoredAsInterrupted(t *testing.T) {
	for _, trigger := range []string{EmailScanTriggerManual, EmailScanTriggerScheduled} {
		t.Run(trigger, func(t *testing.T) {
			mails := make([]string, emailRouteBatchSize+1)
			for i := range mails {
				mails[i] = plainMail(fmt.Sprintf("m%d", i), "Newsletter")
			}
			e := newEmailScanTest(t, mails...)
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
			if got := e.stored(t); got.LastScanAt != nil {
				t.Errorf("account = %+v", got)
			}
		})
	}
}
