package ledger

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/module"
)

// checkedSection is a section without broken references: every reference
// between its records resolves, except the ones the store tolerates (see
// checkImportedSection). References to items of other modules are checked
// when the section is written.
type checkedSection struct {
	exportSection
	// emailAccounts are the section's email accounts with their defaults.
	emailAccounts []LedgerEmailAccount
}

// checkImportedSection checks the structure of a section, not the fields of
// its records. What Kontor itself can have exported is repaired with a
// warning; anything else is refused with the first bad record.
func checkImportedSection(section exportSection, res *module.ImportResult) (checkedSection, error) {
	emailAccounts, err := checkImportedEmailAccounts(section.EmailAccounts, res)
	if err != nil {
		return checkedSection{}, err
	}
	if err := checkImportedCategories(section.Categories, res); err != nil {
		return checkedSection{}, err
	}
	if err := checkImportedBatches(section.Imports); err != nil {
		return checkedSection{}, err
	}
	if _, err := module.UniqueIDs("ledger transaction", section.Transactions, func(t LedgerTransaction) uuid.UUID { return t.ID }); err != nil {
		return checkedSection{}, err
	}
	if section.Accounts, err = checkImportedAccounts(section, res); err != nil {
		return checkedSection{}, err
	}
	section.Balances = knownImportedBalances(section, res)
	section.Transactions = uniqueImportedTransactions(section.Transactions, res)
	clearUnknownImportedPairs(section.Transactions, res)
	clearUnknownImportedCategories(section.Transactions, section.Categories, res)
	if dropped := sanitizeImportedSplits(section.Transactions, section.Categories); dropped > 0 {
		res.Warnf("ledger: removed the split of %d transaction(s) with invalid parts", dropped)
	}
	if err := checkImportedOrders(section, res); err != nil {
		return checkedSection{}, err
	}
	return checkedSection{exportSection: section, emailAccounts: emailAccounts}, nil
}

func checkImportedEmailAccounts(exported []exportedEmailAccount, res *module.ImportResult) ([]LedgerEmailAccount, error) {
	if _, err := module.UniqueIDs("email account", exported, func(a exportedEmailAccount) uuid.UUID { return a.ID }); err != nil {
		return nil, err
	}
	accounts := make([]LedgerEmailAccount, 0, len(exported))
	for _, e := range exported {
		account, err := validImportedEmailAccount(e)
		if err != nil {
			return nil, module.InvalidSectionf("email account %s has %v", e.ID, err)
		}
		accounts = append(accounts, account)
		if draftsFolder := strings.TrimSpace(e.DraftsFolder); draftsFolder != "" {
			warning := fmt.Sprintf("ledger: email account %q had the Kontor inbox folder %q, which is no longer scanned", account.Name, draftsFolder)
			if account.Folder != "" {
				warning += fmt.Sprintf("; move its messages into the folder %q", account.Folder)
			}
			res.Warnf("%s", warning)
		}
	}
	if len(accounts) > 0 {
		res.Warnf("email account passwords are not part of exports and must be re-entered")
	}
	return accounts, nil
}

// checkImportedCategories moves a category to the top level when its parent is
// not in the file: a parent can be deleted while a child is added to it.
func checkImportedCategories(categories []LedgerCategory, res *module.ImportResult) error {
	known, err := module.UniqueIDs("ledger category", categories, func(c LedgerCategory) uuid.UUID { return c.ID })
	if err != nil {
		return err
	}
	parents := make(map[uuid.UUID]uuid.UUID, len(categories))
	for i := range categories {
		c := &categories[i]
		if c.ParentID == nil {
			continue
		}
		if !known[*c.ParentID] {
			res.Warnf("ledger: the parent %s of category %q is not in the file; the category is at the top level now", *c.ParentID, c.Name)
			c.ParentID = nil
			continue
		}
		parents[c.ID] = *c.ParentID
	}
	for _, c := range categories {
		id, steps := c.ID, 0
		for parent, ok := parents[id]; ok; parent, ok = parents[id] {
			if id, steps = parent, steps+1; steps > len(parents) {
				return module.InvalidSectionf("ledger category %s is in a cycle of parents", id)
			}
		}
	}
	return nil
}

