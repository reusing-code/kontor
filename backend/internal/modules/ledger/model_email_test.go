package ledger

import (
	"strings"
	"testing"
)

func TestNormalizeEmailFolder(t *testing.T) {
	tests := []struct {
		name    string
		folder  string
		want    string
		wantErr string
	}{
		{"empty", "", "", "folder is required"},
		{"whitespace", "  \t ", "", "folder is required"},
		{"too long", strings.Repeat("ä", maxEmailFolderRunes+1), "", "folder is invalid"},
		{"max length", strings.Repeat("ä", maxEmailFolderRunes), strings.Repeat("ä", maxEmailFolderRunes), ""},
		{"newline inside", "Or\nders", "", "folder is invalid"},
		{"NUL inside", "Or\x00ders", "", "folder is invalid"},
		{"invalid utf-8", "Or\xffders", "", "folder is invalid"},
		{"inbox", "INBOX", "INBOX", ""},
		{"trimmed", "  INBOX ", "INBOX", ""},
		{"ampersand and space", "Rechnungen & Belege", "Rechnungen & Belege", ""},
		{"gmail", "[Gmail]/Bestellungen", "[Gmail]/Bestellungen", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeEmailFolder(tt.folder)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %q, err %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestEmailAccountInputsValidateFolder(t *testing.T) {
	create := LedgerEmailAccountInput{Name: "n", IMAPHost: "h", Username: "u", Password: "p", ScanSince: "2026-01-01"}
	if err := create.Validate(); err == nil || err.Error() != "folder is required" {
		t.Fatalf("create without folder: err = %v", err)
	}
	create.Folder = " Orders "
	if err := create.Validate(); err != nil || create.Folder != "Orders" {
		t.Fatalf("create: err = %v, folder = %q", err, create.Folder)
	}

	update := LedgerEmailAccountUpdateInput{Name: "n", IMAPHost: "h", Username: "u", ScanSince: "2026-01-01"}
	if err := update.Validate(); err == nil || err.Error() != "folder is required" {
		t.Fatalf("update without folder: err = %v", err)
	}
	update.Folder = "[Gmail]/Bestellungen"
	if err := update.Validate(); err != nil {
		t.Fatalf("update: %v", err)
	}
}

func TestEmailAccountInputsValidateProcessedActions(t *testing.T) {
	keep := EmailProcessedActions{ProcessedAction: EmailActionKeep}
	for _, tc := range []struct {
		name    string
		in      EmailProcessedActions
		want    EmailProcessedActions
		wantErr string
	}{
		{"default", EmailProcessedActions{}, keep, ""},
		{"move", EmailProcessedActions{ProcessedAction: "move", ProcessedFolder: " Done "}, EmailProcessedActions{ProcessedAction: "move", ProcessedFolder: "Done"}, ""},
		{"delete drops the target", EmailProcessedActions{ProcessedAction: "delete", ProcessedFolder: "Done"}, EmailProcessedActions{ProcessedAction: "delete"}, ""},
		{"keep drops the target", EmailProcessedActions{ProcessedAction: "keep", ProcessedFolder: "Done"}, keep, ""},
		{"unknown action", EmailProcessedActions{ProcessedAction: "archive"}, keep, "processedAction is invalid"},
		{"move without target", EmailProcessedActions{ProcessedAction: "move", ProcessedFolder: " "}, keep, "processedFolder is required"},
		{"move with control character", EmailProcessedActions{ProcessedAction: "move", ProcessedFolder: "Do\nne"}, keep, "processedFolder is invalid"},
		{"move into its own folder", EmailProcessedActions{ProcessedAction: "move", ProcessedFolder: "Orders"}, keep, "processedFolder must differ from folder"},
		{"move into the former drafts folder", EmailProcessedActions{ProcessedAction: "move", ProcessedFolder: "Kontor"},
			EmailProcessedActions{ProcessedAction: "move", ProcessedFolder: "Kontor"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			create := LedgerEmailAccountInput{Name: "n", IMAPHost: "h", Username: "u", Password: "p",
				ScanSince: "2026-01-01", Folder: "Orders", EmailProcessedActions: tc.in}
			update := LedgerEmailAccountUpdateInput{Name: "n", IMAPHost: "h", Username: "u",
				ScanSince: "2026-01-01", Folder: "Orders", EmailProcessedActions: tc.in}
			for _, got := range []struct {
				err     error
				actions EmailProcessedActions
			}{{create.Validate(), create.EmailProcessedActions}, {update.Validate(), update.EmailProcessedActions}} {
				if tc.wantErr != "" {
					if got.err == nil || got.err.Error() != tc.wantErr {
						t.Fatalf("err = %v, want %q", got.err, tc.wantErr)
					}
					continue
				}
				if got.err != nil || got.actions != tc.want {
					t.Fatalf("actions = %+v, err = %v; want %+v", got.actions, got.err, tc.want)
				}
			}
		})
	}
}

func TestLedgerEmailAccountProcessedAction(t *testing.T) {
	if action, target := (LedgerEmailAccount{Folder: "Orders"}).processedAction(); action != EmailActionKeep || target != "" {
		t.Errorf("action = %q, %q; want keep for an account stored before the setting existed", action, target)
	}
	if action, target := (LedgerEmailAccount{ProcessedAction: EmailActionMove, ProcessedFolder: "Done"}).processedAction(); action != EmailActionMove || target != "Done" {
		t.Errorf("action = %q, %q; want move, Done", action, target)
	}
}
