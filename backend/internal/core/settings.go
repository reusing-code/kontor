package core

import (
	"errors"
	"net/http"
	"slices"

	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
	"golang.org/x/crypto/bcrypt"
)

var validReminderFrequencies = map[string]bool{
	"disabled": true,
	"weekly":   true,
	"biweekly": true,
	"monthly":  true,
}

func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	settings, err := h.store.GetSettings(r.Context(), userID)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, h.settingsResponse(settings))
}

func (h *Handler) settingsResponse(settings UserSettings) SettingsResponse {
	enabled := []string{}
	for _, id := range h.registry.IDs() {
		if !slices.Contains(settings.DisabledModules, id) {
			enabled = append(enabled, id)
		}
	}
	return SettingsResponse{
		RenewalDays:       settings.RenewalDays,
		ReminderFrequency: settings.ReminderFrequency,
		EnabledModules:    enabled,
	}
}

type moduleStatus struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// ListModules reports every available module and whether the user has it
// enabled.
func (h *Handler) ListModules(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	settings, err := h.store.GetSettings(r.Context(), userID)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	statuses := []moduleStatus{}
	for _, id := range h.registry.IDs() {
		statuses = append(statuses, moduleStatus{ID: id, Enabled: !slices.Contains(settings.DisabledModules, id)})
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, statuses)
}

type updateSettingsRequest struct {
	RenewalDays       int       `json:"renewalDays"`
	ReminderFrequency string    `json:"reminderFrequency"`
	EnabledModules    *[]string `json:"enabledModules,omitempty"`
}

// validateSettings checks new settings; an empty frequency keeps the current
// one.
func validateSettings(renewalDays int, reminderFrequency string) error {
	if renewalDays < 1 || renewalDays > 365 {
		return errors.New("renewalDays must be between 1 and 365")
	}
	if reminderFrequency != "" && !validReminderFrequencies[reminderFrequency] {
		return errors.New("reminderFrequency must be one of: disabled, weekly, biweekly, monthly")
	}
	return nil
}

func (h *Handler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req updateSettingsRequest
	if err := httputil.ReadJSON(r, &req); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := validateSettings(req.RenewalDays, req.ReminderFrequency); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}

	userID := middleware.GetUserID(r.Context())
	current, err := h.store.GetSettings(r.Context(), userID)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	current.RenewalDays = req.RenewalDays
	if req.ReminderFrequency != "" {
		current.ReminderFrequency = req.ReminderFrequency
	}

	var newlyEnabled []string
	if req.EnabledModules != nil {
		for _, id := range *req.EnabledModules {
			if _, ok := h.registry.Get(id); !ok {
				httputil.Error(h.logger, w, http.StatusBadRequest, "unknown module: "+id)
				return
			}
		}
		disabled := []string{}
		for _, id := range h.registry.IDs() {
			if !slices.Contains(*req.EnabledModules, id) {
				disabled = append(disabled, id)
			} else if slices.Contains(current.DisabledModules, id) {
				newlyEnabled = append(newlyEnabled, id)
			}
		}
		current.DisabledModules = disabled
	}

	if err := h.store.UpdateSettings(r.Context(), userID, current); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	// Re-enabled modules get their defaults seeded again (idempotent).
	for _, id := range newlyEnabled {
		if m, ok := h.registry.Get(id); ok {
			if err := m.Seed(r.Context(), userID); err != nil {
				h.logger.Error("seeding re-enabled module", "module", id, "error", err)
			}
		}
	}

	httputil.WriteJSON(h.logger, w, http.StatusOK, h.settingsResponse(current))
}

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	var req changePasswordRequest
	if err := httputil.ReadJSON(r, &req); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if req.CurrentPassword == "" || req.NewPassword == "" {
		httputil.Error(h.logger, w, http.StatusBadRequest, "currentPassword and newPassword are required")
		return
	}
	if msg := checkNewPassword(req.NewPassword); msg != "" {
		httputil.Error(h.logger, w, http.StatusBadRequest, msg)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		h.logger.Error("hashing password", "error", err)
		httputil.Error(h.logger, w, http.StatusInternalServerError, "internal error")
		return
	}

	userID := middleware.GetUserID(r.Context())
	user, err := h.store.UpdateUserFn(r.Context(), userID, func(u *User) error {
		if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.CurrentPassword)) != nil {
			return errIncorrectPassword
		}
		u.PasswordHash = string(hash)
		u.TokenVersion++
		return nil
	})
	if errors.Is(err, errIncorrectPassword) {
		httputil.Error(h.logger, w, http.StatusBadRequest, errIncorrectPassword.Error())
		return
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	// The bump ends every other session; this one continues with a new token.
	token, err := h.issueToken(user)
	if err != nil {
		h.logger.Error("issuing token", "error", err)
		httputil.Error(h.logger, w, http.StatusInternalServerError, "internal error")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httputil.WriteJSON(h.logger, w, http.StatusOK, changePasswordResponse{Token: token})
}

type changePasswordResponse struct {
	Token string `json:"token"`
}

// errIncorrectPassword is a 400, not a 401, so the frontend does not treat it
// as an expired session.
var errIncorrectPassword = errors.New("current password is incorrect")

type changeEmailRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewEmail        string `json:"newEmail"`
}

// ChangeEmail moves the user to a new address. Sessions stay valid: the JWT
// subject is the user ID.
func (h *Handler) ChangeEmail(w http.ResponseWriter, r *http.Request) {
	var req changeEmailRequest
	if err := httputil.ReadJSON(r, &req); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if req.CurrentPassword == "" || req.NewEmail == "" {
		httputil.Error(h.logger, w, http.StatusBadRequest, "currentPassword and newEmail are required")
		return
	}
	email, err := normalizeEmail(req.NewEmail)
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid email")
		return
	}

	userID := middleware.GetUserID(r.Context())
	user, err := h.store.GetUserByID(r.Context(), userID)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.CurrentPassword)) != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, errIncorrectPassword.Error())
		return
	}

	user, err = h.store.ChangeEmail(r.Context(), userID, email)
	if errors.Is(err, ErrEmailTaken) {
		httputil.Error(h.logger, w, http.StatusConflict, "email already registered")
		return
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, user)
}
