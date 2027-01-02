package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validOIDCAPIConfig() *APIConfig {
	cfg := validAPIConfig()
	cfg.AuthEnabled = true
	cfg.OIDC = OIDCConfig{
		Enabled:      true,
		Issuer:       "https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0",
		ClientID:     "client",
		ClientSecret: "secret",
		RedirectURL:  "https://scanorama.example/api/v1/auth/oidc/callback",
	}
	return cfg
}

func TestValidateAPIConfig_OIDCValid(t *testing.T) {
	result := ValidateAPIConfig(validOIDCAPIConfig())
	assertNoError(t, result, "oidc")
}

func TestValidateAPIConfig_OIDCDisabledIsNotChecked(t *testing.T) {
	cfg := validAPIConfig()
	cfg.OIDC = OIDCConfig{Issuer: "not a url"}
	assertNoError(t, ValidateAPIConfig(cfg), "oidc")
}

func TestValidateAPIConfig_OIDCErrors(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*APIConfig)
		field  string
	}{
		{"auth disabled", func(c *APIConfig) { c.AuthEnabled = false }, "oidc.enabled"},
		{"missing issuer", func(c *APIConfig) { c.OIDC.Issuer = "" }, "oidc.issuer"},
		{"relative issuer", func(c *APIConfig) { c.OIDC.Issuer = "/tenant" }, "oidc.issuer"},
		{"http issuer", func(c *APIConfig) { c.OIDC.Issuer = "http://idp.example/tenant" }, "oidc.issuer"},
		{"multi-tenant common", func(c *APIConfig) {
			c.OIDC.Issuer = "https://login.microsoftonline.com/common/v2.0"
		}, "oidc.issuer"},
		{"multi-tenant organizations", func(c *APIConfig) {
			c.OIDC.Issuer = "https://login.microsoftonline.com/organizations/v2.0"
		}, "oidc.issuer"},
		{"missing client id", func(c *APIConfig) { c.OIDC.ClientID = " " }, "oidc.client_id"},
		{"no secret", func(c *APIConfig) { c.OIDC.ClientSecret = "" }, "oidc.client_secret"},
		{"both secrets", func(c *APIConfig) { c.OIDC.ClientSecretFile = "/x" }, "oidc.client_secret"},
		{"missing secret file", func(c *APIConfig) {
			c.OIDC.ClientSecret = ""
			c.OIDC.ClientSecretFile = "/nonexistent/scanorama-oidc-secret"
		}, "oidc.client_secret_file"},
		{"missing redirect", func(c *APIConfig) { c.OIDC.RedirectURL = "" }, "oidc.redirect_url"},
		{"relative redirect", func(c *APIConfig) {
			c.OIDC.RedirectURL = "/api/v1/auth/oidc/callback"
		}, "oidc.redirect_url"},
		{"wrong callback path", func(c *APIConfig) {
			c.OIDC.RedirectURL = "https://scanorama.example/callback"
		}, "oidc.redirect_url"},
		{"scopes without openid", func(c *APIConfig) { c.OIDC.Scopes = []string{"profile"} }, "oidc.scopes"},
		{"unknown role", func(c *APIConfig) {
			c.OIDC.RoleMap = map[string]string{"Scanorama.Root": "root"}
		}, "oidc.role_map"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validOIDCAPIConfig()
			tt.mutate(cfg)
			assertHasError(t, ValidateAPIConfig(cfg), tt.field)
		})
	}
}

func TestValidateAPIConfig_OIDCLoopbackHTTP(t *testing.T) {
	cfg := validOIDCAPIConfig()
	cfg.OIDC.Issuer = "http://127.0.0.1:5556/dex"
	cfg.OIDC.RedirectURL = "http://localhost:8080/api/v1/auth/oidc/callback"
	assertNoError(t, ValidateAPIConfig(cfg), "oidc")

	// Plain http anywhere but loopback is refused: the OIDC cookies are Secure.
	cfg.OIDC.RedirectURL = "http://scanorama.lan/api/v1/auth/oidc/callback"
	assertHasError(t, ValidateAPIConfig(cfg), "oidc.redirect_url")
}

