package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
	"github.com/reusing-code/kontor/backend/internal/module"
	"github.com/reusing-code/kontor/backend/internal/paperless"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/version"
)

const (
	exportFormat        = "kontor-export"
	exportFormatVersion = 2
	// MaxImportBytes caps an uploaded export file.
	MaxImportBytes = 64 << 20
)

// PaperlessLinkStore is the slice of paperless.Store the export orchestrator
// needs; the paperless config (base URL, token) is deliberately not exported.
type PaperlessLinkStore interface {
	ListAllLinks(ctx context.Context, userID string) ([]paperless.Link, error)
	ImportLinks(ctx context.Context, userID string, links []paperless.Link) error
}

// SetPaperlessLinks wires the optional paperless document-link store into
// full export/import.
func (h *Handler) SetPaperlessLinks(store PaperlessLinkStore) {
	h.paperlessLinks = store
}

type paperlessSection struct {
	Links []paperless.Link `json:"links"`
}

type exportEnvelope struct {
	Format        string                     `json:"format"`
	FormatVersion int                        `json:"formatVersion"`
	ExportedAt    time.Time                  `json:"exportedAt"`
	AppVersion    string                     `json:"appVersion"`
	Settings      *UserSettings              `json:"settings,omitempty"`
	Paperless     *paperlessSection          `json:"paperless,omitempty"`
	Modules       map[string]json.RawMessage `json:"modules"`
}

// Export streams all module data of the authenticated user as a JSON
// download in the v2 envelope format.
func (h *Handler) Export(w http.ResponseWriter, r *http.Request) {
	h.export(w, r, h.registry.All())
}

// ExportModule streams a single module's data in the same envelope format.
func (h *Handler) ExportModule(w http.ResponseWriter, r *http.Request) {
	m, ok := h.registry.Get(r.PathValue("module"))
	if !ok {
		httputil.Error(h.logger, w, http.StatusNotFound, "unknown module")
		return
	}
	h.export(w, r, []module.Module{m})
}

func (h *Handler) export(w http.ResponseWriter, r *http.Request, modules []module.Module) {
	ctx := r.Context()
	userID := middleware.GetUserID(ctx)

	envelope := exportEnvelope{
		Format:        exportFormat,
		FormatVersion: exportFormatVersion,
		ExportedAt:    time.Now().UTC(),
		AppVersion:    version.Get().Version,
		Modules:       map[string]json.RawMessage{},
	}

	if len(modules) == len(h.registry.All()) {
		settings, err := h.store.GetSettings(ctx, userID)
		if err != nil {
			httputil.StoreError(h.logger, w, err)
			return
		}
		envelope.Settings = &settings

		if h.paperlessLinks != nil {
			links, err := h.paperlessLinks.ListAllLinks(ctx, userID)
			if err != nil {
				httputil.StoreError(h.logger, w, err)
				return
			}
			if len(links) > 0 {
				envelope.Paperless = &paperlessSection{Links: links}
			}
		}
	}

	for _, m := range modules {
		section, err := m.ExportSection(ctx, userID)
		if err != nil {
			httputil.StoreError(h.logger, w, err)
			return
		}
		envelope.Modules[m.ID()] = section
	}

	suffix := ""
	if len(modules) == 1 {
		suffix = "-" + modules[0].ID()
	}
	filename := fmt.Sprintf("kontor-export%s-%s.json", suffix, envelope.ExportedAt.Format("20060102-150405"))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	httputil.WriteJSON(h.logger, w, http.StatusOK, envelope)
}

// Import restores an export file. Every module present in the file must be
// empty for the user; IDs are preserved verbatim so cross-references survive.
// The whole file is checked before anything is written.
func (h *Handler) Import(w http.ResponseWriter, r *http.Request) {
	h.importEnvelope(w, r, "")
}

// ImportModule restores a single module's section from an export file, which
// may be a full export.
func (h *Handler) ImportModule(w http.ResponseWriter, r *http.Request) {
	moduleID := r.PathValue("module")
	if _, ok := h.registry.Get(moduleID); !ok {
		httputil.Error(h.logger, w, http.StatusNotFound, "unknown module")
		return
	}
	h.importEnvelope(w, r, moduleID)
}

