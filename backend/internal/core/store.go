package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/middleware"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

type Store struct {
	e *storage.Engine
}

func NewStore(e *storage.Engine) *Store {
	return &Store{e: e}
}

func (s *Store) Healthy() error { return s.e.Healthy() }

func usrKey(id uuid.UUID) []byte {
	return []byte(fmt.Sprintf("usr/%s", id))
}

func usrEmailKey(email string) []byte {
	return []byte(fmt.Sprintf("usr_email/%s", email))
}

func settingsKey(userID string) []byte {
	return []byte(fmt.Sprintf("u/%s/settings", userID))
}

// storableUser includes PasswordHash for persistence (User has json:"-" on it).
type storableUser struct {
	ID           uuid.UUID `json:"id"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"passwordHash"`
	CreatedAt    time.Time `json:"createdAt"`
	TokenVersion int       `json:"tokenVersion,omitempty"`
}

func toStorableUser(u User) storableUser {
	return storableUser(u)
}

func (su storableUser) toModel() User {
	return User(su)
}

func (s *Store) CreateUser(_ context.Context, u User) error {
	return s.e.Update(func(txn *badger.Txn) error {
		if _, err := txn.Get(usrEmailKey(u.Email)); err == nil {
			return storage.ErrConflict
		}
		if err := storage.SetJSON(txn, usrKey(u.ID), toStorableUser(u)); err != nil {
			return err
		}
		return txn.Set(usrEmailKey(u.Email), []byte(u.ID.String()))
	})
}

func (s *Store) GetUserByID(_ context.Context, id string) (User, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return User{}, storage.ErrNotFound
	}
	var su storableUser
	err = s.e.View(func(txn *badger.Txn) error {
		return storage.GetJSON(txn, usrKey(uid), &su)
	})
	return su.toModel(), err
}

// TokenVersion implements middleware.TokenVersions.
func (s *Store) TokenVersion(ctx context.Context, userID string) (int, error) {
	u, err := s.GetUserByID(ctx, userID)
	if errors.Is(err, storage.ErrNotFound) {
		return 0, middleware.ErrUnknownUser
	}
	return u.TokenVersion, err
}

func (s *Store) GetUserByEmail(_ context.Context, email string) (User, error) {
	var su storableUser
	err := s.e.View(func(txn *badger.Txn) error {
		item, err := txn.Get(usrEmailKey(email))
		if err != nil {
			return storage.ErrNotFound
		}
		var idStr string
		if err := item.Value(func(val []byte) error {
			idStr = string(val)
			return nil
		}); err != nil {
			return err
		}
		id, err := uuid.Parse(idStr)
		if err != nil {
			return err
		}
		return storage.GetJSON(txn, usrKey(id), &su)
	})
	return su.toModel(), err
}

const userUpdateAttempts = 10

// errNoChange ends an updateUser callback without a write.
var errNoChange = errors.New("no change")

var errUserIdentityChanged = errors.New("UpdateUserFn must not change the ID or the email, use ChangeEmail")

// updateUser reads the user, applies fn and writes the result in one
// transaction, rerun on conflicts so fn always sees the latest record.
func (s *Store) updateUser(ctx context.Context, id string, fn func(txn *badger.Txn, u *User) error) (User, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return User{}, storage.ErrNotFound
	}
	var out User
	err = storage.RetryConflicts(ctx, userUpdateAttempts, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			var su storableUser
			if err := storage.GetJSON(txn, usrKey(uid), &su); err != nil {
				return err
			}
			u := su.toModel()
			if err := fn(txn, &u); err != nil {
				if errors.Is(err, errNoChange) {
					out = u
					return nil
				}
				return err
			}
			if err := storage.SetJSON(txn, usrKey(uid), toStorableUser(u)); err != nil {
				return err
			}
			out = u
			return nil
		})
	})
	return out, err
}

// UpdateUserFn applies fn to the stored user and writes it back in one
// transaction, so concurrent updates never overwrite each other's fields.
// The email cannot change here (see ChangeEmail).
func (s *Store) UpdateUserFn(ctx context.Context, id string, fn func(*User) error) (User, error) {
	return s.updateUser(ctx, id, func(_ *badger.Txn, u *User) error {
		uid, email := u.ID, u.Email
		if err := fn(u); err != nil {
			return err
		}
		if u.ID != uid || u.Email != email {
			return errUserIdentityChanged
		}
		return nil
	})
}

// HasUsers reports whether any user exists.
func (s *Store) HasUsers(_ context.Context) (bool, error) {
	found := false
	err := s.e.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		opts.Prefix = []byte("usr/")
		it := txn.NewIterator(opts)
		defer it.Close()
		it.Rewind()
		found = it.Valid()
		return nil
	})
	return found, err
}

func (s *Store) ListUsers(_ context.Context) ([]User, error) {
	users := []User{}
	err := s.e.View(func(txn *badger.Txn) error {
		return storage.IteratePrefix(txn, []byte("usr/"), func(_, val []byte) error {
			var su storableUser
			if err := json.Unmarshal(val, &su); err != nil {
				return err
			}
			users = append(users, su.toModel())
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return users, nil
}

func (s *Store) GetSettings(_ context.Context, userID string) (UserSettings, error) {
	var settings UserSettings
	err := s.e.View(func(txn *badger.Txn) error {
		return storage.GetJSON(txn, settingsKey(userID), &settings)
	})
	if errors.Is(err, storage.ErrNotFound) {
		return DefaultUserSettings(), nil
	}
	return settings, err
}

func (s *Store) UpdateSettings(_ context.Context, userID string, st UserSettings) error {
	return s.e.Update(func(txn *badger.Txn) error {
		return storage.SetJSON(txn, settingsKey(userID), st)
	})
}

// ModuleEnabled implements the module gate's enablement check: a module is
// enabled unless the user disabled it in settings.
func (s *Store) ModuleEnabled(ctx context.Context, userID, moduleID string) (bool, error) {
	settings, err := s.GetSettings(ctx, userID)
	if err != nil {
		return false, err
	}
	return !slices.Contains(settings.DisabledModules, moduleID), nil
}
