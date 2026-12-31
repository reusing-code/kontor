package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/mcptool"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/migration"
)

// ErrInvalidSection marks import failures caused by the uploaded file rather
// than the server; handlers map it to a 400 response.
var ErrInvalidSection = errors.New("invalid export section")

// Module is implemented by each feature module (contracts, purchases, auto,
// ledger). The server wires all registered modules at startup.
type Module interface {
	ID() string
	// Prefix returns the module's DB key prefix for a user; all module data
	// lives under it.
	Prefix(userID string) []byte
	// Migrations returns the module's schema migrations, applied at startup
	// against the module's own version key.
	Migrations() []migration.Migration
	// RegisterRoutes adds the module's routes; every handler passes through
	// the Router's gate, so module routes cannot bypass enablement checks.
	RegisterRoutes(r *Router)
	// Seed initializes default data for a user. Must be idempotent.
	Seed(ctx context.Context, userID string) error
	// StartBackground launches the module's background services, if any,
	// on wg; they end once ctx is done, and shutdown waits for wg.
	// Each module checks its own configuration and may do nothing.
	StartBackground(ctx context.Context, wg *sync.WaitGroup)
	// IsEmpty reports whether the user has no data in this module.
	IsEmpty(ctx context.Context, userID string) (bool, error)
	// ExportSection marshals the user's module data for the export envelope.
	ExportSection(ctx context.Context, userID string) (json.RawMessage, error)
	// PrepareImport parses and checks a previously exported section without
	// touching the store, so an import can check every section before it
	// writes the first. A section that cannot be restored is an
	// ErrInvalidSection naming the first bad record; what an export of this
	// or an older version can contain is repaired instead, with a warning in
	// res.
	PrepareImport(data json.RawMessage, res *ImportResult) (ImportFunc, error)
	// PruneDeadLinks removes references to items that do not exist after an
	// import, e.g. transaction links whose ledger data was not imported.
	PruneDeadLinks(ctx context.Context, userID string, res *ImportResult) error
	// DeleteData deletes all data of the user in this module and what other
	// stores keep about it; the links other modules have to it are left to
	// their PruneDeadLinks. It takes several transactions: an interrupted
	// call can be repeated. A *BlockedError when the user has to do something
	// first.
	DeleteData(ctx context.Context, userID string) error
	// Checkpoint remembers the user's data of this module before an import
	// writes to it.
	Checkpoint(userID string) (RollbackFunc, error)
}

// RollbackFunc brings a module back to its checkpoint: it deletes what was
// added since like DeleteData does and writes back what was changed or
// deleted. It can be repeated.
type RollbackFunc func(ctx context.Context) error

// NewCheckpoint is the Checkpoint of a module whose data is below prefix.
// deleteData deletes everything keep refuses. Records exclude accepts (nil:
// none) are neither remembered nor touched.
func NewCheckpoint(e *storage.Engine, prefix []byte, exclude func(key []byte) bool, deleteData func(ctx context.Context, keep func(key []byte) bool) error) (RollbackFunc, error) {
	before, err := e.Snapshot(prefix, exclude)
	if err != nil {
		return nil, err
	}
	keep := func(key []byte) bool {
		return before.Has(key) || exclude != nil && exclude(key)
	}
	return func(ctx context.Context) error {
		if err := deleteData(ctx, keep); err != nil {
			return err
		}
		return before.Restore(ctx)
	}, nil
}

// BlockedError refuses an operation until the user did something else first;
// Code identifies the reason for the UI.
type BlockedError struct {
	Code    string
	Message string
}

func (e *BlockedError) Error() string { return e.Message }

// maxDeletePasses bounds DeleteAll against writers that never stop.
const maxDeletePasses = 10

// DeleteAll empties a module prefix except for the keys keep accepts (nil:
// none). Each pass first runs entities, which deletes the records other stores
// have links to, and then drops the remaining keys. A write that runs
// meanwhile checks its parent record (category, account) in its own
// transaction, so once the parents are gone the next pass sees the last of
// them; the passes end with one that finds nothing.
func DeleteAll(ctx context.Context, e *storage.Engine, prefix []byte, keep func(key []byte) bool, entities func() error) error {
	for range maxDeletePasses {
		if err := entities(); err != nil {
			return err
		}
		deleted, err := e.DeletePrefix(ctx, prefix, keep)
		if err != nil || deleted == 0 {
			return err
		}
	}
	return storage.ErrRetriesExhausted
}

