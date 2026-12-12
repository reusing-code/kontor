package core

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/reusing-code/kontor/backend/internal/storage"
	"golang.org/x/crypto/bcrypt"
)

// TokenRevoker deletes every personal access token of a user.
type TokenRevoker interface {
	RevokeAll(ctx context.Context, userID string) (int, error)
}

// PasswordReader shows the prompt and returns the password typed after it,
// without its line ending.
type PasswordReader func(prompt string) (string, error)

// ResetPassword is the reset-password operator command:
// `reset-password --email <addr> [--revoke-tokens]`. It reads the new
// password twice through readPassword, stores it and bumps the token
// version, which ends every session of the user. Personal access tokens stay
// unless --revoke-tokens is given.
func ResetPassword(ctx context.Context, store *Store, tokens TokenRevoker, args []string, readPassword PasswordReader, out io.Writer) error {
	flags := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	flags.SetOutput(out)
	email := flags.String("email", "", "email address of the account")
	revoke := flags.Bool("revoke-tokens", false, "also delete the user's personal access tokens")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if *email == "" {
		return errors.New("--email is required")
	}

	user, err := store.userForReset(ctx, *email)
	if err != nil {
		return err
	}

	password, err := readPassword("New password: ")
	if err != nil {
		return err
	}
	repeated, err := readPassword("Repeat new password: ")
	if err != nil {
		return err
	}
	if password != repeated {
		return errors.New("the passwords do not match")
	}
	if msg := checkNewPassword(password); msg != "" {
		return errors.New(msg)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hashing password: %w", err)
	}

	userID := user.ID.String()
	if _, err := store.UpdateUserFn(ctx, userID, func(u *User) error {
		u.PasswordHash = string(hash)
		u.TokenVersion++
		return nil
	}); err != nil {
		return fmt.Errorf("storing password: %w", err)
	}
	_, _ = fmt.Fprintf(out, "Password of user %s reset, every session ended.\n", userID)

	if *revoke {
		n, err := tokens.RevokeAll(ctx, userID)
		if err != nil {
			return fmt.Errorf("password reset, but revoking the personal access tokens failed: %w", err)
		}
		_, _ = fmt.Fprintf(out, "Revoked %d personal access tokens.\n", n)
	}
	return nil
}

// userForReset finds the account like a login does: by the normalized
// address, then by the exact spelling. An address that does not parse is
// unknown.
func (s *Store) userForReset(ctx context.Context, email string) (User, error) {
	for _, key := range loginEmailKeys(email) {
		user, err := s.GetUserByEmail(ctx, key)
		if errors.Is(err, storage.ErrNotFound) {
			continue
		}
		if err != nil {
			return User{}, err
		}
		return user, nil
	}
	return User{}, errors.New("no user with this email address")
}

// LinePasswordReader reads one line per password from in, for input that is
// not a terminal: nothing echoes it, so it ends each prompt line itself. A
// last line without a newline counts.
func LinePasswordReader(in io.Reader, out io.Writer) PasswordReader {
	lines := bufio.NewReader(in)
	return func(prompt string) (string, error) {
		_, _ = fmt.Fprint(out, prompt)
		line, err := lines.ReadString('\n')
		if err != nil && !(errors.Is(err, io.EOF) && line != "") {
			if errors.Is(err, io.EOF) {
				return "", errors.New("no password given")
			}
			return "", fmt.Errorf("reading password: %w", err)
		}
		_, _ = fmt.Fprintln(out)
		return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
	}
}
