package paperless

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
)

type Store struct {
	e     *storage.Engine
	links *link.Registry
}

// NewStore builds the paperless store and registers it with the link registry
// for the document links it keeps about entities.
func NewStore(e *storage.Engine, links *link.Registry) *Store {
	s := &Store{e: e, links: links}
	links.AddDependent(s)
	return s
}

// storableConfig includes EncryptedToken for persistence (Config has json:"-" on it).
type storableConfig struct {
	BaseURL        string    `json:"baseUrl"`
	EncryptedToken string    `json:"encryptedToken"`
	CustomFieldID  int       `json:"customFieldId,omitempty"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func configKey(userID string) []byte {
	return []byte(fmt.Sprintf("u/%s/paperless/config", userID))
}

func pipelineKey(userID string) []byte {
	return []byte(fmt.Sprintf("u/%s/paperless/pipeline", userID))
}

func userPrefix(userID string) []byte {
	return []byte(fmt.Sprintf("u/%s/paperless/", userID))
}

func linkKey(userID, entityType, entityID string, documentID int) []byte {
	return []byte(fmt.Sprintf("u/%s/paperless/link/%s/%s/%d", userID, entityType, entityID, documentID))
}

func linkEntityPrefix(userID, entityType, entityID string) []byte {
	return []byte(fmt.Sprintf("u/%s/paperless/link/%s/%s/", userID, entityType, entityID))
}

func linkTypePrefix(userID, entityType string) []byte {
	return []byte(fmt.Sprintf("u/%s/paperless/link/%s/", userID, entityType))
}

func linkPrefix(userID string) []byte {
	return []byte(fmt.Sprintf("u/%s/paperless/link/", userID))
}

func (s *Store) GetConfig(_ context.Context, userID string) (Config, error) {
	var sc storableConfig
	err := s.e.View(func(txn *badger.Txn) error {
		return storage.GetJSON(txn, configKey(userID), &sc)
	})
	return Config(sc), err
}

func (s *Store) PutConfig(_ context.Context, userID string, cfg Config) error {
	return s.e.Update(func(txn *badger.Txn) error {
		return storage.SetJSON(txn, configKey(userID), storableConfig(cfg))
	})
}

func (s *Store) DeleteConfig(_ context.Context, userID string) error {
	return s.e.Update(func(txn *badger.Txn) error {
		err := txn.Delete(configKey(userID))
		if errors.Is(err, badger.ErrKeyNotFound) {
			return nil
		}
		return err
	})
}

// Purge deletes the connection, the pipeline settings and all document links.
// The connection goes last: the settings page offers this only while there is
// one, so an interrupted run can be repeated.
func (s *Store) Purge(ctx context.Context, userID string) error {
	config := configKey(userID)
	if _, err := s.e.DeletePrefix(ctx, userPrefix(userID), func(key []byte) bool { return bytes.Equal(key, config) }); err != nil {
		return err
	}
	_, err := s.e.DeletePrefix(ctx, userPrefix(userID), nil)
	return err
}

// GetPipelineSettings returns the defaults when nothing is stored.
func (s *Store) GetPipelineSettings(_ context.Context, userID string) (PipelineSettings, error) {
	settings := DefaultPipelineSettings()
	err := s.e.View(func(txn *badger.Txn) error {
		return storage.GetJSON(txn, pipelineKey(userID), &settings)
	})
	if errors.Is(err, storage.ErrNotFound) {
		return DefaultPipelineSettings(), nil
	}
	return settings, err
}

func (s *Store) PutPipelineSettings(_ context.Context, userID string, settings PipelineSettings) error {
	return s.e.Update(func(txn *badger.Txn) error {
		return storage.SetJSON(txn, pipelineKey(userID), settings)
	})
}

// HasDocumentLinks reports whether any entity still links the document.
func (s *Store) HasDocumentLinks(ctx context.Context, userID string, documentID int) (bool, error) {
	links, err := s.ListAllLinks(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, l := range links {
		if l.DocumentID == documentID {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) ListLinks(_ context.Context, userID, entityType, entityID string) ([]Link, error) {
	return s.listLinks(linkEntityPrefix(userID, entityType, entityID))
}

// ListLinksByType returns every link of one entity type in one prefix scan.
func (s *Store) ListLinksByType(_ context.Context, userID, entityType string) ([]Link, error) {
	return s.listLinks(linkTypePrefix(userID, entityType))
}

// PutLink stores a link; ErrNotFound when its entity does not exist (anymore),
// because nothing would ever remove such a link.
func (s *Store) PutLink(ctx context.Context, userID string, l Link) error {
	id, err := uuid.Parse(l.EntityID)
	if err != nil {
		return err
	}
	return storage.RetryConflicts(ctx, linkRetries, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			missing, err := s.links.EntityMissing(txn, userID, link.Entity{Type: l.EntityType, ID: id})
			if err != nil {
				return err
			}
			if missing {
				return storage.ErrNotFound
			}
			return storage.SetJSON(txn, linkKey(userID, l.EntityType, l.EntityID, l.DocumentID), l)
		})
	})
}

const linkRetries = 10

// DeleteEntity implements link.Dependent.
func (s *Store) DeleteEntity(txn *badger.Txn, userID, refType string, id uuid.UUID) error {
	var keys [][]byte
	if err := storage.IteratePrefix(txn, linkEntityPrefix(userID, refType, id.String()), func(key, _ []byte) error {
		keys = append(keys, key)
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
	return link.EntitiesUnder(txn, linkPrefix(userID))
}

// DeleteLink removes a link and returns it, so callers can clean up the
// back-link stored in its EntityURL.
func (s *Store) DeleteLink(_ context.Context, userID, entityType, entityID string, documentID int) (Link, error) {
	var l Link
	err := s.e.Update(func(txn *badger.Txn) error {
		key := linkKey(userID, entityType, entityID, documentID)
		if err := storage.GetJSON(txn, key, &l); err != nil {
			return err
		}
		return txn.Delete(key)
	})
	return l, err
}

func (s *Store) ListAllLinks(_ context.Context, userID string) ([]Link, error) {
	return s.listLinks(linkPrefix(userID))
}

func (s *Store) listLinks(prefix []byte) ([]Link, error) {
	links := []Link{}
	err := s.e.View(func(txn *badger.Txn) error {
		return storage.IteratePrefix(txn, prefix, func(_, val []byte) error {
			var l Link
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
	return links, nil
}

// linkChunk is how many links one badger transaction writes or deletes.
const linkChunk = 500

// ImportLinks stores the links of a restore, whose entities the caller checked.
func (s *Store) ImportLinks(ctx context.Context, userID string, links []Link) error {
	for chunk := range slices.Chunk(links, linkChunk) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.e.Update(func(txn *badger.Txn) error {
			for _, l := range chunk {
				if err := storage.SetJSON(txn, linkKey(userID, l.EntityType, l.EntityID, l.DocumentID), l); err != nil {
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
