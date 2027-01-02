package handlers

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

type mockSessionAuthenticator struct {
	enabled           bool
	validateSessionFn func(ctx context.Context, token string) bool
	sessionFn         func(ctx context.Context, token string) (*auth.SessionInfo, error)
	loginFn           func(ctx context.Context, apiKey string, ttl time.Duration) (string, time.Time, error)
	logoutFn          func(ctx context.Context, token string) error
}

func (m *mockSessionAuthenticator) Enabled() bool { return m.enabled }
func (m *mockSessionAuthenticator) Session(ctx context.Context, token string) (*auth.SessionInfo, error) {
	if m.sessionFn != nil {
		return m.sessionFn(ctx, token)
	}
	if !m.validateSessionFn(ctx, token) {
		return nil, auth.ErrSessionNotFound
	}
	return &auth.SessionInfo{Method: auth.SessionMethodAPIKey, DisplayName: "ui", Role: auth.RoleOperator}, nil
}
func (m *mockSessionAuthenticator) Login(
	ctx context.Context, apiKey string, ttl time.Duration,
) (string, time.Time, error) {
	return m.loginFn(ctx, apiKey, ttl)
}
func (m *mockSessionAuthenticator) Logout(ctx context.Context, token string) error {
	return m.logoutFn(ctx, token)
}

func decodeRaw(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func sessionCookieFrom(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	return nil
}

func postSession(h *AuthSessionHandler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/session", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.CreateSession(w, req)
	return w
}

func TestAuthSession_GetSession(t *testing.T) {
	m := &mockSessionAuthenticator{
		enabled:           true,
		validateSessionFn: func(_ context.Context, token string) bool { return token == "good" },
	}
	h := NewAuthSessionHandler(m, createTestLogger())

	t.Run("signed in", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "good"})
		w := httptest.NewRecorder()
		h.GetSession(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		raw := decodeRaw(t, w)
		assert.Equal(t, true, raw["auth_enabled"])
		assert.Equal(t, true, raw["authenticated"])
		user, ok := raw["user"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "operator", user["role"])
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	})

	t.Run("no cookie", func(t *testing.T) {
		w := httptest.NewRecorder()
		h.GetSession(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody))
		raw := decodeRaw(t, w)
		assert.Equal(t, true, raw["auth_enabled"])
		assert.Equal(t, false, raw["authenticated"])
	})

	t.Run("client gone", func(t *testing.T) {
		h := NewAuthSessionHandler(&mockSessionAuthenticator{
			enabled: true,
			sessionFn: func(ctx context.Context, _ string) (*auth.SessionInfo, error) {
				return nil, fmt.Errorf("look up session: %w", ctx.Err())
			},
		}, createTestLogger())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody).WithContext(ctx)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "good"})
		w := httptest.NewRecorder()
		h.GetSession(w, req)
		assert.Equal(t, statusClientClosedRequest, w.Code)
	})

	t.Run("unknown session", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "forged"})
		w := httptest.NewRecorder()
		h.GetSession(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, false, decodeRaw(t, w)["authenticated"])
	})

	t.Run("database outage is not signed out", func(t *testing.T) {
		h := NewAuthSessionHandler(&mockSessionAuthenticator{
			enabled: true,
			sessionFn: func(context.Context, string) (*auth.SessionInfo, error) {
				return nil, fmt.Errorf("%w: dial tcp 192.0.2.5:5432", auth.ErrStoreUnavailable)
			},
		}, createTestLogger())
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "good"})
		w := httptest.NewRecorder()
		h.GetSession(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		raw := decodeRaw(t, w)
		assert.NotContains(t, raw, "authenticated")
		assert.NotContains(t, raw["message"], "192.0.2.5", "the cause is logged, not sent")
	})

	t.Run("auth disabled", func(t *testing.T) {
		h := NewAuthSessionHandler(&mockSessionAuthenticator{}, createTestLogger())
		w := httptest.NewRecorder()
		h.GetSession(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody))
		raw := decodeRaw(t, w)
		assert.Equal(t, false, raw["auth_enabled"])
		assert.Equal(t, false, raw["authenticated"])
	})
}

