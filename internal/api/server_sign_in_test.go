package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth/oidctest"
)

const (
	signInPath     = "/api/v1/admin/sign-in"
	signInTestPath = signInPath + "/test"
	signInTestKey  = "example-api-key"
)

func TestSignInRoutes_HideSecretsAndProviderText(t *testing.T) {
	const secret = "fixture-client-secret-value"
	const providerText = "fixture-private-provider-text"
	p := oidctest.New(t)
	p.Responses = map[string]http.HandlerFunc{
		oidctest.DiscoveryPath: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, providerText, http.StatusServiceUnavailable)
		},
	}
	file := filepath.Join(t.TempDir(), "fixture-secret-file-path")
	require.NoError(t, os.WriteFile(file, []byte(secret), 0o600))
	for _, secretFile := range []string{"", file} {
		cfg := oidcTestConfig()
		cfg.API.APIKeys = []string{signInTestKey}
		cfg.API.OIDC.Issuer = p.Issuer()
		cfg.API.OIDC.ClientSecret = secret
		cfg.API.OIDC.ClientSecretFile = secretFile
		cfg.API.OIDC.RoleMap = map[string]string{"second-admin": "admin", "first-admin": "admin"}
		if secretFile != "" {
			cfg.API.OIDC.ClientSecret = ""
		}
		server, err := New(cfg, nil)
		require.NoError(t, err)

		get := signInRequest(t, server, http.MethodGet, signInPath, http.StatusOK)
		assert.Equal(t, true, get["auth_required"])
		assert.Equal(t, []any{}, get["environment_variables"])
		assert.Equal(t, map[string]any{"state": "unchecked", "full_check": false}, get["connection"])
		assert.Equal(t, map[string]any{
			"enabled": true, "issuer": p.Issuer(), "client_id": cfg.API.OIDC.ClientID,
			"redirect_url": cfg.API.OIDC.RedirectURL, "scopes": []any{"openid", "profile", "email"},
			"role_claim": "roles", "button_label": "Contoso", "client_secret_set": true,
		}, get["single_sign_on"])
		roles, ok := get["roles"].([]any)
		require.True(t, ok)
		require.Len(t, roles, 3)
		assert.Equal(t, []any{"first-admin", "second-admin"}, roles[0].(map[string]any)["claim_values"])
		assert.Equal(t, []any{}, roles[2].(map[string]any)["claim_values"])

		test := signInRequest(t, server, http.MethodPost, signInTestPath, http.StatusOK)
		assert.Equal(t, "unreachable", test["state"])
		assert.Equal(t, "The discovery document request returned HTTP 503.", test["reason"])
		assert.NotEmpty(t, test["checked_at"])
		updated := signInRequest(t, server, http.MethodGet, signInPath, http.StatusOK)
		assert.Equal(t, test, updated["connection"])

		// Check the error returned by discovery and the existing login log too.
		err = server.oidc.Discover(t.Context())
		require.Error(t, err)
		w := httptest.NewRecorder()
		server.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/login", http.NoBody))
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		logs, errLog := json.Marshal(server.ringBuffer.Recent(100))
		require.NoError(t, errLog)
		assert.Contains(t, string(logs), "OIDC sign-in could not start")
		for _, value := range []any{get, test, updated, w.Body.String(), err.Error(), string(logs)} {
			encoded, encodeErr := json.Marshal(value)
			require.NoError(t, encodeErr)
			for _, private := range []string{secret, filepath.Base(file), providerText} {
				assert.NotContains(t, string(encoded), private)
			}
		}
	}
}

func TestSignInRoutes_AuthDisabled(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)
	get := signInRequest(t, server, http.MethodGet, signInPath, http.StatusOK)
	assert.Equal(t, false, get["auth_required"])
	assert.Equal(t, false, get["single_sign_on"].(map[string]any)["enabled"])
	assert.Equal(t, "single sign-on is not enabled",
		signInRequest(t, server, http.MethodPost, signInTestPath, http.StatusNotFound)["message"])
}

func TestSignInRoutes_OmitCredentialsFromAddresses(t *testing.T) {
	for _, tc := range []struct {
		name, issuer, expected string
	}{
		{"malformed issuer", "fixture-user:fixture-password@idp.example.test", ""},
		{"other scheme", "ftp://fixture-user:fixture-password@idp.example.test", ""},
		{"issuer with credentials", "https://fixture-user:fixture-password@idp.example.test/oidc?code=private#token",
			"https://idp.example.test/oidc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := createTestConfig()
			cfg.API.OIDC.Issuer = tc.issuer
			cfg.API.OIDC.RedirectURL = "https://demo:pw@inventory.example.test/callback?code=private#token"
			server, err := New(cfg, nil)
			require.NoError(t, err)
			answer := signInRequest(t, server, http.MethodGet, signInPath, http.StatusOK)
			provider := answer["single_sign_on"].(map[string]any)
			assert.Equal(t, tc.expected, provider["issuer"])
			assert.Equal(t, "https://inventory.example.test/callback", provider["redirect_url"])
		})
	}
}

func signInRequest(t *testing.T, server *Server, method, path string, status int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, http.NoBody)
	req.Header.Set("X-API-Key", signInTestKey)
	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}