func checkImportedBatches(batches []LedgerImportBatch) error {
	if _, err := module.UniqueIDs("ledger import", batches, func(b LedgerImportBatch) uuid.UUID { return b.ID }); err != nil {
		return err
	}
	files := make(map[string]uuid.UUID, len(batches))
	for _, b := range batches {
		if b.FileSHA256 == "" {
			continue
		}
		if first, ok := files[b.FileSHA256]; ok {
			return module.InvalidSectionf("ledger import %s is of the same file as import %s", b.ID, first)
		}
		files[b.FileSHA256] = b.ID
	}
	return nil
}

// checkImportedAccounts returns the accounts with one more for each unknown
// account that transactions or import batches name: an import that was still
// running when its account was deleted could leave such transactions, and
// later exports carry them. Without the account nothing could show or delete
// them.
func checkImportedAccounts(section exportSection, res *module.ImportResult) ([]LedgerAccount, error) {
	known, err := module.UniqueIDs("ledger account", section.Accounts, func(a LedgerAccount) uuid.UUID { return a.ID })
	if err != nil {
		return nil, err
	}
	ibans := make(map[string]uuid.UUID, len(section.Accounts))
	for _, a := range section.Accounts {
		if a.IBAN == "" {
			continue
		}
		if first, ok := ibans[a.IBAN]; ok {
			return nil, module.InvalidSectionf("ledger account %s has the IBAN of account %s", a.ID, first)
		}
		ibans[a.IBAN] = a.ID
	}

	accounts := slices.Clone(section.Accounts)
	added := map[uuid.UUID]int{}
	add := func(id uuid.UUID, currency string, template LedgerAccount) {
		if known[id] {
			return
		}
		known[id] = true
		if currency == "" {
			currency = "EUR"
		}
		template.ID, template.Currency = id, currency
		template.Name = "Restored account " + id.String()[:8]
		accounts = append(accounts, template)
		added[id] = 0
	}
	for _, t := range section.Transactions {
		add(t.AccountID, t.Currency, LedgerAccount{CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt})
		if _, ok := added[t.AccountID]; ok {
			added[t.AccountID]++
		}
	}
	for _, b := range section.Imports {
		add(b.AccountID, "", LedgerAccount{CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt})
	}
	for _, a := range accounts[len(section.Accounts):] {
		res.Warnf("ledger: account %s is not in the file; its %d transaction(s) are in the new account %q", a.ID, added[a.ID], a.Name)
	}
	return accounts, nil
}

// knownImportedBalances leaves out balances of accounts that are not in the
// file and invalid ones.
func knownImportedBalances(section exportSection, res *module.ImportResult) []LedgerBalanceSnapshot {
	accounts := make(map[uuid.UUID]bool, len(section.Accounts))
	for _, account := range section.Accounts {
		accounts[account.ID] = true
	}
	kept := make([]LedgerBalanceSnapshot, 0, len(section.Balances))
	for _, snapshot := range section.Balances {
		if accounts[snapshot.AccountID] && snapshot.validate() == nil {
			kept = append(kept, snapshot)
		}
	}
	if skipped := len(section.Balances) - len(kept); skipped > 0 {
		res.Warnf("ledger: skipped %d balance(s) of unknown accounts or with invalid data", skipped)
	}
	return kept
}

// uniqueImportedTransactions leaves out a transaction with the fingerprint of
// an earlier one: the store would skip it as a duplicate, and the links to it
// would point to nothing.
func uniqueImportedTransactions(txns []LedgerTransaction, res *module.ImportResult) []LedgerTransaction {
	seen := make(map[string]bool, len(txns))
	kept := make([]LedgerTransaction, 0, len(txns))
	for _, t := range txns {
		if seen[t.Fingerprint] {
			continue
		}
		seen[t.Fingerprint] = true
		kept = append(kept, t)
	}
	if skipped := len(txns) - len(kept); skipped > 0 {
		res.Warnf("ledger: skipped %d transaction(s) with the fingerprint of another one", skipped)
	}
	return kept
}

