package ledger

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/migration"
)

const migrationChunkSize = 500

func (m *Module) Migrations() []migration.Migration {
	return []migration.Migration{
		{Version: 1, Description: "email accounts scan one folder", Run: migrateEmailSingleFolder},
	}
}

// removedEmailAccountFields are the account fields of the former drafts
// folder and pre-classification.
var removedEmailAccountFields = []string{"draftsFolder", "draftsProcessedAction", "draftsProcessedFolder", "preClassify"}

// migrateEmailSingleFolder drops the fields of the former drafts folder from
// every email account, and the keys that only meant something for that
// folder: its pending mailbox actions (idx/epend/{acc}/d/), its UID markers
// (idx/dseen/{acc}/uid:) and its refusal counters (idx/erej/{acc}/drafts/).
// Message-ID keyed markers, pending message data and drafts stay, so a
// message moved into the remaining folder is not proposed again. It writes
// idx/elink_msg for the email links of existing accounts, so an order of a
// moved message links the entities created from it. It only touches keys of
// the ledger module and can run again.
func migrateEmailSingleFolder(db *badger.DB) error {
	accounts, links, err := ledgerEmailMigrationKeys(db)
	if err != nil {
		return err
	}
	if err := backfillEmailLinkIndex(db, accounts, links); err != nil {
		return err
	}
	for _, acc := range accounts {
		if err := db.Update(func(txn *badger.Txn) error { return dropRemovedEmailAccountFields(txn, acc.key) }); err != nil {
			return err
		}
		for _, prefix := range []string{
			fmt.Sprintf("u/%s/mod/ledger/idx/epend/%s/d/", acc.userID, acc.id),
			fmt.Sprintf("u/%s/mod/ledger/idx/dseen/%s/uid:", acc.userID, acc.id),
			fmt.Sprintf("u/%s/mod/ledger/idx/erej/%s/drafts/", acc.userID, acc.id),
		} {
			if err := deletePrefixInChunks(db, []byte(prefix)); err != nil {
				return err
			}
		}
	}
	return nil
}

type ledgerEmailAccountKey struct {
	key    []byte
	userID string
	id     uuid.UUID
}

// ledgerEmailLinkKey is an email link
// u/{userId}/mod/ledger/elink/{entityType}/{entityId}/{accountId}/{dedupKey};
// type, ID and account contain no "/", the dedup key is the rest.
type ledgerEmailLinkKey struct {
	userID, entityType, entityID string
	accountID                    uuid.UUID
	key                          string
}

// ledgerEmailMigrationKeys finds the email accounts
// (u/{userId}/mod/ledger/emailacc/{id}) and email links without reading
// values.
func ledgerEmailMigrationKeys(db *badger.DB) ([]ledgerEmailAccountKey, []ledgerEmailLinkKey, error) {
	var (
		accounts []ledgerEmailAccountKey
		links    []ledgerEmailLinkKey
	)
	err := db.View(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.IteratorOptions{Prefix: []byte("u/")})
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			parts := strings.SplitN(string(it.Item().Key()), "/", 9)
			if len(parts) < 6 || parts[2] != "mod" || parts[3] != ModuleID {
				continue
			}
			switch {
			case parts[4] == "emailacc" && len(parts) == 6:
				if id, err := uuid.Parse(parts[5]); err == nil {
					accounts = append(accounts, ledgerEmailAccountKey{key: it.Item().KeyCopy(nil), userID: parts[1], id: id})
				}
			case parts[4] == "elink" && len(parts) == 9 && parts[8] != "":
				if id, err := uuid.Parse(parts[7]); err == nil {
					links = append(links, ledgerEmailLinkKey{userID: parts[1], entityType: parts[5], entityID: parts[6], accountID: id, key: parts[8]})
				}
			}
		}
		return nil
	})
	return accounts, links, err
}

// backfillEmailLinkIndex writes idx/elink_msg for every email link of an
// existing account, in chunks.
func backfillEmailLinkIndex(db *badger.DB, accounts []ledgerEmailAccountKey, links []ledgerEmailLinkKey) error {
	exists := make(map[string]bool, len(accounts))
	for _, a := range accounts {
		exists[a.userID+"/"+a.id.String()] = true
	}
	var todo []ledgerEmailLinkKey
	for _, l := range links {
		if exists[l.userID+"/"+l.accountID.String()] {
			todo = append(todo, l)
		}
	}
	for len(todo) > 0 {
		chunk := todo[:min(len(todo), migrationChunkSize)]
		todo = todo[len(chunk):]
		if err := db.Update(func(txn *badger.Txn) error {
			for _, l := range chunk {
				key := idxLedEmailLinkMsgKey(l.userID, l.accountID, l.key, l.entityType, l.entityID)
				if err := storage.SetJSON(txn, key, ledgerEmailLinkedEntity{EntityType: l.entityType, EntityID: l.entityID}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// dropRemovedEmailAccountFields rewrites the record without the removed
// fields and leaves every other field as stored.
func dropRemovedEmailAccountFields(txn *badger.Txn, key []byte) error {
	var record map[string]json.RawMessage
	if err := storage.GetJSON(txn, key, &record); err != nil {
		return err
	}
	changed := false
	for _, field := range removedEmailAccountFields {
		if _, ok := record[field]; ok {
			delete(record, field)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return storage.SetJSON(txn, key, record)
}

func deletePrefixInChunks(db *badger.DB, prefix []byte) error {
	for {
		var keys [][]byte
		if err := db.View(func(txn *badger.Txn) error {
			it := txn.NewIterator(badger.IteratorOptions{Prefix: prefix})
			defer it.Close()
			for it.Rewind(); it.Valid() && len(keys) < migrationChunkSize; it.Next() {
				keys = append(keys, it.Item().KeyCopy(nil))
			}
			return nil
		}); err != nil {
			return err
		}
		if len(keys) == 0 {
			return nil
		}
		if err := db.Update(func(txn *badger.Txn) error {
			for _, key := range keys {
				if err := txn.Delete(key); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
}
