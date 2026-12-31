package ledger

import (
	"time"

	"github.com/google/uuid"
)

const (
	ImportStatusParsed = "parsed"
	// ImportStatusImporting: not all rows are stored yet, or the import
	// stopped halfway.
	ImportStatusImporting = "importing"
	ImportStatusCommitted = "committed"
	ImportStatusFailed    = "failed"
	// ImportStatusUndoing: the undo has started; it stays when it stopped
	// halfway.
	ImportStatusUndoing = "undoing"
)

type LedgerImportBatch struct {
	ID            uuid.UUID `json:"id"`
	AccountID     uuid.UUID `json:"accountId"`
	SourceType    string    `json:"sourceType"`
	ParserVersion string    `json:"parserVersion"`
	Filename      string    `json:"filename"`
	FileSHA256    string    `json:"fileSha256"`
	Status        string    `json:"status"`
	TotalRows     int       `json:"totalRows"`
	ImportedRows  int       `json:"importedRows"`
	DuplicateRows int       `json:"duplicateRows"`
	ErrorRows     int       `json:"errorRows"`
	Warnings      []string  `json:"warnings,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// incomplete reports whether only a part of the batch's rows is stored. Any
// other status, also one of an older version, is a finished import.
func (b LedgerImportBatch) incomplete() bool {
	return b.Status == ImportStatusImporting || b.Status == ImportStatusUndoing
}