// TestSessionCookie_Secure pins when the session cookie carries Secure: on
// every request that reached the server over HTTPS, directly or through a
// TLS-terminating proxy, and never on plain HTTP.
func TestSessionCookie_Secure(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		tls        bool
		proto      []string
		want       bool
	}{
		{name: "direct HTTP", remoteAddr: "192.0.2.10:51000", want: false},
		{name: "direct TLS", remoteAddr: "192.0.2.10:51000", tls: true, want: true},
		{name: "nginx on loopback forwards https", remoteAddr: "127.0.0.1:41000",
			proto: []string{"https"}, want: true},
		{name: "nginx on loopback forwards http", remoteAddr: "127.0.0.1:41000",
			proto: []string{"http"}, want: false},
		{name: "header value is case-insensitive", remoteAddr: "127.0.0.1:41000",
			proto: []string{"HTTPS"}, want: true},
		{name: "any hop of a proxy chain was https", remoteAddr: "127.0.0.1:41000",
			proto: []string{"https, http"}, want: true},
		{name: "repeated header", remoteAddr: "127.0.0.1:41000",
			proto: []string{"http", "https"}, want: true},
		{name: "forwarded http never downgrades TLS", remoteAddr: "192.0.2.10:51000", tls: true,
			proto: []string{"http"}, want: true},
		// An untrusted peer can only make its own cookie stricter: its browser
		// refuses a Secure cookie over plain HTTP, nobody else is affected.
		{name: "untrusted peer forging https gets Secure", remoteAddr: "198.51.100.7:51000",
			proto: []string{"https"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/session", http.NoBody)
			req.RemoteAddr = tt.remoteAddr
			if tt.tls {
				req.TLS = &tls.ConnectionState{}
			}
			for _, p := range tt.proto {
				req.Header.Add("X-Forwarded-Proto", p)
			}
			assert.Equal(t, tt.want, sessionCookie(req, "tok").Secure)
		})
	}
}

