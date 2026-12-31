package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/auth/oidctest"
)

const oidcRedirect = "https://scanorama.test/api/v1/auth/oidc/callback"

const oidcMarker = "oidc-response-marker"

func TestOIDCSecurity_CallbackLogsStepWithoutProviderData(t *testing.T) {
	const tokenError = `{"error":"invalid_grant","error_description":"` + oidcMarker + `"}`
	const unknownError = `{"error":"` + oidcMarker + `"}`
	for _, tc := range []struct {
		step, path   string
		status       int
		body, detail string
		claims       map[string]any
	}{
		{"key fetch", oidctest.KeysPath, http.StatusServiceUnavailable, oidcMarker, "", nil},
		{"key fetch", oidctest.KeysPath, http.StatusOK, oidcMarker, "", nil},
		{"token exchange", oidctest.TokenPath, http.StatusBadRequest, tokenError, "invalid_grant", nil},
		{"token exchange", oidctest.TokenPath, http.StatusBadRequest, unknownError, "unknown_error", nil},
		{"token exchange", oidctest.TokenPath, http.StatusOK, oidcMarker, "", nil},
		{"verification", "", 0, "", "", map[string]any{"iss": oidcMarker}},
		{"claims", "", 0, "", "", map[string]any{"name": []string{oidcMarker}}},
		{"role mapping", "", 0, "", "", map[string]any{"roles": []string{oidcMarker}}},
	} {
		t.Run(tc.step+" "+http.StatusText(tc.status)+" "+tc.detail, func(t *testing.T) {
			p := oidctest.New(t)
			if tc.path != "" {
				p.Responses = map[string]http.HandlerFunc{
					tc.path: func(w http.ResponseWriter, _ *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(tc.status)
						_, _ = w.Write([]byte(tc.body))
					},
				}
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			o, err := auth.NewOIDC(auth.OIDCSettings{
				Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
				RedirectURL: oidcRedirect,
			}, logger)
			require.NoError(t, err)
			f := &oidcFixture{handler: NewOIDCHandler(o, &mockOIDCSessions{}, logger)}
			authURL, cookie := f.start(t, "")
			code, state := p.Authorize(t, authURL, oidctest.TokenOptions{Claims: tc.claims})
			w := f.callback(t, callbackQuery(code, state), cookie)
			if tc.step == "role mapping" {
				assert.Equal(t, http.StatusForbidden, w.Code)
			} else {
				assert.Equal(t, http.StatusBadGateway, w.Code)
				assert.Contains(t, logs.String(), "OIDC sign-in could not be verified")
			}
			assert.Contains(t, logs.String(), p.Issuer())
			assert.Contains(t, logs.String(), tc.step)
			if tc.status != 0 {
				assert.Contains(t, logs.String(), fmt.Sprintf("HTTP %d", tc.status))
			}
			if tc.detail != "" {
				assert.Contains(t, logs.String(), tc.detail)
			}
			assert.NotContains(t, logs.String(), oidcMarker)
			assert.NotContains(t, w.Body.String(), oidcMarker)
		})
	}
}

type failedOIDCFlow struct{}

func (failedOIDCFlow) Issuer() string { return "https://example.com" }

func (failedOIDCFlow) BeginLogin(context.Context, bool) (authURL, stateCookie string, err error) {
	return "", "", fmt.Errorf("%w: %s", auth.ErrOIDCNotReady, oidcMarker)
}

func (failedOIDCFlow) FinishLogin(context.Context, string, string, string) (*auth.OIDCLogin, error) {
	return nil, fmt.Errorf("%w: %s", auth.ErrOIDCInvalidToken, oidcMarker)
}

func TestOIDCSecurity_HandlerWarningsOmitFlowErrorText(t *testing.T) {
	var logs bytes.Buffer
	h := NewOIDCHandler(failedOIDCFlow{}, &mockOIDCSessions{}, slog.New(slog.NewTextHandler(&logs, nil)))
	for _, tc := range []struct {
		handler       http.HandlerFunc
		message, step string
		status        int
	}{
		{h.Login, "OIDC sign-in could not start", "provider unavailable", http.StatusServiceUnavailable},
		{h.Callback, "OIDC sign-in could not be verified", "verification", http.StatusBadGateway},
	} {
		logs.Reset()
		w := httptest.NewRecorder()
		tc.handler(w, httptest.NewRequest(http.MethodGet, "/", http.NoBody))
		assert.Equal(t, tc.status, w.Code)
		assert.Contains(t, logs.String(), tc.message)
		assert.Contains(t, logs.String(), tc.step)
		assert.Contains(t, logs.String(), failedOIDCFlow{}.Issuer())
		assert.NotContains(t, logs.String(), oidcMarker)
		assert.NotContains(t, w.Body.String(), oidcMarker)
	}
}

type mockOIDCSessions struct {
	created []auth.OIDCIdentity
	ttls    []time.Duration
	err     error
	logouts []string
}

func (m *mockOIDCSessions) LoginOIDC(
	_ context.Context, id auth.OIDCIdentity, ttl time.Duration,
) (string, time.Time, error) {
	if m.err != nil {
		return "", time.Time{}, m.err
	}
	m.created = append(m.created, id)
	m.ttls = append(m.ttls, ttl)
	return "session-token", time.Now().Add(ttl), nil
}

func (m *mockOIDCSessions) Logout(_ context.Context, token string) error {
	m.logouts = append(m.logouts, token)
	return nil
}

type oidcFixture struct {
	provider *oidctest.Provider
	sessions *mockOIDCSessions
	handler  *OIDCHandler
}

func newOIDCFixture(t *testing.T) *oidcFixture {
	t.Helper()
	p := oidctest.New(t)
	o, err := auth.NewOIDC(auth.OIDCSettings{
		Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret, RedirectURL: oidcRedirect,
	}, createTestLogger())
	require.NoError(t, err)
	require.NoError(t, o.Discover(context.Background()))
	s := &mockOIDCSessions{}
	return &oidcFixture{provider: p, sessions: s, handler: NewOIDCHandler(o, s, createTestLogger())}
}

func cookieNamed(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// start runs GET /auth/oidc/login and returns the provider URL and the login
// state cookie.
func (f *oidcFixture) start(t *testing.T, query string) (authURL string, state *http.Cookie) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/login"+query, http.NoBody)
	w := httptest.NewRecorder()
	f.handler.Login(w, req)
	require.Equal(t, http.StatusFound, w.Code)
	state = cookieNamed(w, auth.OIDCLoginCookieName)
	require.NotNil(t, state)
	// Secure even though httptest serves plain http: the flow only runs over https.
	assert.True(t, state.Secure, "the login state cookie is always Secure")
	return w.Header().Get("Location"), state
}

func (f *oidcFixture) callback(t *testing.T, query string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/callback?"+query, http.NoBody)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.handler.Callback(w, req)
	return w
}

func callbackQuery(code, state string) string {
	return url.Values{"code": {code}, "state": {state}}.Encode()
}

func adminClaims() oidctest.TokenOptions {
	return oidctest.TokenOptions{Claims: map[string]any{
		"roles": []any{"Scanorama.Admin"}, "oid": "oid-1", "name": "Ada Lovelace",
	}}
}

func TestOIDCHandler_LoginRedirect(t *testing.T) {
	f := newOIDCFixture(t)
	authURL, state := f.start(t, "")
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(authURL, f.provider.Issuer()+"/authorize?"))
	assert.Equal(t, oidcRedirect, u.Query().Get("redirect_uri"))
	assert.True(t, state.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, state.SameSite)
	assert.Equal(t, "/api/v1/auth/oidc", state.Path)
	assert.Equal(t, int(auth.OIDCLoginTTL.Seconds()), state.MaxAge)
}

