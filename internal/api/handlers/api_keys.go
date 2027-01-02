package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
)

type apiKeyStore interface {
	ListAPIKeys(showExpired, showInactive bool) ([]auth.APIKeyInfo, error)
	CreateAPIKey(*auth.GeneratedAPIKey) (*auth.APIKeyInfo, error)
	UpdateAPIKey(string, map[string]any) (*auth.APIKeyInfo, error)
	RevokeAPIKey(string) error
}

// APIKeysHandler serves API key management behind the router's admin role check.
type APIKeysHandler struct {
	store      apiKeyStore
	enabled    bool
	configKeys int
	logger     *slog.Logger
}

// NewAPIKeysHandler takes the configured key count without handling config secrets.
func NewAPIKeysHandler(store apiKeyStore, enabled bool, configKeys int, logger *slog.Logger) *APIKeysHandler {
	return &APIKeysHandler{store: store, enabled: enabled, configKeys: configKeys,
		logger: logger.With("handler", "api_keys")}
}

// ManagedAPIKey is the display-safe metadata of one database key.
type ManagedAPIKey struct {
	ID         string     `json:"id" binding:"required" format:"uuid"`
	Name       string     `json:"name" binding:"required"`
	KeyPrefix  string     `json:"key_prefix" binding:"required"`
	Role       string     `json:"role" binding:"required" enums:"admin,operator,readonly"`
	State      string     `json:"state" binding:"required" enums:"Active,Expired,Revoked,Inactive"`
	CreatedAt  time.Time  `json:"created_at" binding:"required"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Notes      string     `json:"notes,omitempty"`
}

func managedAPIKey(key *auth.APIKeyInfo) ManagedAPIKey {
	return ManagedAPIKey{
		ID: key.ID, Name: key.Name, KeyPrefix: key.KeyPrefix, Role: key.Role,
		State: key.Status(), CreatedAt: key.CreatedAt, LastUsedAt: key.LastUsedAt,
		ExpiresAt: key.ExpiresAt, Notes: key.Notes,
	}
}

// APIKeysResponse describes the database keys and counts the config keys.
type APIKeysResponse struct {
	Keys           []ManagedAPIKey `json:"keys" binding:"required"`
	ConfigKeyCount int             `json:"config_key_count" binding:"required"`
}

// UpdateAPIKeyRequest is the metadata that may be changed after creation.
type UpdateAPIKeyRequest struct {
	Name  string `json:"name,omitempty" maxlength:"255"`
	Role  string `json:"role,omitempty" enums:"admin,operator,readonly"`
	Notes string `json:"notes,omitempty"`
}

// CreateAPIKeyRequest adds optional expiration to the metadata.
type CreateAPIKeyRequest struct {
	Name      string     `json:"name" binding:"required" maxlength:"255"`
	Role      string     `json:"role" binding:"required" enums:"admin,operator,readonly"`
	Notes     string     `json:"notes,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// CreatedAPIKeyResponse is the one-time response that contains the full key.
type CreatedAPIKeyResponse struct {
	Key     string        `json:"key" binding:"required"`
	KeyInfo ManagedAPIKey `json:"key_info" binding:"required"`
}

// List lists keys with their display-safe metadata.
//
// @Summary List API keys
// @Tags Auth
// @Produce json
// @Success 200 {object} APIKeysResponse
// @Failure 401,403,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /apikeys [get]
// @ID listAPIKeys
func (h *APIKeysHandler) List(w http.ResponseWriter, r *http.Request) {
	if !h.storeAvailable(w, r) {
		return
	}
	keys, err := h.store.ListAPIKeys(true, true)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	resp := APIKeysResponse{Keys: make([]ManagedAPIKey, 0, len(keys)), ConfigKeyCount: h.configKeys}
	for i := range keys {
		resp.Keys = append(resp.Keys, managedAPIKey(&keys[i]))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, resp)
}

// Create persists the key hash and discloses the key in this response only.
//
// @Summary Create an API key
// @Description Returns the full key once. The response must not be cached.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body CreateAPIKeyRequest true "API key metadata"
// @Success 201 {object} CreatedAPIKeyResponse
// @Header 201 {string} Cache-Control "no-store"
// @Failure 400,401,403,409,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /apikeys [post]
// @ID createAPIKey
func (h *APIKeysHandler) Create(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.canWrite(w, r) {
		return
	}
	var req CreateAPIKeyRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, errors.New("provide valid API key metadata"))
		return
	}
	if err := req.validate(); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now()) {
		writeError(w, r, http.StatusBadRequest, errors.New("expiration must be in the future"))
		return
	}
	generated, err := auth.GenerateAPIKey(strings.TrimSpace(req.Name), req.Role)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	generated.KeyInfo.Notes = req.Notes
	generated.KeyInfo.ExpiresAt = req.ExpiresAt
	created, err := h.store.CreateAPIKey(generated)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	h.logChange(r, created.ID, "created")
	if err := SendJSON(w, r, http.StatusCreated, CreatedAPIKeyResponse{
		Key: generated.Key, KeyInfo: managedAPIKey(created),
	}); err != nil {
		h.logger.Error("Could not send new API key", "request_id", getRequestIDFromContext(r.Context()))
	}
}

