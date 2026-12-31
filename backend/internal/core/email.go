package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
	"github.com/reusing-code/kontor/backend/internal/storage/migration"
)

// maxEmailBytes is the longest address SMTP can deliver to (RFC 5321).
const maxEmailBytes = 254

var errInvalidEmail = errors.New("invalid email")

// ErrEmailTaken is the conflict of an address another user owns.
var ErrEmailTaken = fmt.Errorf("%w: email already registered", storage.ErrConflict)

// normalizeEmail trims and lower-cases an address and accepts it only when it
// is a bare address: no display name, no comments, at most 254 bytes.
func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > maxEmailBytes {
		return "", errInvalidEmail
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Name != "" || addr.Address != email {
		return "", errInvalidEmail
	}
	return email, nil
}

// loginEmailKeys lists the index keys a login or a reset tries: the
// normalized address, then the address exactly as sent when it differs, which
// only an account kept on its old spelling by a collision in
// normalizeEmailKeys still has. An address that does not parse gives no key.
func loginEmailKeys(raw string) []string {
	n, err := normalizeEmail(raw)
	if err != nil {
		return nil
	}
	if n == raw {
		return []string{n}
	}
	return []string{n, raw}
}

func emailOwner(txn *badger.Txn, email string) (uuid.UUID, error) {
	item, err := txn.Get(usrEmailKey(email))
	if errors.Is(err, badger.ErrKeyNotFound) {
		return uuid.Nil, storage.ErrNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = item.Value(func(val []byte) error {
		id, err = uuid.ParseBytes(val)
		return err
	})
	return id, err
}

// moveEmailKey points usr_email/{email} at the user, drops the user's old key
// and sets User.Email. An address owned by someone else is ErrEmailTaken.
func moveEmailKey(txn *badger.Txn, u *User, email string) error {
	owner, err := emailOwner(txn, email)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		if err := txn.Set(usrEmailKey(email), []byte(u.ID.String())); err != nil {
			return err
		}
	case err != nil:
		return err
	case owner != u.ID:
		return ErrEmailTaken
	}
	old, err := emailOwner(txn, u.Email)
	switch {
	case err == nil && old == u.ID:
		if err := txn.Delete(usrEmailKey(u.Email)); err != nil {
			return err
		}
	case err != nil && !errors.Is(err, storage.ErrNotFound):
		return err
	}
	u.Email = email
	return nil
}

// ChangeEmail moves the user to an address normalizeEmail returned, in one
// transaction with the user record.
func (s *Store) ChangeEmail(ctx context.Context, id, email string) (User, error) {
	return s.updateUser(ctx, id, func(txn *badger.Txn, u *User) error {
		if u.Email == email {
			return errNoChange
		}
		return moveEmailKey(txn, u, email)
	})
}

// coreSchemaID names core's own version key, _meta/schema/core, next to the
// modules' keys.
const coreSchemaID = "core"

// Migrate runs core's own migrations, tracked by _meta/schema/core. It must run
// after the modules' migrations, because it looks up their entities by key,
// and with every link target and dependent registered in links.
func (s *Store) Migrate(ctx context.Context, logger *slog.Logger, links *link.Registry) error {
	return migration.RunModule(s.e.DB(), logger, coreSchemaID, []migration.Migration{
		{
			Version:     1,
			Description: "normalize email keys",
			Run:         func(*badger.DB) error { return s.normalizeEmailKeys(ctx, logger) },
		},
		{
			Version:     2,
			Description: "delete links of deleted entities",
			Run:         func(*badger.DB) error { return s.deleteOrphanedLinks(ctx, logger, links) },
		},
	})
}

// deleteOrphanedLinks sweeps the paperless and email links that entity deletes
// left behind before they removed them.
func (s *Store) deleteOrphanedLinks(ctx context.Context, logger *slog.Logger, links *link.Registry) error {
	users, err := s.ListUsers(ctx)
	if err != nil {
		return err
	}
	total := 0
	for _, u := range users {
		n, err := links.DeleteOrphans(ctx, s.e, u.ID.String())
		if err != nil {
			return fmt.Errorf("user %s: %w", u.ID, err)
		}
		total += n
	}
	logger.Info("deleted links of deleted entities", "entities", total)
	return nil
}

// normalizeEmailKeys moves the email index and User.Email of every user to
// the normalized address. An account whose normalized address another user
// already owns keeps its key and logs in with its exact spelling. One whose
// address does not parse keeps it too but cannot log in until the operator
// fixes it. The warnings name only user IDs.
func (s *Store) normalizeEmailKeys(ctx context.Context, logger *slog.Logger) error {
	users, err := s.ListUsers(ctx)
	if err != nil {
		return err
	}
	for _, u := range users {
		if err := s.normalizeUserEmail(ctx, logger, u.ID.String()); err != nil {
			return fmt.Errorf("normalizing email of user %s: %w", u.ID, err)
		}
	}
	return nil
}

func (s *Store) normalizeUserEmail(ctx context.Context, logger *slog.Logger, id string) error {
	var (
		invalid bool
		owner   uuid.UUID
	)
	_, err := s.updateUser(ctx, id, func(txn *badger.Txn, u *User) error {
		invalid, owner = false, uuid.Nil
		email, err := normalizeEmail(u.Email)
		if err != nil {
			invalid = true
			return errNoChange
		}
		if email == u.Email {
			return errNoChange
		}
		err = moveEmailKey(txn, u, email)
		if errors.Is(err, ErrEmailTaken) {
			owner, _ = emailOwner(txn, email)
			return errNoChange
		}
		return err
	})
	switch {
	case err != nil:
		return err
	case invalid:
		logger.Warn("stored email is not a valid address, keeping it", "userId", id)
	case owner != uuid.Nil:
		logger.Warn("normalized email belongs to another user, keeping the stored one", "userId", id, "otherUserId", owner.String())
	}
	return nil
}