func TestOIDCHandler_LoginProviderDown(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(down.Close)
	o, err := auth.NewOIDC(auth.OIDCSettings{
		Issuer: down.URL, ClientID: "c", ClientSecret: "s", RedirectURL: oidcRedirect,
	}, createTestLogger())
	require.NoError(t, err)
	h := NewOIDCHandler(o, &mockOIDCSessions{}, createTestLogger())
	w := httptest.NewRecorder()
	h.Login(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/login", http.NoBody))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
}

func TestOIDCHandler_CallbackHappyPath(t *testing.T) {
	f := newOIDCFixture(t)
	authURL, state := f.start(t, "?remember=true")
	code, st := f.provider.Authorize(t, authURL, adminClaims())

	old := &http.Cookie{Name: auth.SessionCookieName, Value: "old-session"}
	w := f.callback(t, callbackQuery(code, st), state, old)
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	assert.Equal(t, "/", w.Header().Get("Location"))

	require.Len(t, f.sessions.created, 1)
	assert.Equal(t, auth.OIDCIdentity{
		Issuer: f.provider.Issuer(), Subject: "oid-1", DisplayName: "Ada Lovelace", Role: auth.RoleAdmin,
	}, f.sessions.created[0])
	assert.Equal(t, auth.RememberedSessionTTL, f.sessions.ttls[0])
	assert.Equal(t, []string{"old-session"}, f.sessions.logouts)

	sess := cookieNamed(w, auth.SessionCookieName)
	require.NotNil(t, sess)
	assert.Equal(t, "session-token", sess.Value)
	assert.True(t, sess.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, sess.SameSite)
	assert.True(t, sess.Secure, "a session from OIDC sign-in is always Secure")
	assert.Equal(t, int(auth.RememberedSessionTTL.Seconds()), sess.MaxAge)
	cleared := cookieNamed(w, auth.OIDCLoginCookieName)
	require.NotNil(t, cleared)
	assert.Equal(t, -1, cleared.MaxAge, "the login state is single-use")
	assert.True(t, cleared.Secure)
}

func TestOIDCHandler_CallbackSessionCookieNotRemembered(t *testing.T) {
	f := newOIDCFixture(t)
	authURL, state := f.start(t, "")
	code, st := f.provider.Authorize(t, authURL, adminClaims())
	w := f.callback(t, callbackQuery(code, st), state)
	require.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, auth.SessionTTL, f.sessions.ttls[0])
	assert.Zero(t, cookieNamed(w, auth.SessionCookieName).MaxAge, "a browser-session cookie")
}

