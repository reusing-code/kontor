package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/reusing-code/kontor/backend/internal/config"
	"github.com/reusing-code/kontor/backend/internal/core"
	"github.com/reusing-code/kontor/backend/internal/pat"
	"github.com/reusing-code/kontor/backend/internal/server"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"golang.org/x/term"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		if !resetPassword(os.Args[2:]) {
			os.Exit(1)
		}
		return
	}
	if !run() {
		os.Exit(1)
	}
}

// resetPassword runs the operator command on the database without starting
// the server.
func resetPassword(args []string) bool {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "loading config:", err)
		return false
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	engine, err := storage.Open(cfg.DBPath, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "opening database:", err)
		fmt.Fprintln(os.Stderr, "The server locks the database directory while it runs; stop it first.")
		return false
	}
	defer func() {
		if err := engine.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "closing database:", err)
		}
	}()

	err = core.ResetPassword(context.Background(), core.NewStore(engine), pat.NewStore(engine, logger), args, stdinPasswordReader(), os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "reset-password:", err)
		return false
	}
	return true
}

// stdinPasswordReader reads without echo from a terminal and line by line
// from a pipe.
func stdinPasswordReader() core.PasswordReader {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return core.LinePasswordReader(os.Stdin, os.Stdout)
	}
	return func(prompt string) (string, error) {
		fmt.Print(prompt)
		password, err := term.ReadPassword(fd)
		fmt.Println()
		if err != nil {
			return "", fmt.Errorf("reading password: %w", err)
		}
		return string(password), nil
	}
}

// run returns only after the database is closed, so a serve error does not
// skip the close.
func run() bool {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("loading config", "error", err)
		return false
	}

	var handler slog.Handler
	opts := &slog.HandlerOptions{Level: cfg.SlogLevel()}
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(os.Stdout, opts)
	} else {
		handler = slog.NewTextHandler(os.Stdout, opts)
	}
	logger := slog.New(handler)
	slog.SetDefault(logger)

	if cfg.UsesDeprecatedEncryptionKey() {
		logger.Warn("EMAIL_ENCRYPTION_KEY is deprecated, rename it to ENCRYPTION_KEY")
	}

	engine, err := storage.Open(cfg.DBPath, logger)
	if err != nil {
		logger.Error("opening database", "error", err)
		return false
	}
	defer func() {
		if err := engine.Close(); err != nil {
			logger.Error("closing database", "error", err)
		}
	}()

	if err := server.New(cfg, logger, engine).Run(); err != nil {
		logger.Error("server error", "error", err)
		return false
	}
	return true
}