// clearUnknownImportedPairs unlinks internal transfers whose other side is not
// in the file.
func clearUnknownImportedPairs(txns []LedgerTransaction, res *module.ImportResult) {
	known := make(map[uuid.UUID]bool, len(txns))
	for _, t := range txns {
		known[t.ID] = true
	}
	cleared := 0
	for i := range txns {
		if pair := txns[i].TransferPairTransactionID; pair != nil && !known[*pair] {
			clearLedgerTransferState(&txns[i])
			cleared++
		}
	}
	if cleared > 0 {
		res.Warnf("ledger: unlinked %d internal transfer(s) whose other side is not in the file", cleared)
	}
}

// clearMissingLedgerCategory does what deleting the category would have done:
// the transaction is back in the review queue without category.
func clearMissingLedgerCategory(t *LedgerTransaction) {
	t.CategoryID = nil
	// a linked transfer needs no category
	if t.TransferPairTransactionID == nil {
		t.CategorizationSource = LedgerCategorizationNone
		t.ReviewStatus = LedgerTransactionReviewNeedsReview
	}
}

// clearUnknownImportedCategories clears the categories that are not in the
// file.
func clearUnknownImportedCategories(txns []LedgerTransaction, categories []LedgerCategory, res *module.ImportResult) {
	known := make(map[uuid.UUID]bool, len(categories))
	for _, category := range categories {
		known[category.ID] = true
	}
	cleared := 0
	for i := range txns {
		t := &txns[i]
		if t.CategoryID == nil || known[*t.CategoryID] {
			continue
		}
		clearMissingLedgerCategory(t)
		cleared++
	}
	if cleared > 0 {
		res.Warnf("ledger: removed the unknown category of %d transaction(s)", cleared)
	}
}

// checkImportedOrders keeps orders of email accounts that are not in the file:
// a scan that was still running when its account was deleted could store one,
// and it is still linked to transactions.
func checkImportedOrders(section exportSection, res *module.ImportResult) error {
	if _, err := module.UniqueIDs("email order", section.EmailOrders, func(o LedgerEmailOrder) uuid.UUID { return o.ID }); err != nil {
		return err
	}
	accounts := make(map[uuid.UUID]bool, len(section.EmailAccounts))
	for _, account := range section.EmailAccounts {
		accounts[account.ID] = true
	}
	unknown := 0
	for _, order := range section.EmailOrders {
		if !accounts[order.EmailAccountID] {
			unknown++
		}
	}
	if unknown > 0 {
		res.Warnf("ledger: %d email order(s) belong to an email account that is not in the file", unknown)
	}
	return nil
}

// sanitizeImportedSplits drops the parts of a transaction when they are not a
// valid split (a part without category is kept: it is what deleting a
// category leaves) or name a category that is not imported; it returns how
// many transactions lost their split.
func sanitizeImportedSplits(txns []LedgerTransaction, categories []LedgerCategory) int {
	known := make(map[uuid.UUID]bool, len(categories))
	for _, category := range categories {
		known[category.ID] = true
	}
	dropped := 0
	for i := range txns {
		parts := txns[i].Splits
		if len(parts) == 0 {
			continue
		}
		valid := txns[i].TransferPairTransactionID == nil
		check := make([]LedgerTransactionSplit, len(parts))
		for j, part := range parts {
			if part.CategoryID != nil && !known[*part.CategoryID] {
				valid = false
			}
			check[j] = part
			if part.CategoryID == nil {
				placeholder := uuid.Max
				check[j].CategoryID = &placeholder
			}
		}
		if _, err := normalizeLedgerSplits(txns[i].AmountMinor, check); err != nil {
			valid = false
		}
		if !valid {
			txns[i].Splits = nil
			dropped++
		}
	}
	return dropped
}
