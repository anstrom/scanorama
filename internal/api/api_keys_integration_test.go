//go:build integration

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
)

func TestAPIKeyRolesOnExistingSession(t *testing.T) {
	database := newScratchDatabase(t)
	const admin = "fake-config-admin-for-integration"
	cfg := createTestConfig()
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{admin}
	cfg.API.RateLimitEnabled = false
	server, err := New(cfg, database)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Stop() })

	send := func(method, path, body, key string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("X-API-Key", key)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		server.GetRouter().ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code, "%s %s: %s", method, path, rec.Body.String())
		return rec
	}

	created := send(http.MethodPost, "/apikeys", `{"name":"Example scanner","role":"admin"}`,
		admin, nil, http.StatusCreated)
	var key handlers.CreatedAPIKeyResponse
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &key))
	require.NotEmpty(t, key.Key)
	assert.Equal(t, "no-store", created.Header().Get("Cache-Control"))
	path := "/apikeys/" + key.KeyInfo.ID
	signedIn := send(http.MethodPost, "/auth/session", `{"api_key":"`+key.Key+`"}`, "", nil, http.StatusOK)
	cookies := signedIn.Result().Cookies()
	require.Len(t, cookies, 1)
	session := cookies[0]
	require.Equal(t, auth.SessionCookieName, session.Name)

	checkRole := func(want string) {
		t.Helper()
		sessionState := send(http.MethodGet, "/auth/session", "", "", session, http.StatusOK)
		var reply handlers.AuthSessionResponse
		require.NoError(t, json.Unmarshal(sessionState.Body.Bytes(), &reply))
		require.NotNil(t, reply.User)
		assert.Equal(t, want, reply.User.Role)
	}
	checkRole(auth.RoleAdmin)
	list := send(http.MethodGet, "/apikeys", "", "", session, http.StatusOK)
	assert.NotContains(t, list.Body.String(), key.Key)
	assert.NotContains(t, list.Body.String(), admin)
	assert.NotContains(t, list.Body.String(), "key_hash")

	const operator = `{"name":"Example scanner","role":"operator"}`
	send(http.MethodPut, path, operator, key.Key, nil, http.StatusConflict)
	send(http.MethodDelete, path, "", key.Key, nil, http.StatusConflict)
	send(http.MethodPut, path, operator, "", session, http.StatusConflict)
	send(http.MethodDelete, path, "", "", session, http.StatusConflict)

	send(http.MethodPut, path, operator, admin, nil, http.StatusOK)
	checkRole(auth.RoleOperator)
	edited := send(http.MethodPut, path, `{"notes":"Edited after demotion"}`, admin, nil, http.StatusOK)
	assert.Contains(t, edited.Body.String(), `"role":"operator"`)
	checkRole(auth.RoleOperator)
	send(http.MethodGet, "/apikeys", "", "", session, http.StatusForbidden)
	send(http.MethodGet, "/ws/logs", "", "", session, http.StatusForbidden)
	send(http.MethodGet, "/apikeys", "", key.Key, nil, http.StatusForbidden)

	// Create a scan record without starting a worker or sending traffic.
	const scanBody = `{"name":"Example scan","targets":["192.0.2.10"],"scan_type":"connect","ports":"80"}`
	scan := send(http.MethodPost, "/scans", scanBody, key.Key, nil, http.StatusCreated)
	var result handlers.ScanResponse
	require.NoError(t, json.Unmarshal(scan.Body.Bytes(), &result))
	var starter db.Starter
	err = database.GetContext(t.Context(), &starter, "SELECT started_by FROM scan_jobs WHERE id = $1", result.ID)
	require.NoError(t, err)
	assert.Equal(t, db.Starter{Kind: db.StarterAPIKey, ID: "key " + key.KeyInfo.ID, Name: "Example scanner"}, starter)

	send(http.MethodDelete, path, "", admin, nil, http.StatusNoContent)
	send(http.MethodGet, "/apikeys", "", "", session, http.StatusUnauthorized)
	send(http.MethodGet, "/apikeys", "", key.Key, nil, http.StatusUnauthorized)
	rejected := send(http.MethodPut, "/apikeys/"+key.Key, operator, admin, nil, http.StatusBadRequest)
	assert.NotContains(t, rejected.Body.String(), key.Key)
	rejected = send(http.MethodGet, "/apikeys/"+key.Key, "", admin, nil, http.StatusMethodNotAllowed)
	assert.NotContains(t, rejected.Body.String(), key.Key)
	for _, entry := range server.ringBuffer.Recent(100) {
		encoded, err := json.Marshal(entry)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), key.Key)
	}
}
