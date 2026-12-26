package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/auth/oidctest"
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

func TestOIDCSignInTimeout(t *testing.T) {
	for writeTimeout, want := range map[time.Duration]time.Duration{
		0:                auth.DefaultOIDCSignInTimeout,
		time.Second:      800 * time.Millisecond,
		10 * time.Second: 8 * time.Second, // the default
		time.Minute:      auth.DefaultOIDCSignInTimeout,
	} {
		assert.Equal(t, want, oidcSignInTimeout(writeTimeout), writeTimeout)
	}
}

// A provider that accepts connections and never answers must still end in the
// error page: past the write timeout the browser would get an empty reply.
func TestOIDC_HangingProviderGetsErrorPage(t *testing.T) {
	start := func(t *testing.T, p *oidctest.Provider) (*httptest.Server, *http.Client) {
		t.Helper()
		cfg := oidcTestConfig()
		cfg.API.WriteTimeout = time.Second
		cfg.API.OIDC.Issuer = p.Issuer()
		cfg.API.OIDC.ClientID = oidctest.ClientID
		cfg.API.OIDC.ClientSecret = oidctest.ClientSecret
		server, err := New(cfg, nil)
		require.NoError(t, err)
		ts := httptest.NewUnstartedServer(server.httpServer.Handler)
		ts.Config.WriteTimeout = server.httpServer.WriteTimeout
		ts.Start()
		t.Cleanup(ts.Close)
		client := ts.Client()
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return ts, client
	}
	assertErrorPage := func(t *testing.T, resp *http.Response) {
		t.Helper()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
		assert.Contains(t, resp.Header.Get("Content-Type"), "text/html")
		assert.Contains(t, string(body), "sign in with an API key")
	}

	t.Run("login", func(t *testing.T) {
		p := oidctest.New(t)
		p.Hang = map[string]bool{oidctest.DiscoveryPath: true}
		ts, client := start(t, p)
		resp, err := client.Get(ts.URL + "/api/v1/auth/oidc/login")
		require.NoError(t, err)
		defer resp.Body.Close()
		assertErrorPage(t, resp)
	})

	t.Run("callback", func(t *testing.T) {
		p := oidctest.New(t)
		ts, client := start(t, p)
		resp, err := client.Get(ts.URL + "/api/v1/auth/oidc/login")
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusFound, resp.StatusCode)
		code, state := p.Authorize(t, resp.Header.Get("Location"), oidctest.TokenOptions{})

		p.Hang = map[string]bool{oidctest.TokenPath: true}
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/auth/oidc/callback?"+
			url.Values{"code": {code}, "state": {state}}.Encode(), http.NoBody)
		require.NoError(t, err)
		for _, c := range resp.Cookies() {
			req.AddCookie(c)
		}
		resp2, err := client.Do(req)
		require.NoError(t, err)
		defer resp2.Body.Close()
		assertErrorPage(t, resp2)
	})
}