func TestValidateAPIConfig_OIDCIssuerCredentials(t *testing.T) {
	cfg := validOIDCAPIConfig()
	cfg.OIDC.Issuer = "https://fixture-user:fixture-password@idp.example.test/oidc"
	result := ValidateAPIConfig(cfg)
	assertHasError(t, result, "oidc.issuer")
	err := result.AsError()
	require.ErrorContains(t, err, "OIDC issuer must not contain credentials")
	assert.NotContains(t, err.Error(), "fixture-user")
	assert.NotContains(t, err.Error(), "fixture-password")
}

func TestOIDCConfig_ResolveClientSecret(t *testing.T) {
	c := OIDCConfig{ClientSecret: "inline"}
	got, err := c.ResolveClientSecret()
	require.NoError(t, err)
	assert.Equal(t, "inline", got)

	path := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(path, []byte("  from-file\n"), 0o600))
	c = OIDCConfig{ClientSecretFile: path}
	got, err = c.ResolveClientSecret()
	require.NoError(t, err)
	assert.Equal(t, "from-file", got)

	require.NoError(t, os.WriteFile(path, []byte("\n"), 0o600))
	_, err = c.ResolveClientSecret()
	assert.Error(t, err)

	c = OIDCConfig{ClientSecretFile: filepath.Join(t.TempDir(), "missing")}
	_, err = c.ResolveClientSecret()
	assert.Error(t, err)
}

func TestOIDCConfig_Label(t *testing.T) {
	assert.Equal(t, "Microsoft", (&OIDCConfig{}).Label())
	assert.Equal(t, "Contoso", (&OIDCConfig{ButtonLabel: " Contoso "}).Label())
}

func TestValidateAPIConfig_OIDCSecretFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(path, []byte("s"), 0o600))
	cfg := validOIDCAPIConfig()
	cfg.OIDC.ClientSecret = ""
	cfg.OIDC.ClientSecretFile = path
	result := ValidateAPIConfig(cfg)
	assertNoError(t, result, "oidc")
	for _, w := range result.Warnings {
		assert.NotContains(t, w.Field, "client_secret_file", "0600 is fine")
	}

	for _, mode := range []os.FileMode{0o640, 0o604} {
		require.NoError(t, os.Chmod(path, mode))
		result := ValidateAPIConfig(cfg)
		assertNoError(t, result, "oidc")
		assertHasWarning(t, result, "oidc.client_secret_file")
	}
}

func TestOIDCConfig_JSONReadsClientSecretButNeverWritesIt(t *testing.T) {
	var cfg OIDCConfig
	require.NoError(t, safeJSONUnmarshal(
		[]byte(`{"enabled":true,"client_id":"app","client_secret":"s3cret"}`), &cfg))
	assert.True(t, cfg.Enabled)
	assert.Equal(t, "app", cfg.ClientID)
	assert.Equal(t, "s3cret", cfg.ClientSecret)

	out, err := json.Marshal(cfg)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "s3cret")
	assert.NotContains(t, string(out), "client_secret\"")

	// Strict decoding still rejects unknown fields inside the section.
	err = safeJSONUnmarshal([]byte(`{"client_id":"app","clientsecret":"x"}`), &cfg)
	require.Error(t, err)
}

func TestConfig_JSONFileWithInlineOIDCSecretLoads(t *testing.T) {
	var cfg Config
	require.NoError(t, safeJSONUnmarshal(
		[]byte(`{"api":{"oidc":{"enabled":true,"client_secret":"s3cret"}}}`), &cfg))
	assert.Equal(t, "s3cret", cfg.API.OIDC.ClientSecret)
}
