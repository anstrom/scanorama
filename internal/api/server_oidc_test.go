package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

func oidcTestConfig() *config.Config {
	cfg := createTestConfig()
	cfg.API.AuthEnabled = true
	cfg.API.OIDC = config.OIDCConfig{
		Enabled:      true,
		Issuer:       "https://login.example.test/tenant/v2.0",
		ClientID:     "client",
		ClientSecret: "secret",
		RedirectURL:  "https://scanorama.test/api/v1/auth/oidc/callback",
		ButtonLabel:  "Contoso",
	}
	return cfg
}

func TestNew_OIDCEnabled(t *testing.T) {
	server, err := New(oidcTestConfig(), nil)
	require.NoError(t, err)
	require.NotNil(t, server.oidc)

	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, true, raw["oidc_enabled"])
	assert.Equal(t, "Contoso", raw["oidc_button_label"])
}

func TestNew_OIDCDisabledAnswers404(t *testing.T) {
	cfg := createTestConfig()
	cfg.API.AuthEnabled = true
	server, err := New(cfg, nil)
	require.NoError(t, err)
	assert.Nil(t, server.oidc)

	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/login", http.NoBody))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestNew_OIDCSecretFileMissing(t *testing.T) {
	cfg := oidcTestConfig()
	cfg.API.OIDC.ClientSecret = ""
	cfg.API.OIDC.ClientSecretFile = filepath.Join(t.TempDir(), "missing")
	_, err := New(cfg, nil)
	assert.Error(t, err)
}