func TestAuthSession_CreateSession(t *testing.T) {
	exp := time.Now().Add(auth.RememberedSessionTTL)
	var gotTTL time.Duration
	m := &mockSessionAuthenticator{
		enabled: true,
		loginFn: func(_ context.Context, key string, ttl time.Duration) (string, time.Time, error) {
			gotTTL = ttl
			switch key {
			case "sk_good":
				return "tok", exp, nil
			case "sk_nodb":
				return "", time.Time{}, auth.ErrSessionsUnavailable
			case "sk_dbdown":
				return "", time.Time{}, fmt.Errorf("%w: connection refused", auth.ErrStoreUnavailable)
			case "sk_boom":
				return "", time.Time{}, errors.New("no randomness")
			}
			return "", time.Time{}, auth.ErrInvalidCredentials
		},
	}
	h := NewAuthSessionHandler(m, createTestLogger())

	t.Run("session cookie on success", func(t *testing.T) {
		w := postSession(h, `{"api_key":"sk_good"}`)
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, true, decodeRaw(t, w)["authenticated"])
		assert.Equal(t, auth.SessionTTL, gotTTL)

		c := sessionCookieFrom(w)
		require.NotNil(t, c)
		assert.Equal(t, "tok", c.Value)
		assert.True(t, c.HttpOnly)
		assert.Equal(t, http.SameSiteStrictMode, c.SameSite)
		assert.Equal(t, "/", c.Path)
		assert.False(t, c.Secure, "plain HTTP must not set Secure or the browser drops the cookie")
		assert.Zero(t, c.MaxAge, "non-remembered session is a browser-session cookie")
	})

	t.Run("remember sets a persistent cookie", func(t *testing.T) {
		w := postSession(h, `{"api_key":"sk_good","remember":true}`)
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, auth.RememberedSessionTTL, gotTTL)
		c := sessionCookieFrom(w)
		require.NotNil(t, c)
		assert.Equal(t, int(auth.RememberedSessionTTL.Seconds()), c.MaxAge)
	})

	t.Run("Secure behind a TLS proxy and on TLS", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/session",
			strings.NewReader(`{"api_key":"sk_good"}`))
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.CreateSession(w, req)
		assert.True(t, sessionCookieFrom(w).Secure)

		req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/session",
			strings.NewReader(`{"api_key":"sk_good"}`))
		req.TLS = &tls.ConnectionState{}
		w = httptest.NewRecorder()
		h.CreateSession(w, req)
		assert.True(t, sessionCookieFrom(w).Secure)
	})

	t.Run("re-sign-in ends the replaced session", func(t *testing.T) {
		var loggedOut []string
		m.logoutFn = func(_ context.Context, token string) error {
			loggedOut = append(loggedOut, token)
			if token == "old-broken" {
				return errors.New("db down")
			}
			return nil
		}
		defer func() { m.logoutFn = nil }()

		for _, old := range []string{"old-tok", "old-broken"} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/session",
				strings.NewReader(`{"api_key":"sk_good"}`))
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: old})
			w := httptest.NewRecorder()
			h.CreateSession(w, req)
			assert.Equal(t, http.StatusOK, w.Code, "a failed cleanup must not block sign-in")
			assert.Equal(t, "tok", sessionCookieFrom(w).Value)
		}
		assert.Equal(t, []string{"old-tok", "old-broken"}, loggedOut)
	})

	t.Run("failed sign-in keeps the existing session", func(t *testing.T) {
		m.logoutFn = func(context.Context, string) error {
			t.Fatal("Logout must not run when sign-in fails")
			return nil
		}
		defer func() { m.logoutFn = nil }()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/session",
			strings.NewReader(`{"api_key":"sk_bad"}`))
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "still-valid"})
		w := httptest.NewRecorder()
		h.CreateSession(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	errorCases := []struct {
		name   string
		body   string
		status int
	}{
		{"invalid key", `{"api_key":"sk_bad"}`, http.StatusUnauthorized},
		{"missing key", `{"api_key":"  "}`, http.StatusBadRequest},
		{"malformed JSON", `{`, http.StatusBadRequest},
		{"unknown field", `{"api_key":"sk_good","user":"x"}`, http.StatusBadRequest},
		{"no database", `{"api_key":"sk_nodb"}`, http.StatusServiceUnavailable},
		{"database outage", `{"api_key":"sk_dbdown"}`, http.StatusServiceUnavailable},
		{"internal failure", `{"api_key":"sk_boom"}`, http.StatusInternalServerError},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			w := postSession(h, tc.body)
			assert.Equal(t, tc.status, w.Code)
			assert.Nil(t, sessionCookieFrom(w))
			assert.NotEmpty(t, decodeRaw(t, w)["message"])
		})
	}

	t.Run("client gone", func(t *testing.T) {
		h := NewAuthSessionHandler(&mockSessionAuthenticator{
			enabled: true,
			loginFn: func(ctx context.Context, _ string, _ time.Duration) (string, time.Time, error) {
				return "", time.Time{}, fmt.Errorf("validate API key: %w", ctx.Err())
			},
		}, createTestLogger())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/session",
			strings.NewReader(`{"api_key":"sk_good"}`)).WithContext(ctx)
		w := httptest.NewRecorder()
		h.CreateSession(w, req)
		assert.Equal(t, statusClientClosedRequest, w.Code)
		assert.Nil(t, sessionCookieFrom(w))
	})

	t.Run("auth disabled", func(t *testing.T) {
		h := NewAuthSessionHandler(&mockSessionAuthenticator{}, createTestLogger())
		w := postSession(h, `{"api_key":"sk_good"}`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestAuthSession_DeleteSession(t *testing.T) {
	var loggedOut string
	m := &mockSessionAuthenticator{
		enabled: true,
		logoutFn: func(_ context.Context, token string) error {
			if token == "boom" {
				return errors.New("db down")
			}
			loggedOut = token
			return nil
		},
	}
	h := NewAuthSessionHandler(m, createTestLogger())

	t.Run("ends the session and clears the cookie", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/session", http.NoBody)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "tok"})
		w := httptest.NewRecorder()
		h.DeleteSession(w, req)
		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Equal(t, "tok", loggedOut)
		c := sessionCookieFrom(w)
		require.NotNil(t, c)
		assert.Equal(t, -1, c.MaxAge)
	})

	t.Run("no cookie is fine", func(t *testing.T) {
		w := httptest.NewRecorder()
		h.DeleteSession(w, httptest.NewRequest(http.MethodDelete, "/api/v1/auth/session", http.NoBody))
		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("store failure still clears the cookie", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/session", http.NoBody)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "boom"})
		w := httptest.NewRecorder()
		h.DeleteSession(w, req)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		c := sessionCookieFrom(w)
		require.NotNil(t, c)
		assert.Equal(t, -1, c.MaxAge)
		assert.NotEmpty(t, decodeRaw(t, w)["message"])
	})
}

func TestAuthSession_GetSessionReportsUserAndOIDC(t *testing.T) {
	m := &mockSessionAuthenticator{
		enabled: true,
		sessionFn: func(_ context.Context, token string) (*auth.SessionInfo, error) {
			if token != "oidc" {
				return nil, auth.ErrSessionNotFound
			}
			return &auth.SessionInfo{Method: auth.SessionMethodOIDC, DisplayName: "Ada", Role: auth.RoleOperator}, nil
		},
	}
	h := NewAuthSessionHandler(m, createTestLogger()).WithOIDC("Microsoft")

	t.Run("signed in through OIDC", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "oidc"})
		w := httptest.NewRecorder()
		h.GetSession(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		raw := decodeRaw(t, w)
		assert.Equal(t, true, raw["authenticated"])
		assert.Equal(t, true, raw["oidc_enabled"])
		assert.Equal(t, "Microsoft", raw["oidc_button_label"])
		user, ok := raw["user"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "Ada", user["display_name"])
		assert.Equal(t, "operator", user["role"])
		assert.Equal(t, "oidc", user["auth_method"])
	})
	t.Run("signed out still advertises OIDC", func(t *testing.T) {
		w := httptest.NewRecorder()
		h.GetSession(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody))
		raw := decodeRaw(t, w)
		assert.Equal(t, false, raw["authenticated"])
		assert.Equal(t, true, raw["oidc_enabled"])
		assert.NotContains(t, raw, "user")
	})
	t.Run("OIDC not reported when auth is off", func(t *testing.T) {
		off := NewAuthSessionHandler(&mockSessionAuthenticator{}, createTestLogger()).WithOIDC("Microsoft")
		w := httptest.NewRecorder()
		off.GetSession(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", http.NoBody))
		raw := decodeRaw(t, w)
		assert.Equal(t, false, raw["oidc_enabled"])
	})
}