// Update edits a database key's metadata.
//
// @Summary Edit an API key
// @Description Updates only the fields supplied in the request.
// @Tags Auth
// @Accept json
// @Produce json
// @Param id path string true "API key ID" format(uuid)
// @Param body body UpdateAPIKeyRequest true "API key metadata"
// @Success 200 {object} ManagedAPIKey
// @Failure 400,401,403,404,409,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /apikeys/{id} [put]
// @ID updateAPIKey
func (h *APIKeysHandler) Update(w http.ResponseWriter, r *http.Request) {
	if !h.canWrite(w, r) {
		return
	}
	id, ok := managedKeyID(w, r)
	if !ok {
		return
	}
	var req UpdateAPIKeyRequest
	fields, err := parseJSONWithFields(r, &req)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, errors.New("provide valid API key metadata"))
		return
	}
	changes, err := req.changes(fields)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if id == middleware.CallerAPIKeyID(r.Context()) {
		if role, set := changes["role"]; set && role != auth.RoleAdmin {
			writeError(w, r, http.StatusConflict, errors.New("you cannot demote the API key you signed in with"))
			return
		}
		// A concurrent demotion by another admin must survive a self-edit.
		delete(changes, "role")
	}
	updated, err := h.store.UpdateAPIKey(id, changes)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	if len(changes) > 0 {
		h.logChange(r, id, "updated")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, managedAPIKey(updated))
}

// Revoke deactivates a database key and ends its sessions.
//
// @Summary Revoke an API key
// @Tags Auth
// @Param id path string true "API key ID" format(uuid)
// @Success 204
// @Failure 400,401,403,404,409,500,503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /apikeys/{id} [delete]
// @ID revokeAPIKey
func (h *APIKeysHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	if !h.canWrite(w, r) {
		return
	}
	id, ok := managedKeyID(w, r)
	if !ok {
		return
	}
	if id == middleware.CallerAPIKeyID(r.Context()) {
		writeError(w, r, http.StatusConflict, errors.New("you cannot revoke the API key you signed in with"))
		return
	}
	if err := h.store.RevokeAPIKey(id); err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	h.logChange(r, id, "revoked")
	w.WriteHeader(http.StatusNoContent)
}

func (req CreateAPIKeyRequest) validate() error {
	if err := auth.ValidateKeyName(strings.TrimSpace(req.Name)); err != nil {
		return err
	}
	if !auth.IsSessionRole(req.Role) {
		return errors.New("role must be admin, operator or readonly")
	}
	return auth.ValidateKeyNotes(req.Notes)
}

func (req UpdateAPIKeyRequest) changes(fields map[string]json.RawMessage) (map[string]any, error) {
	changes := make(map[string]any, len(fields))
	for field := range fields {
		switch field {
		case "name":
			name := strings.TrimSpace(req.Name)
			if err := auth.ValidateKeyName(name); err != nil {
				return nil, err
			}
			changes[field] = name
		case "role":
			if !auth.IsSessionRole(req.Role) {
				return nil, errors.New("role must be admin, operator or readonly")
			}
			changes[field] = req.Role
		case "notes":
			if err := auth.ValidateKeyNotes(req.Notes); err != nil {
				return nil, err
			}
			changes[field] = req.Notes
		default:
			return nil, errors.New("provide valid API key metadata")
		}
	}
	return changes, nil
}

func managedKeyID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil || id == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, errors.New("a valid API key ID is required"))
		return "", false
	}
	return id.String(), true
}

func (h *APIKeysHandler) canWrite(w http.ResponseWriter, r *http.Request) bool {
	if !h.enabled {
		writeError(w, r, http.StatusConflict, errors.New("enable API authentication to change API keys"))
		return false
	}
	return h.storeAvailable(w, r)
}

func (h *APIKeysHandler) storeAvailable(w http.ResponseWriter, r *http.Request) bool {
	if h.store == nil {
		writeError(w, r, http.StatusServiceUnavailable, errors.New("API key management requires a database"))
		return false
	}
	return true
}

func (h *APIKeysHandler) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, r, http.StatusNotFound, errors.New("API key not found"))
	case errors.Is(err, auth.ErrAPIKeyAlreadyRevoked):
		writeError(w, r, http.StatusConflict, auth.ErrAPIKeyAlreadyRevoked)
	default:
		// Driver errors may contain bound values. Keep them out of logs and responses.
		h.logger.Error("API key operation failed", "method", r.Method,
			"request_id", getRequestIDFromContext(r.Context()))
		writeError(w, r, http.StatusInternalServerError, errors.New("API key operation failed"))
	}
}

func (h *APIKeysHandler) logChange(r *http.Request, id, action string) {
	caller, _ := identityCaller(r.Context())
	h.logger.Info("API key changed", "action", action, "key_id", id, "caller", caller,
		"request_id", getRequestIDFromContext(r.Context()))
}
