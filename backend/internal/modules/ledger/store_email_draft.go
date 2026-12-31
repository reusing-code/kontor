package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
)

// Reasons of a draft marker besides EmailSeenTooLarge and EmailSeenUnreadable.
const (
	EmailDraftSeenAccepted = "accepted"
	EmailDraftSeenRejected = "rejected"
)

// Entity types an email can be linked to: the classifier's targets.
const (
	EmailLinkContract = "contract"
	EmailLinkPurchase = "purchase"
	EmailLinkCost     = "cost"
)

func ValidEmailLinkEntityType(t string) bool {
	return t == EmailLinkContract || t == EmailLinkPurchase || t == EmailLinkCost
}

// ledgerEmailDraftMessage is what is kept of a message while its draft is
// pending, so accepting it needs no mailbox access.
type ledgerEmailDraftMessage struct {
	MessageID string     `json:"messageId,omitempty"`
	Subject   string     `json:"subject,omitempty"`
	From      string     `json:"from,omitempty"`
	Date      *time.Time `json:"date,omitempty"`
	// Upload marks a message that came from an .eml upload: it is in no
	// mailbox, so no action is ever queued for it.
	Upload bool `json:"upload,omitempty"`
	// where the scan saw the message, for the mailbox action on the decision
	emailMailboxRef
}

// decisionRef is where the mailbox action of a decided draft looks for its
// message: nil for an upload; without a stored position (a draft from
// before positions were kept, or without message data) the action finds the
// message by its Message-ID.
func (m ledgerEmailDraftMessage) decisionRef() *emailMailboxRef {
	if m.Upload {
		return nil
	}
	ref := m.emailMailboxRef
	return &ref
}

