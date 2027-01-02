package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
)

const testKeyID = "12345678-1234-4321-8765-123456789abc"
const testKeyBody = `{"name":"Example dashboard","role":"readonly","notes":"Fixture"}`

type testAPIKeyStore struct {
	list   func(bool, bool) ([]auth.APIKeyInfo, error)
	create func(*auth.GeneratedAPIKey) (*auth.APIKeyInfo, error)
	update func(string, map[string]any) (*auth.APIKeyInfo, error)
	revoke func(string) error
}

func (s testAPIKeyStore) ListAPIKeys(expired, inactive bool) ([]auth.APIKeyInfo, error) {
	return s.list(expired, inactive)
}

func (s testAPIKeyStore) CreateAPIKey(key *auth.GeneratedAPIKey) (*auth.APIKeyInfo, error) {
	return s.create(key)
}

func (s testAPIKeyStore) UpdateAPIKey(id string, changes map[string]any) (*auth.APIKeyInfo, error) {
	return s.update(id, changes)
}

func (s testAPIKeyStore) RevokeAPIKey(id string) error { return s.revoke(id) }

func apiKeyTestRouter(h *APIKeysHandler) *mux.Router {
	router := mux.NewRouter()
	router.HandleFunc("/apikeys", h.List).Methods(http.MethodGet)
	router.HandleFunc("/apikeys", h.Create).Methods(http.MethodPost)
	router.HandleFunc("/apikeys/{id}", h.Update).Methods(http.MethodPut)
	router.HandleFunc("/apikeys/{id}", h.Revoke).Methods(http.MethodDelete)
	return router
}

func TestAPIKeys_CreateDisclosesKeyOnce(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	const fakeConfig = "fake-config-key-that-must-not-be-listed"
	var metadata auth.APIKeyInfo
	var plaintext string
	store := testAPIKeyStore{
		create: func(key *auth.GeneratedAPIKey) (*auth.APIKeyInfo, error) {
			plaintext = key.Key
			metadata = key.KeyInfo
			metadata.ID = testKeyID
			return &metadata, nil
		},
		list: func(expired, inactive bool) ([]auth.APIKeyInfo, error) {
			assert.True(t, expired)
			assert.True(t, inactive)
			return []auth.APIKeyInfo{metadata}, nil
		},
	}
	handler := apiKeyTestRouter(NewAPIKeysHandler(store, true, 1, logger))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/apikeys", strings.NewReader(testKeyBody)))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.NotEmpty(t, plaintext)
	var created map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, plaintext, created["key"])
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/apikeys", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), plaintext)
	assert.NotContains(t, rec.Body.String(), fakeConfig)
	assert.NotContains(t, rec.Body.String(), "key_hash")
	assert.NotContains(t, logs.String(), plaintext)
	var list map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.Equal(t, float64(1), list["config_key_count"])
	require.IsType(t, []any{}, list["keys"])
	keys := list["keys"].([]any)
	require.Len(t, keys, 1)
	row := keys[0].(map[string]any)
	assert.Equal(t, testKeyID, row["id"])
	assert.Equal(t, "Example dashboard", row["name"])
	assert.Equal(t, "readonly", row["role"])
	assert.Equal(t, "Active", row["state"])
	assert.Equal(t, "Fixture", row["notes"])
	assert.NotEmpty(t, row["key_prefix"])
	assert.NotEmpty(t, row["created_at"])
}

func TestAPIKeys_CreateFailureDoesNotDiscloseKey(t *testing.T) {
	var logs bytes.Buffer
	var plaintext string
	store := testAPIKeyStore{
		create: func(key *auth.GeneratedAPIKey) (*auth.APIKeyInfo, error) {
			plaintext = key.Key
			return nil, errors.New("store failed with sensitive detail " + plaintext)
		},
	}
	rec := httptest.NewRecorder()
	apiKeyTestRouter(NewAPIKeysHandler(store, true, 0, slog.New(slog.NewTextHandler(&logs, nil)))).
		ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/apikeys", strings.NewReader(testKeyBody)))
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.NotEmpty(t, plaintext)
	assert.NotContains(t, rec.Body.String(), plaintext)
	assert.NotContains(t, logs.String(), plaintext)
}