func (h *Handler) importEnvelope(w http.ResponseWriter, r *http.Request, onlyModule string) {
	ctx := r.Context()
	userID := middleware.GetUserID(ctx)
	done, ok := h.startDataRun(w, userID)
	if !ok {
		return
	}
	defer done()

	var envelope exportEnvelope
	if err := httputil.ReadJSONLimit(r, &envelope, MaxImportBytes); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid export file")
		return
	}
	if envelope.Format != exportFormat || envelope.FormatVersion != exportFormatVersion {
		httputil.Error(h.logger, w, http.StatusBadRequest, fmt.Sprintf("unsupported export format, expected %s v%d", exportFormat, exportFormatVersion))
		return
	}
	for id := range envelope.Modules {
		if _, ok := h.registry.Get(id); !ok {
			httputil.Error(h.logger, w, http.StatusBadRequest, fmt.Sprintf("export contains unknown module %q", id))
			return
		}
	}

	// Import in registry order so ledger references resolve against already
	// imported items.
	var targets []module.Module
	for _, m := range h.registry.All() {
		if _, present := envelope.Modules[m.ID()]; !present {
			continue
		}
		if onlyModule != "" && m.ID() != onlyModule {
			continue
		}
		targets = append(targets, m)
	}
	if len(targets) == 0 {
		httputil.Error(h.logger, w, http.StatusBadRequest, "export file contains no importable module data")
		return
	}

	for _, m := range targets {
		enabled, err := h.store.ModuleEnabled(ctx, userID, m.ID())
		if err != nil {
			httputil.StoreError(h.logger, w, err)
			return
		}
		if !enabled {
			httputil.Error(h.logger, w, http.StatusConflict, fmt.Sprintf("enable the %s module before importing its data", m.ID()))
			return
		}
		empty, err := m.IsEmpty(ctx, userID)
		if err != nil {
			httputil.StoreError(h.logger, w, err)
			return
		}
		if !empty {
			httputil.Error(h.logger, w, http.StatusConflict, fmt.Sprintf("import requires the %s module to have no data", m.ID()))
			return
		}
	}

	if onlyModule != "" {
		envelope.Paperless, envelope.Settings = nil, nil
	}
	result := module.NewImportResult()
	plan, err := h.prepareImport(ctx, userID, envelope, targets, result)
	if errors.Is(err, module.ErrInvalidSection) {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	if err := h.runImport(ctx, userID, plan, result); err != nil {
		h.importFailed(w, userID, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, result)
}

// errRollbackFailed marks a failed import whose data could not be removed.
var errRollbackFailed = errors.New("rolling back the import failed")

// importFailed says whether a failed import left something behind. The file
// passed all checks, so the reason is one for the log.
func (h *Handler) importFailed(w http.ResponseWriter, userID string, err error) {
	h.logger.Error("import failed", "userId", userID, "error", err)
	body := map[string]string{"error": "the import failed; nothing was changed", "code": "import_failed"}
	if errors.Is(err, errRollbackFailed) {
		body = map[string]string{
			"error": "the import failed and a part of the data is left; delete the data of its modules before the next try",
			"code":  "import_left_data",
		}
	}
	httputil.WriteJSON(h.logger, w, http.StatusInternalServerError, body)
}

// importPlan is an export file whose content is checked.
type importPlan struct {
	modules  []module.Module
	write    []module.ImportFunc
	links    []paperless.Link
	settings *UserSettings
}

// prepareImport checks everything the import will write, before the first
// write. A file that cannot be restored is a module.ErrInvalidSection.
func (h *Handler) prepareImport(ctx context.Context, userID string, envelope exportEnvelope, targets []module.Module, result *module.ImportResult) (importPlan, error) {
	plan := importPlan{modules: targets}
	for _, m := range targets {
		write, err := m.PrepareImport(envelope.Modules[m.ID()], result)
		if err != nil {
			return importPlan{}, err
		}
		plan.write = append(plan.write, write)
	}
	if envelope.Paperless != nil {
		plan.links = h.checkImportedLinks(envelope.Paperless.Links, result)
	}
	if envelope.Settings != nil {
		current, err := h.store.GetSettings(ctx, userID)
		if err != nil {
			return importPlan{}, err
		}
		settings, err := h.checkImportedSettings(current, *envelope.Settings, result)
		if err != nil {
			return importPlan{}, err
		}
		plan.settings = &settings
	}
	return plan, nil
}

// checkImportedLinks leaves out links that can belong to no entity and writes
// the entity IDs the way the store looks them up.
func (h *Handler) checkImportedLinks(links []paperless.Link, result *module.ImportResult) []paperless.Link {
	if h.paperlessLinks == nil {
		result.Warnf("paperless links were not imported")
		return nil
	}
	kept := make([]paperless.Link, 0, len(links))
	unknownType, invalid := 0, 0
	for _, l := range links {
		if !paperless.ValidEntityType(l.EntityType) {
			unknownType++
			continue
		}
		id, err := uuid.Parse(l.EntityID)
		if err != nil || l.DocumentID <= 0 {
			invalid++
			continue
		}
		l.EntityID = id.String()
		kept = append(kept, l)
	}
	if unknownType > 0 {
		result.Warnf("paperless: skipped %d link(s) with an unknown entity type", unknownType)
	}
	if invalid > 0 {
		result.Warnf("paperless: skipped %d link(s) with an invalid entity or document ID", invalid)
	}
	return kept
}

// checkImportedSettings applies the rules of PUT /settings. A module this
// server does not have is left out: the file may come from another version.
func (h *Handler) checkImportedSettings(current, imported UserSettings, result *module.ImportResult) (UserSettings, error) {
	if err := validateSettings(imported.RenewalDays, imported.ReminderFrequency); err != nil {
		return UserSettings{}, module.InvalidSectionf("settings: %v", err)
	}
	if imported.ReminderFrequency == "" {
		imported.ReminderFrequency = current.ReminderFrequency
	}
	disabled := []string{}
	for _, id := range imported.DisabledModules {
		if _, ok := h.registry.Get(id); !ok {
			result.Warnf("settings: ignored the unknown module %q", id)
			continue
		}
		disabled = append(disabled, id)
	}
	imported.DisabledModules = disabled
	return imported, nil
}

// runImport writes a checked file. When a step fails, it brings the modules
// back to what they were. Neither ends with the request: the client is gone
// after a timeout of a proxy, and a part would stay.
func (h *Handler) runImport(ctx context.Context, userID string, plan importPlan, result *module.ImportResult) error {
	ctx = context.WithoutCancel(ctx)
	rollbacks := make([]module.RollbackFunc, 0, len(plan.modules))
	for _, m := range plan.modules {
		rollback, err := m.Checkpoint(userID)
		if err != nil {
			return err
		}
		rollbacks = append(rollbacks, rollback)
	}
	writeCtx, cancel := context.WithTimeout(ctx, dataRunTimeout)
	defer cancel()
	err := h.writeImport(writeCtx, userID, plan, result)
	if err == nil {
		return nil
	}

	rollbackCtx, cancelRollback := context.WithTimeout(ctx, dataRunTimeout)
	defer cancelRollback()
	// The ledger was written last and has links to the others. The document
	// links of the import go with their entities.
	for _, rollback := range slices.Backward(rollbacks) {
		if rollbackErr := rollback(rollbackCtx); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", errRollbackFailed, rollbackErr))
		}
	}
	return err
}