// ImportFunc writes a section PrepareImport checked. The module must be empty
// for the user; callers check IsEmpty first.
type ImportFunc func(ctx context.Context, userID string, res *ImportResult) error

// ToolProvider is optionally implemented by modules that contribute MCP
// tools; Base needs no change because the interface is separate.
type ToolProvider interface {
	RegisterTools(r *mcptool.Registrar)
}

// EntityLocator is optionally implemented by modules whose entities can be
// linked from outside the module (paperless documents). LocateEntity reports
// whether entityType belongs to the module; when it does, it checks that the
// entity exists (storage.ErrNotFound otherwise) and returns its UI path.
type EntityLocator interface {
	LocateEntity(ctx context.Context, userID, entityType string, id uuid.UUID) (path string, owned bool, err error)
}

// ImportResult aggregates per-entity restore counts and warnings.
type ImportResult struct {
	Restored map[string]int `json:"restored"`
	Warnings []string       `json:"warnings"`
}

func NewImportResult() *ImportResult {
	return &ImportResult{Restored: map[string]int{}, Warnings: []string{}}
}

func (r *ImportResult) Add(key string, n int) {
	if n != 0 {
		r.Restored[key] += n
	}
}

func (r *ImportResult) Warnf(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

// InvalidSectionf is an ErrInvalidSection with a reason for the user.
func InvalidSectionf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidSection}, args...)...)
}

// UniqueIDs returns the IDs of the records of a section; what names the kind
// of record in the error for an ID that occurs twice. Storing such a section
// would silently overwrite the first record.
func UniqueIDs[T any](what string, records []T, id func(T) uuid.UUID) (map[uuid.UUID]bool, error) {
	ids := make(map[uuid.UUID]bool, len(records))
	for _, record := range records {
		if ids[id(record)] {
			return nil, InvalidSectionf("%s %s occurs more than once", what, id(record))
		}
		ids[id(record)] = true
	}
	return ids, nil
}

// Prefix builds the canonical per-module key prefix u/{userID}/mod/{moduleID}/.
func Prefix(userID, moduleID string) []byte {
	return []byte("u/" + userID + "/mod/" + moduleID + "/")
}

// Base provides no-op defaults for optional Module methods.
type Base struct{}

func (Base) Seed(context.Context, string) error { return nil }

func (Base) StartBackground(context.Context, *sync.WaitGroup) {}

func (Base) Migrations() []migration.Migration { return nil }

func (Base) PruneDeadLinks(context.Context, string, *ImportResult) error { return nil }

// Registry holds the modules wired into this server instance, in
// registration order.
type Registry struct {
	modules []Module
	byID    map[string]Module
}

func NewRegistry(modules ...Module) *Registry {
	r := &Registry{byID: make(map[string]Module, len(modules))}
	for _, m := range modules {
		r.modules = append(r.modules, m)
		r.byID[m.ID()] = m
	}
	return r
}

func (r *Registry) All() []Module { return r.modules }

func (r *Registry) Get(id string) (Module, bool) {
	m, ok := r.byID[id]
	return m, ok
}

// RegisterTools lets every module that provides tools register them, in
// registration order.
func (r *Registry) RegisterTools(reg *mcptool.Registrar) {
	for _, m := range r.modules {
		if p, ok := m.(ToolProvider); ok {
			p.RegisterTools(reg)
		}
	}
}

func (r *Registry) IDs() []string {
	ids := make([]string, 0, len(r.modules))
	for _, m := range r.modules {
		ids = append(ids, m.ID())
	}
	return ids
}

// Router registers module routes on the shared mux, wrapping every handler
// with the module's gate middleware.
type Router struct {
	mux  Muxer
	gate func(http.Handler) http.Handler
}

// Muxer is the part of *http.ServeMux a Router needs.
type Muxer interface {
	Handle(pattern string, h http.Handler)
}

func NewRouter(mux Muxer, gate func(http.Handler) http.Handler) *Router {
	if gate == nil {
		gate = func(next http.Handler) http.Handler { return next }
	}
	return &Router{mux: mux, gate: gate}
}

func (r *Router) Handle(pattern string, h http.HandlerFunc) {
	r.mux.Handle(pattern, r.gate(h))
}