func TestOIDCHandler_CallbackFailures(t *testing.T) {
	tests := []struct {
		name   string
		run    func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder
		status int
		text   string
	}{
		{"bad state", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, state := f.start(t, "")
			code, st := f.provider.Authorize(t, authURL, adminClaims())
			return f.callback(t, callbackQuery(code, st+"x"), state)
		}, http.StatusBadRequest, "expired"},
		{"no login cookie", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, _ := f.start(t, "")
			code, st := f.provider.Authorize(t, authURL, adminClaims())
			return f.callback(t, callbackQuery(code, st))
		}, http.StatusBadRequest, "expired"},
		{"bad nonce", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, state := f.start(t, "")
			opts := adminClaims()
			opts.Claims["nonce"] = "other"
			code, st := f.provider.Authorize(t, authURL, opts)
			return f.callback(t, callbackQuery(code, st), state)
		}, http.StatusBadGateway, "could not be verified"},
		{"wrong audience", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, state := f.start(t, "")
			opts := adminClaims()
			opts.Claims["aud"] = "another-app"
			code, st := f.provider.Authorize(t, authURL, opts)
			return f.callback(t, callbackQuery(code, st), state)
		}, http.StatusBadGateway, "could not be verified"},
		{"wrong issuer", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, state := f.start(t, "")
			opts := adminClaims()
			opts.Claims["iss"] = "https://login.example/other-tenant/v2.0"
			code, st := f.provider.Authorize(t, authURL, opts)
			return f.callback(t, callbackQuery(code, st), state)
		}, http.StatusBadGateway, "could not be verified"},
		{"expired token", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, state := f.start(t, "")
			opts := adminClaims()
			opts.Claims["exp"] = time.Now().Add(-10 * time.Minute).Unix()
			code, st := f.provider.Authorize(t, authURL, opts)
			return f.callback(t, callbackQuery(code, st), state)
		}, http.StatusBadGateway, "could not be verified"},
		{"alg none", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, state := f.start(t, "")
			opts := adminClaims()
			opts.Alg = "none"
			code, st := f.provider.Authorize(t, authURL, opts)
			return f.callback(t, callbackQuery(code, st), state)
		}, http.StatusBadGateway, "could not be verified"},
		{"alg HS256", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, state := f.start(t, "")
			opts := adminClaims()
			opts.Alg = "HS256"
			code, st := f.provider.Authorize(t, authURL, opts)
			return f.callback(t, callbackQuery(code, st), state)
		}, http.StatusBadGateway, "could not be verified"},
		{"no role", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			authURL, state := f.start(t, "")
			code, st := f.provider.Authorize(t, authURL, oidctest.TokenOptions{
				Claims: map[string]any{"roles": []any{"Other.Role"}},
			})
			return f.callback(t, callbackQuery(code, st), state)
		}, http.StatusForbidden, "no Scanorama role"},
		{"provider access_denied", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			return f.callback(t, "error=access_denied&error_description=nope")
		}, http.StatusForbidden, "denied access"},
		{"provider error code", func(t *testing.T, f *oidcFixture) *httptest.ResponseRecorder {
			return f.callback(t, "error=server_error")
		}, http.StatusBadRequest, "(server_error)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOIDCFixture(t)
			w := tt.run(t, f)
			assert.Equal(t, tt.status, w.Code)
			assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
			assert.Contains(t, w.Body.String(), tt.text)
			assert.NotContains(t, w.Body.String(), "<script>")
			assert.Empty(t, f.sessions.created, "no session without a verified sign-in")
			assert.Nil(t, cookieNamed(w, auth.SessionCookieName))
		})
	}
}