func (h *Handler) writeImport(ctx context.Context, userID string, plan importPlan, result *module.ImportResult) error {
	for _, write := range plan.write {
		if err := write(ctx, userID, result); err != nil {
			return err
		}
	}
	for _, m := range plan.modules {
		if err := m.PruneDeadLinks(ctx, userID, result); err != nil {
			return err
		}
	}
	links, err := importedEntityLinks(ctx, userID, plan, result)
	if err != nil {
		return err
	}
	if len(links) > 0 {
		if err := h.paperlessLinks.ImportLinks(ctx, userID, links); err != nil {
			return err
		}
	}
	// Settings are applied last so imported disabled-module preferences
	// cannot interfere with the import itself.
	if plan.settings != nil {
		return h.store.UpdateSettings(ctx, userID, *plan.settings)
	}
	return nil
}

// importedEntityLinks returns the links whose entity this import stored.
// Exports of older versions also have links of entities deleted before.
func importedEntityLinks(ctx context.Context, userID string, plan importPlan, result *module.ImportResult) ([]paperless.Link, error) {
	kept := make([]paperless.Link, 0, len(plan.links))
	for _, l := range plan.links {
		imported, err := entityIn(ctx, userID, plan.modules, l.EntityType, uuid.MustParse(l.EntityID))
		if err != nil {
			return nil, err
		}
		if imported {
			kept = append(kept, l)
		}
	}
	if skipped := len(plan.links) - len(kept); skipped > 0 {
		result.Warnf("paperless: skipped %d link(s) of entities that are not in the file", skipped)
	}
	return kept, nil
}

// entityIn reports whether one of the modules has the entity.
func entityIn(ctx context.Context, userID string, modules []module.Module, entityType string, id uuid.UUID) (bool, error) {
	for _, m := range modules {
		locator, ok := m.(module.EntityLocator)
		if !ok {
			continue
		}
		_, owned, err := locator.LocateEntity(ctx, userID, entityType, id)
		if errors.Is(err, storage.ErrNotFound) {
			return false, nil
		}
		if err != nil || owned {
			return owned, err
		}
	}
	return false, nil
}