// LedgerEmailLink is the reference from an entity to the email it was
// created from. MessageID is empty when the message had none that can be
// used in a link.
type LedgerEmailLink struct {
	EntityType     string     `json:"entityType"`
	EntityID       string     `json:"entityId"`
	EmailAccountID uuid.UUID  `json:"emailAccountId"`
	AccountName    string     `json:"accountName"`
	MessageID      string     `json:"messageId,omitempty"`
	Subject        string     `json:"subject,omitempty"`
	From           string     `json:"from,omitempty"`
	Date           *time.Time `json:"date,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
}

func idxLedEmailDraftSeenKey(userID string, accountID uuid.UUID, key string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/dseen/%s/%s", userID, accountID, key))
}

func idxLedEmailDraftSeenPrefix(userID string, accountID uuid.UUID) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/dseen/%s/", userID, accountID))
}

func ledEmailDraftMsgKey(userID string, accountID uuid.UUID, key string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/edmsg/%s/%s", userID, accountID, key))
}

func ledEmailDraftMsgPrefix(userID string, accountID uuid.UUID) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/edmsg/%s/", userID, accountID))
}

func ledEmailLinkKey(userID, entityType, entityID string, accountID uuid.UUID, key string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/elink/%s/%s/%s/%s", userID, entityType, entityID, accountID, key))
}

func ledEmailLinkEntityPrefix(userID, entityType, entityID string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/elink/%s/%s/", userID, entityType, entityID))
}

func ledEmailLinkPrefix(userID string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/elink/", userID))
}

// idx/elink_msg leads from a message to the entities created from it, so
// they can be linked to its order's transactions later.
func idxLedEmailLinkMsgKey(userID string, accountID uuid.UUID, key, entityType, entityID string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/elink_msg/%s/%s/%s/%s", userID, accountID, key, entityType, entityID))
}

func idxLedEmailLinkMsgPrefix(userID string, accountID uuid.UUID, key string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/elink_msg/%s/%s/", userID, accountID, key))
}

func idxLedEmailLinkMsgAccountPrefix(userID string, accountID uuid.UUID) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/elink_msg/%s/", userID, accountID))
}

// ledgerEmailLinkedEntity is an entity created from a message.
type ledgerEmailLinkedEntity struct {
	EntityType string `json:"entityType"`
	EntityID   string `json:"entityId"`
}

// emailLinkedEntities lists the entities created from a message. A dedup key
// may contain "/", so an entry counts only when the rest of its key is
// exactly its entity type and ID.
func emailLinkedEntities(txn *badger.Txn, userID string, accountID uuid.UUID, key string) ([]ledgerEmailLinkedEntity, error) {
	prefix := idxLedEmailLinkMsgPrefix(userID, accountID, key)
	var entities []ledgerEmailLinkedEntity
	err := storage.IteratePrefix(txn, prefix, func(k, val []byte) error {
		var e ledgerEmailLinkedEntity
		if err := json.Unmarshal(val, &e); err != nil {
			return err
		}
		if strings.TrimPrefix(string(k), string(prefix)) == e.EntityType+"/"+e.EntityID {
			entities = append(entities, e)
		}
		return nil
	})
	return entities, err
}

// EmailDraftAccept is the outcome of accepting an email draft.
type EmailDraftAccept struct {
	// Linked is false when the account or the stored message data is gone:
	// then there is no email to link.
	Linked bool
	// MissingTransactions counts transactions of the message's order that
	// no longer exist; EntityMissing reports an entity that does not exist,
	// so neither the email nor the order's transactions were linked to it.
	MissingTransactions int
	EntityMissing       bool
}

// linkEmailOrderTransactions adds a reference to the entity to every
// transaction the order of the message is linked to and returns how many of
// them no longer exist.
func (s *Store) linkEmailOrderTransactions(txn *badger.Txn, userID, key string, entity link.Entity) (int, error) {
	order, err := loadLedgerEmailOrderByMessageID(txn, userID, key)
	if errors.Is(err, storage.ErrNotFound) {
		return 0, nil
	}
	if err != nil || len(order.LinkedTransactionIDs) == 0 {
		return 0, err
	}
	_, missing, err := s.addLedgerReferenceTxn(txn, userID, order.LinkedTransactionIDs, LedgerTransactionReference{Type: entity.Type, TargetID: entity.ID})
	return len(missing), err
}

// linkEmailEntitiesToOrder adds references from the order's transactions to
// the entities that were created from its message and still exist. The order
// belongs to the message, not to an account (idx/eord_msgid is per user), so
// the entities of every account of the user count. It only ever adds.
func (s *Store) linkEmailEntitiesToOrder(txn *badger.Txn, userID string, order LedgerEmailOrder) error {
	if strings.TrimSpace(order.EmailMessageID) == "" || len(order.LinkedTransactionIDs) == 0 {
		return nil
	}
	accounts, err := storage.List[storedLedgerEmailAccount](txn, ledEmailAccPrefix(userID))
	if err != nil {
		return err
	}
	for _, account := range accounts {
		entities, err := emailLinkedEntities(txn, userID, account.ID, order.EmailMessageID)
		if err != nil {
			return err
		}
		for _, e := range entities {
			target, err := s.links.Target(e.EntityType)
			if err != nil {
				return err
			}
			id, err := uuid.Parse(e.EntityID)
			if err != nil {
				continue
			}
			exists, err := target.Exists(txn, userID, id)
			if err != nil {
				return err
			}
			if !exists {
				continue
			}
			if _, _, err := s.addLedgerReferenceTxn(txn, userID, order.LinkedTransactionIDs, LedgerTransactionReference{Type: e.EntityType, TargetID: id}); err != nil {
				return err
			}
		}
	}
	return nil
}

// HasLedgerEmailDraftSeen reports whether the entry side of a message needs
// no further processing: its draft was decided (or, for messages of the
// former drafts folder, it could not be read). The markers are separate
// from those of the order side.
func (s *Store) HasLedgerEmailDraftSeen(_ context.Context, userID string, accountID uuid.UUID, key string) (bool, error) {
	seen := false
	err := s.e.View(func(txn *badger.Txn) error {
		_, err := txn.Get(idxLedEmailDraftSeenKey(userID, accountID, key))
		if errors.Is(err, badger.ErrKeyNotFound) {
			return nil
		}
		seen = err == nil
		return err
	})
	return seen, err
}

func setLedgerEmailDraftSeen(txn *badger.Txn, userID string, accountID uuid.UUID, key, reason string) error {
	return storage.SetJSON(txn, idxLedEmailDraftSeenKey(userID, accountID, key), ledgerEmailSeen{Reason: reason, At: time.Now().UTC()})
}

func (s *Store) MarkLedgerEmailDraftSeen(ctx context.Context, userID string, accountID uuid.UUID, reason, key string) error {
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			if err := requireLedgerEmailAccountTxn(txn, userID, accountID); err != nil {
				return err
			}
			return setLedgerEmailDraftSeen(txn, userID, accountID, key, reason)
		})
	})
}

func (s *Store) putLedgerEmailDraftMessage(ctx context.Context, userID string, accountID uuid.UUID, key string, msg ledgerEmailDraftMessage) error {
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			if err := requireLedgerEmailAccountTxn(txn, userID, accountID); err != nil {
				return err
			}
			return storage.SetJSON(txn, ledEmailDraftMsgKey(userID, accountID, key), msg)
		})
	})
}

func (s *Store) deleteLedgerEmailDraftMessage(userID string, accountID uuid.UUID, key string) error {
	return s.e.Update(func(txn *badger.Txn) error {
		return deleteIfPresent(txn, ledEmailDraftMsgKey(userID, accountID, key))
	})
}

// AcceptLedgerEmailDraft links the message to the entity created from its
// draft, marks it as done and links the entity to the transactions of the
// message's order, in one transaction.
func (s *Store) AcceptLedgerEmailDraft(ctx context.Context, userID string, accountID uuid.UUID, key, entityType, entityID string) (EmailDraftAccept, error) {
	id, err := uuid.Parse(entityID)
	if err != nil {
		return EmailDraftAccept{}, err
	}
	entity := link.Entity{Type: entityType, ID: id}
	var res EmailDraftAccept
	err = storage.RetryConflicts(ctx, referenceRetries, func() error {
		res = EmailDraftAccept{}
		return s.e.Update(func(txn *badger.Txn) error {
			account, err := loadLedgerEmailAccount(txn, userID, accountID)
			if errors.Is(err, storage.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := setLedgerEmailDraftSeen(txn, userID, accountID, key, EmailDraftSeenAccepted); err != nil {
				return err
			}
			if res.EntityMissing, err = s.links.EntityMissing(txn, userID, entity); err != nil {
				return err
			}
			if !res.EntityMissing {
				if res.MissingTransactions, err = s.linkEmailOrderTransactions(txn, userID, key, entity); err != nil {
					return err
				}
			}
			var msg ledgerEmailDraftMessage
			err = storage.GetJSON(txn, ledEmailDraftMsgKey(userID, accountID, key), &msg)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return err
			}
			if err != nil {
				return queueIfDone(txn, userID, account, key, msg.decisionRef())
			}
			if !res.EntityMissing {
				res.Linked = true
				if err := storeLedgerEmailLinkTxn(txn, userID, key, LedgerEmailLink{
					EntityType: entity.Type, EntityID: entity.ID.String(), EmailAccountID: accountID, AccountName: account.Name,
					MessageID: msg.MessageID, Subject: msg.Subject, From: msg.From, Date: msg.Date, CreatedAt: time.Now().UTC(),
				}); err != nil {
					return err
				}
			}
			if err := txn.Delete(ledEmailDraftMsgKey(userID, accountID, key)); err != nil {
				return err
			}
			return queueIfDone(txn, userID, account, key, msg.decisionRef())
		})
	})
	return res, err
}

// storeLedgerEmailLinkTxn writes the email link of an entity and its reverse
// idx/elink_msg entry; DeleteEntity removes both.
func storeLedgerEmailLinkTxn(txn *badger.Txn, userID, key string, l LedgerEmailLink) error {
	if err := storage.SetJSON(txn, ledEmailLinkKey(userID, l.EntityType, l.EntityID, l.EmailAccountID, key), l); err != nil {
		return err
	}
	return storage.SetJSON(txn, idxLedEmailLinkMsgKey(userID, l.EmailAccountID, key, l.EntityType, l.EntityID),
		ledgerEmailLinkedEntity{EntityType: l.EntityType, EntityID: l.EntityID})
}

// DeleteEntity implements link.Dependent: it removes the email links of a
// deleted entity. A dedup key may contain "/", the account ID before it not.
func (s *Store) DeleteEntity(txn *badger.Txn, userID, refType string, id uuid.UUID) error {
	prefix := ledEmailLinkEntityPrefix(userID, refType, id.String())
	var keys [][]byte
	if err := storage.IteratePrefix(txn, prefix, func(key, _ []byte) error {
		keys = append(keys, key)
		account, message, ok := strings.Cut(strings.TrimPrefix(string(key), string(prefix)), "/")
		if !ok {
			return nil
		}
		accountID, err := uuid.Parse(account)
		if err != nil {
			return nil
		}
		keys = append(keys, idxLedEmailLinkMsgKey(userID, accountID, message, refType, id.String()))
		return nil
	}); err != nil {
		return err
	}
	for _, key := range keys {
		if err := txn.Delete(key); err != nil {
			return err
		}
	}
	return nil
}

// Entities implements link.Dependent.
func (s *Store) Entities(txn *badger.Txn, userID string) []link.Entity {
	return link.EntitiesUnder(txn, ledEmailLinkPrefix(userID))
}

// DecideLedgerEmailDraft marks the message with the reason (accepted without
// a link, or rejected) so it is not proposed again. Like
// AcceptLedgerEmailDraft it queues the account's mailbox action in the same
// transaction once every result of the message is final.
func (s *Store) DecideLedgerEmailDraft(ctx context.Context, userID string, accountID uuid.UUID, key, reason string) error {
	return storage.RetryConflicts(ctx, referenceRetries, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			account, err := loadLedgerEmailAccount(txn, userID, accountID)
			if errors.Is(err, storage.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := setLedgerEmailDraftSeen(txn, userID, accountID, key, reason); err != nil {
				return err
			}
			var msg ledgerEmailDraftMessage
			if err := storage.GetJSON(txn, ledEmailDraftMsgKey(userID, accountID, key), &msg); err != nil && !errors.Is(err, storage.ErrNotFound) {
				return err
			}
			if err := deleteIfPresent(txn, ledEmailDraftMsgKey(userID, accountID, key)); err != nil {
				return err
			}
			return queueIfDone(txn, userID, account, key, msg.decisionRef())
		})
	})
}

// ListLedgerEmailLinks returns the emails an entity was created from, oldest
// link first.
func (s *Store) ListLedgerEmailLinks(_ context.Context, userID, entityType, entityID string) ([]LedgerEmailLink, error) {
	links := []LedgerEmailLink{}
	err := s.e.View(func(txn *badger.Txn) error {
		return storage.IteratePrefix(txn, ledEmailLinkEntityPrefix(userID, entityType, entityID), func(_, val []byte) error {
			var l LedgerEmailLink
			if err := json.Unmarshal(val, &l); err != nil {
				return err
			}
			links = append(links, l)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(links, func(a, b LedgerEmailLink) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return links, nil
}

// deleteLedgerEmailDraftData removes everything the draft source stored for
// an account: markers, pending message data and its email links.
func deleteLedgerEmailDraftData(txn *badger.Txn, userID string, accountID uuid.UUID) error {
	var keys [][]byte
	prefixes := [][]byte{idxLedEmailDraftSeenPrefix(userID, accountID), ledEmailDraftMsgPrefix(userID, accountID), idxLedEmailLinkMsgAccountPrefix(userID, accountID)}
	for _, prefix := range prefixes {
		if err := storage.IteratePrefix(txn, prefix, func(key, _ []byte) error {
			keys = append(keys, key)
			return nil
		}); err != nil {
			return err
		}
	}
	if err := storage.IteratePrefix(txn, ledEmailLinkPrefix(userID), func(key, val []byte) error {
		var l struct {
			EmailAccountID uuid.UUID `json:"emailAccountId"`
		}
		if err := json.Unmarshal(val, &l); err != nil {
			return err
		}
		if l.EmailAccountID == accountID {
			keys = append(keys, key)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, key := range keys {
		if err := txn.Delete(key); err != nil {
			return err
		}
	}
	return nil
}