func TestOIDCSecurity_ProviderErrorOmitsUnrecognizedText(t *testing.T) {
	var logs bytes.Buffer
	f := &oidcFixture{handler: NewOIDCHandler(failedOIDCFlow{}, nil, slog.New(slog.NewTextHandler(&logs, nil)))}
	w := f.callback(t, url.Values{"error": {"<script>" + oidcMarker + "</script>"}}.Encode())
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "The sign-in provider reported an error")
	assert.NotContains(t, w.Body.String(), "<script>")
	assert.NotContains(t, w.Body.String(), oidcMarker)
	assert.NotContains(t, logs.String(), oidcMarker)
}

func TestOIDCHandler_CallbackSessionStoreError(t *testing.T) {
	f := newOIDCFixture(t)
	for err, status := range map[error]int{
		auth.ErrSessionsUnavailable:       http.StatusServiceUnavailable,
		auth.ErrStoreUnavailable:          http.StatusServiceUnavailable,
		errors.New("unexpected identity"): http.StatusInternalServerError,
	} {
		f.sessions.err = err
		authURL, state := f.start(t, "")
		code, st := f.provider.Authorize(t, authURL, adminClaims())
		w := f.callback(t, callbackQuery(code, st), state)
		assert.Equal(t, status, w.Code, err)
	}
}

func TestOIDCSecurity_SessionLogsOmitSubjectAndStoreDetails(t *testing.T) {
	f := newOIDCFixture(t)
	var logs bytes.Buffer
	f.handler = NewOIDCHandler(f.handler.flow, f.sessions, slog.New(slog.NewTextHandler(&logs, nil)))
	for _, err := range []error{nil, errors.New(oidcMarker)} {
		f.sessions.err = err
		authURL, cookie := f.start(t, "")
		opts := adminClaims()
		opts.Claims["oid"] = oidcMarker
		code, state := f.provider.Authorize(t, authURL, opts)
		w := f.callback(t, callbackQuery(code, state), cookie)
		if err == nil {
			assert.Equal(t, http.StatusFound, w.Code)
		} else {
			assert.Equal(t, http.StatusInternalServerError, w.Code)
		}
		assert.Contains(t, logs.String(), f.provider.Issuer())
		assert.NotContains(t, logs.String(), oidcMarker)
		logs.Reset()
	}
}

func TestOIDCHandler_RateLimit(t *testing.T) {
	f := newOIDCFixture(t)
	var last int
	for range oidcCallbackRateLimit + 1 {
		w := f.callback(t, "state=x&code=y")
		last = w.Code
		if last == http.StatusTooManyRequests {
			assert.NotEmpty(t, w.Header().Get("Retry-After"))
		}
	}
	assert.Equal(t, http.StatusTooManyRequests, last)

	// The callback budget is spent; login has its own.
	_, _ = f.start(t, "")

	for range oidcLoginRateLimit {
		w := httptest.NewRecorder()
		f.handler.Login(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/login", http.NoBody))
		last = w.Code
		if last == http.StatusTooManyRequests {
			assert.NotEmpty(t, w.Header().Get("Retry-After"))
		}
	}
	assert.Equal(t, http.StatusTooManyRequests, last)
	f.handler.CleanupRateLimits()
}

func TestOIDCHandler_NotEnabled(t *testing.T) {
	h := NewOIDCHandler(nil, &mockOIDCSessions{}, createTestLogger())
	for _, path := range []string{"/api/v1/auth/oidc/login", "/api/v1/auth/oidc/callback?code=x&state=y"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, http.NoBody)
		if strings.Contains(path, "callback") {
			h.Callback(w, req)
		} else {
			h.Login(w, req)
		}
		assert.Equal(t, http.StatusNotFound, w.Code, path)
		assert.Contains(t, w.Body.String(), "not enabled")
	}
}
