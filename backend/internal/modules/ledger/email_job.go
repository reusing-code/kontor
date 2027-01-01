package ledger

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	EmailScanStateIdle    = "idle"
	EmailScanStateRunning = "running"
	EmailScanStateDone    = "done"
	EmailScanStatePartial = "partial"
	EmailScanStateFailed  = "failed"

	EmailScanTriggerManual    = "manual"
	EmailScanTriggerScheduled = "scheduled"
	EmailScanTriggerUpload    = "upload"

	scanTimeLimitWarning = "scan stopped at the time limit"
	scanInterruptedText  = "interrupted"
)

// emailScanResumeDelay is how long after a partial scan (time limit, repeated
// LLM failures, more messages than one scan lists) the scheduler continues it.
// A variable so tests can shorten it.
var emailScanResumeDelay = 5 * time.Minute

// LedgerEmailScanStatus is the running or last finished scan of an account.
// The last finished one is stored (escan/{accountId}), a running one is kept
// in memory only.
type LedgerEmailScanStatus struct {
	State         string     `json:"state"`
	Trigger       string     `json:"trigger,omitempty"`
	StartedAt     *time.Time `json:"startedAt,omitempty"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	EmailsScanned int        `json:"emailsScanned"`
	OrdersNew     int        `json:"ordersNew"`
	OrdersLinked  int        `json:"ordersLinked"`
	DraftsCreated int        `json:"draftsCreated"`
	RoutedOut     int        `json:"routedOut"`
	Skipped       int        `json:"skipped"`
	Warnings      []string   `json:"warnings"`
	Error         string     `json:"error,omitempty"`
	// More: the folder has more messages, which the next scan lists.
	More bool `json:"more,omitempty"`
	// Resumes is set when the scheduler continues a partial scan shortly.
	Resumes bool `json:"resumes,omitempty"`
}

func (st *LedgerEmailScanStatus) setCounts(result LedgerEmailScanResult) {
	st.EmailsScanned = result.EmailsScanned
	st.OrdersNew = result.OrdersNew
	st.OrdersLinked = result.OrdersLinked
	st.DraftsCreated = result.DraftsCreated
	st.RoutedOut = result.RoutedOut
	st.Skipped = result.Skipped
	st.More = result.More
	st.Warnings = append([]string{}, result.Warnings...)
}

// SetBackground bounds manual scan jobs by the server's lifetime and starts
// them on wg, which shutdown waits for.
func (s *EmailService) SetBackground(ctx context.Context, wg *sync.WaitGroup) {
	s.actions.setBackground(ctx, wg)
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	s.baseCtx, s.wg = ctx, wg
}

// ScanStatus returns the running or last finished scan of an account; after
// a restart that is the stored one.
func (s *EmailService) ScanStatus(ctx context.Context, userID string, id uuid.UUID) (LedgerEmailScanStatus, error) {
	s.scanMu.Lock()
	st, ok := s.scans[id]
	s.scanMu.Unlock()
	if ok {
		st.Warnings = slices.Clone(st.Warnings)
		return st, nil
	}
	st, found, err := s.store.GetLedgerEmailScanStatus(ctx, userID, id)
	if err != nil {
		return LedgerEmailScanStatus{}, err
	}
	if !found {
		return LedgerEmailScanStatus{State: EmailScanStateIdle, Warnings: []string{}}, nil
	}
	st.Resumes = st.Resumes && s.autoResume
	return st, nil
}

// beginScan takes the account's scan slot. One scan per account at a time, so
// a manual and a scheduled scan cannot extract the same messages twice.
func (s *EmailService) beginScan(id uuid.UUID, trigger string) (LedgerEmailScanStatus, bool) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.scans[id].State == EmailScanStateRunning {
		return LedgerEmailScanStatus{}, false
	}
	now := time.Now().UTC()
	st := LedgerEmailScanStatus{State: EmailScanStateRunning, Trigger: trigger, StartedAt: &now, Warnings: []string{}}
	s.scans[id] = st
	return st, true
}

// publishScan makes the progress of a running scan visible.
func (s *EmailService) publishScan(id uuid.UUID, result *LedgerEmailScanResult) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	st, ok := s.scans[id]
	if !ok || st.State != EmailScanStateRunning {
		return
	}
	st.setCounts(*result)
	s.scans[id] = st
}

// endScan stores the outcome and frees the account's scan slot. account is
// the one the scan started with.
func (s *EmailService) endScan(ctx context.Context, userID string, account LedgerEmailAccount, result LedgerEmailScanResult, err error) {
	s.scanMu.Lock()
	st := s.scans[account.ID]
	s.scanMu.Unlock()
	s.finishStatus(ctx, &st, result, err)
	if err := s.store.FinishLedgerEmailScan(ctx, userID, account, st); err != nil {
		s.logger.Error("storing email scan status", "userID", userID, "accountID", account.ID, "error", err)
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	s.scans[account.ID] = st
}

func (s *EmailService) finishStatus(ctx context.Context, st *LedgerEmailScanStatus, result LedgerEmailScanResult, err error) {
	timedOut := scanTimedOut(ctx, err)
	now := time.Now().UTC()
	st.FinishedAt = &now
	st.setCounts(result)
	switch {
	case timedOut:
		st.State = EmailScanStatePartial
		if !slices.Contains(st.Warnings, scanTimeLimitWarning) {
			st.Warnings = append(st.Warnings, scanTimeLimitWarning)
		}
	case scanInterrupted(ctx, err):
		st.State = EmailScanStateFailed
		st.Error = scanInterruptedText
	case err != nil:
		st.State = EmailScanStateFailed
		st.Error = scanErrorText(err)
	case !result.Complete():
		st.State = EmailScanStatePartial
	default:
		st.State = EmailScanStateDone
	}
	st.Resumes = s.autoResume && st.Trigger != EmailScanTriggerUpload && scanResumesSoon(result, err, timedOut)
}

// scanTimedOut reports whether the scan ended at its own time limit.
func scanTimedOut(ctx context.Context, err error) bool {
	return err != nil && errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil
}

// scanInterrupted reports whether the shutdown of the server cut the scan.
func scanInterrupted(ctx context.Context, err error) bool {
	return err != nil && errors.Is(ctx.Err(), context.Canceled)
}

// scanResumesSoon reports whether a scan stopped with work left that a prompt
// rerun can pick up: at the time limit, after repeated LLM failures or with
// more messages to list.
func scanResumesSoon(result LedgerEmailScanResult, err error, timedOut bool) bool {
	return timedOut || (err == nil && (result.Partial || result.More))
}

// imapFailureText replaces an IMAP error for the user: the error carries
// dial errors and the server's own text, which the client must not see.
const imapFailureText = "the connection to the mail server failed"

// scanErrorText is the failure as shown to the user; unexpected errors stay in
// the log.
func scanErrorText(err error) string {
	switch {
	case errors.Is(err, ErrIMAP):
		return imapFailureText
	case errors.Is(err, ErrEmailLLMDisabled), errors.Is(err, ErrEmailFolderMissing):
		return err.Error()
	case errors.Is(err, context.Canceled):
		return scanInterruptedText
	case errors.Is(err, context.DeadlineExceeded):
		return "scan timed out"
	default:
		return "internal error"
	}
}

// StartScan starts an IMAP scan of the account as a background job and
// returns its initial status. The job is bounded by emailScanTimeout and the
// server's lifetime, not by the request that started it.
func (s *EmailService) StartScan(userID string, account LedgerEmailAccount, encryptionKey []byte) (LedgerEmailScanStatus, error) {
	if err := s.CanScan(account, true); err != nil {
		return LedgerEmailScanStatus{}, err
	}
	password, err := accountPassword(account, encryptionKey)
	if errors.Is(err, ErrEmailPasswordMissing) {
		return LedgerEmailScanStatus{}, err
	}
	if err != nil {
		return LedgerEmailScanStatus{}, fmt.Errorf("decrypting email password: %w", err)
	}
	status, ok := s.beginScan(account.ID, EmailScanTriggerManual)
	if !ok {
		return LedgerEmailScanStatus{}, ErrEmailScanRunning
	}
	s.scanMu.Lock()
	base, wg := s.baseCtx, s.wg
	s.scanMu.Unlock()
	wg.Go(func() {
		ctx, cancel := context.WithTimeout(base, emailScanTimeout)
		defer cancel()
		_, _ = s.runScan(ctx, userID, account, password, func(result LedgerEmailScanResult, err error) {
			s.recordManualScan(ctx, userID, account, result, err)
		})
	})
	return status, nil
}

// runScan scans the folder while the caller holds the account's scan slot.
// record runs before the slot is freed, so whoever sees the scan finished
// also sees what record wrote.
func (s *EmailService) runScan(ctx context.Context, userID string, account LedgerEmailAccount, password string, record func(LedgerEmailScanResult, error)) (LedgerEmailScanResult, error) {
	result, err := s.scanFolder(ctx, userID, account, password)
	if record != nil {
		record(result, err)
	}
	s.endScan(ctx, userID, account, result, err)
	return result, err
}

func (s *EmailService) recordManualScan(ctx context.Context, userID string, account LedgerEmailAccount, result LedgerEmailScanResult, err error) {
	timedOut := scanTimedOut(ctx, err)
	attrs := []any{
		"userID", userID, "accountID", account.ID,
		"emailsScanned", result.EmailsScanned, "ordersNew", result.OrdersNew, "ordersLinked", result.OrdersLinked,
		"draftsCreated", result.DraftsCreated, "routedOut", result.RoutedOut,
	}
	now := time.Now().UTC()
	state := LedgerEmailScanState{AttemptedAt: &now, Resume: scanResumesSoon(result, err, timedOut), Scanned: &account, Cursor: result.cursor, Anchor: result.anchor}
	switch {
	case timedOut:
		result.Partial = true
		state.Status = manualScanStatus(account.Folder, false, result)
		s.logger.Info("manual mailbox scan timed out", attrs...)
	case scanInterrupted(ctx, err):
		s.logger.Debug("manual mailbox scan interrupted by shutdown", attrs...)
		return
	case err != nil:
		state.Status = fmt.Sprintf("Scan of folder %q failed: %s", account.Folder, scanErrorText(err))
		s.logger.Error("manual mailbox scan failed", append(attrs, "error", err)...)
	default:
		state.Status = manualScanStatus(account.Folder, false, result)
		if result.Complete() {
			state.CompletedAt = &now
		}
		s.logger.Info("manual mailbox scan finished", append(attrs, "partial", result.Partial, "skipped", result.Skipped)...)
	}
	if err := s.store.SetLedgerEmailAccountScanState(context.WithoutCancel(ctx), userID, account.ID, state); err != nil {
		s.logger.Error("updating email account after scan", "userID", userID, "accountID", account.ID, "error", err)
	}
}

func manualScanStatus(folder string, isUpload bool, result LedgerEmailScanResult) string {
	status := "Processed uploaded email messages"
	if !isUpload {
		status = fmt.Sprintf("Scanned folder %q via IMAP", folder)
	}
	switch {
	case result.More:
		status += fmt.Sprintf(" (more messages follow, %d warnings)", len(result.Warnings))
	case !result.Complete():
		status += fmt.Sprintf(" (incomplete, %d warnings)", len(result.Warnings))
	}
	return status
}