func TestAPIKeys_WriteGuards(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body string
		enabled                  bool
		caller                   middleware.ContextKey
		status                   int
	}{
		{"disabled create", http.MethodPost, "/apikeys", testKeyBody, false, "", http.StatusConflict},
		{"disabled update", http.MethodPut, "/apikeys/" + testKeyID, testKeyBody, false, "", http.StatusConflict},
		{"disabled revoke", http.MethodDelete, "/apikeys/" + testKeyID, "", false, "", http.StatusConflict},
		{"header demotion", http.MethodPut, "/apikeys/" + strings.ToUpper(testKeyID), testKeyBody, true,
			middleware.APIKeyInfoKey, http.StatusConflict},
		{"cookie demotion", http.MethodPut, "/apikeys/" + testKeyID, testKeyBody, true,
			middleware.SessionInfoKey, http.StatusConflict},
		{"header revocation", http.MethodDelete, "/apikeys/" + testKeyID, "", true,
			middleware.APIKeyInfoKey, http.StatusConflict},
		{"cookie revocation", http.MethodDelete, "/apikeys/" + testKeyID, "", true,
			middleware.SessionInfoKey, http.StatusConflict},
		{"missing role", http.MethodPost, "/apikeys", `{"name":"Example"}`, true, "", http.StatusBadRequest},
		{"invalid role", http.MethodPut, "/apikeys/" + testKeyID, `{"name":"Example","role":"fake-role"}`, true, "",
			http.StatusBadRequest},
		{"empty role", http.MethodPut, "/apikeys/" + testKeyID, `{"role":""}`, true, "", http.StatusBadRequest},
		{"null role", http.MethodPut, "/apikeys/" + testKeyID, `{"role":null}`, true, "", http.StatusBadRequest},
		{"past expiry", http.MethodPost, "/apikeys",
			`{"name":"Example","role":"admin","expires_at":"2000-01-01T00:00:00Z"}`,
			true, "", http.StatusBadRequest},
		{"invalid ID", http.MethodDelete, "/apikeys/fake-key-id", "", true, "", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			switch tc.caller {
			case middleware.APIKeyInfoKey:
				key := &auth.APIKeyInfo{ID: testKeyID, Role: auth.RoleAdmin}
				req = req.WithContext(context.WithValue(req.Context(), middleware.APIKeyInfoKey, key))
			case middleware.SessionInfoKey:
				session := &auth.SessionInfo{APIKeyID: testKeyID, Role: auth.RoleAdmin}
				req = req.WithContext(context.WithValue(req.Context(), middleware.SessionInfoKey, session))
			}
			rec := httptest.NewRecorder()
			apiKeyTestRouter(NewAPIKeysHandler(testAPIKeyStore{}, tc.enabled, 0, slog.Default())).ServeHTTP(rec, req)
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
		})
	}
}

func TestAPIKeys_UpdateAndRevoke(t *testing.T) {
	var revokeErr error
	store := testAPIKeyStore{
		update: func(id string, changes map[string]any) (*auth.APIKeyInfo, error) {
			assert.Equal(t, testKeyID, id)
			want := map[string]any{"name": "Example dashboard", "role": "readonly", "notes": "Fixture"}
			assert.Equal(t, want, changes)
			return &auth.APIKeyInfo{ID: id, Name: "Example dashboard", Role: auth.RoleReadonly}, nil
		},
		revoke: func(id string) error {
			assert.Equal(t, testKeyID, id)
			return revokeErr
		},
	}
	handler := apiKeyTestRouter(NewAPIKeysHandler(store, true, 0, slog.Default()))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/apikeys/"+testKeyID, strings.NewReader(testKeyBody)))
	require.Equal(t, http.StatusOK, rec.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	assert.Equal(t, "readonly", raw["role"])
	assert.NotContains(t, raw, "key")

	for _, tc := range []struct {
		err  error
		code int
	}{
		{nil, http.StatusNoContent},
		{sql.ErrNoRows, http.StatusNotFound},
		{auth.ErrAPIKeyAlreadyRevoked, http.StatusConflict},
		{errors.New("store unavailable"), http.StatusInternalServerError},
	} {
		revokeErr = tc.err
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/apikeys/"+testKeyID, http.NoBody))
		assert.Equal(t, tc.code, rec.Code)
	}
}

func TestAPIKeys_SelfEditDoesNotWriteRole(t *testing.T) {
	store := testAPIKeyStore{update: func(id string, changes map[string]any) (*auth.APIKeyInfo, error) {
		assert.Equal(t, testKeyID, id)
		assert.Equal(t, map[string]any{"name": "New name"}, changes)
		// Another admin could have demoted this key since authentication.
		return &auth.APIKeyInfo{ID: id, Name: "New name", Role: auth.RoleOperator}, nil
	}}
	req := httptest.NewRequest(http.MethodPut, "/apikeys/"+testKeyID,
		strings.NewReader(`{"name":"New name","role":"admin"}`))
	caller := &auth.APIKeyInfo{ID: testKeyID, Role: auth.RoleAdmin}
	req = req.WithContext(context.WithValue(req.Context(), middleware.APIKeyInfoKey, caller))
	rec := httptest.NewRecorder()
	apiKeyTestRouter(NewAPIKeysHandler(store, true, 0, slog.Default())).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"role":"operator"`)
}

func TestAPIKeys_NotesOnlyRetainsCurrentRole(t *testing.T) {
	store := testAPIKeyStore{update: func(id string, changes map[string]any) (*auth.APIKeyInfo, error) {
		assert.Equal(t, testKeyID, id)
		assert.Equal(t, map[string]any{"notes": "Edited after demotion"}, changes)
		return &auth.APIKeyInfo{ID: id, Role: auth.RoleOperator, Notes: "Edited after demotion"}, nil
	}}
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"notes":"Edited after demotion"}`)
	req := httptest.NewRequest(http.MethodPut, "/apikeys/"+testKeyID, body)
	apiKeyTestRouter(NewAPIKeysHandler(store, true, 0, slog.Default())).ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"role":"operator"`)
}
