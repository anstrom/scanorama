package middleware

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
)

// memSessions is an in-memory auth.SessionStore.
type memSessions struct {
	byHash    map[string]*auth.Session
	lookupErr error
}

// fakeKeys is an auth.KeyValidator that fails every lookup with err.
type fakeKeys struct{ err error }

func (f *fakeKeys) LookupActiveAPIKeyRole(context.Context, string, time.Time) (string, error) {
	return "", f.err
}

func (f *fakeKeys) ValidateAPIKey(context.Context, string) (*auth.APIKeyInfo, error) {
	return nil, f.err
}

func (m *memSessions) CreateSession(_ context.Context, h string, c auth.Credential, exp time.Time) error {
	s := &auth.Session{ExpiresAt: exp}
	if c.OIDC != nil {
		s.OIDCIssuer = sql.NullString{String: c.OIDC.Issuer, Valid: true}
		s.OIDCSubject = sql.NullString{String: c.OIDC.Subject, Valid: true}
		s.Role = sql.NullString{String: c.OIDC.Role, Valid: true}
		s.DisplayName = sql.NullString{String: c.OIDC.DisplayName, Valid: true}
	} else if c.APIKey != nil {
		s.APIKeyID = sql.NullString{String: c.APIKey.ID, Valid: true}
		s.Role = sql.NullString{String: c.APIKey.Role, Valid: true}
	} else {
		s.ConfigKeyHash = sql.NullString{String: c.ConfigKeyHash, Valid: true}
	}
	m.byHash[h] = s
	return nil
}

func (m *memSessions) ListSessions(context.Context, time.Time) ([]auth.Session, error) {
	return nil, nil
}

func (m *memSessions) DeleteSessionByID(context.Context, string) (bool, error) { return false, nil }

func (m *memSessions) DeleteOIDCSessions(context.Context, string, string) (int64, error) {
	return 0, nil
}

func (m *memSessions) LookupSession(_ context.Context, h string, _ time.Time) (*auth.Session, error) {
	if m.lookupErr != nil {
		return nil, m.lookupErr
	}
	if s, ok := m.byHash[h]; ok {
		return s, nil
	}
	return nil, sql.ErrNoRows
}

func (m *memSessions) DeleteSession(_ context.Context, h string) error {
	delete(m.byHash, h)
	return nil
}

func (m *memSessions) DeleteExpiredSessions(context.Context, time.Time) (int64, error) { return 0, nil }

func newSessionTestHandler(t *testing.T) (handler http.Handler, token string) {
	t.Helper()
	a := auth.NewAuthenticatorWith(true, []string{"cfg-key"}, nil, &memSessions{byHash: map[string]*auth.Session{}})
	token, _, err := a.Login(context.Background(), "cfg-key", time.Hour)
	require.NoError(t, err)
	handler = AuthenticationWith(a, createTestLogger())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	return handler, token
}

func TestAuthenticationWith_SessionCookie(t *testing.T) {
	h, token := newSessionTestHandler(t)
	const (
		uiHost      = "scanorama.lan:8080"
		uiOrigin    = "http://" + uiHost
		otherOrigin = "http://other.lan"
	)

	tests := []struct {
		name   string
		method string
		path   string
		cookie string
		origin string
		host   string
		status int
	}{
		{"valid session GET", http.MethodGet, "/api/v1/hosts", token, "", "", http.StatusOK},
		// GET is safe; WebSocket origins are checked by the upgrader.
		{"cross-origin GET", http.MethodGet, "/api/v1/ws", token, "http://evil.example", "", http.StatusOK},
		{"unknown session", http.MethodGet, "/api/v1/hosts", "forged", "", "", http.StatusUnauthorized},
		{"same-origin POST", http.MethodPost, "/api/v1/scans", token, uiOrigin, uiHost, http.StatusOK},
		{"POST without Origin", http.MethodPost, "/api/v1/scans", token, "", "", http.StatusOK},
		{"cross-origin POST", http.MethodPost, "/api/v1/scans", token, otherOrigin, uiHost, http.StatusForbidden},
		{"cross-origin DELETE", http.MethodDelete, "/api/v1/scans/1", token, otherOrigin, uiHost, http.StatusForbidden},
		{"session endpoint is public", http.MethodGet, "/api/v1/auth/session", "", "", "", http.StatusOK},
		{"no credentials", http.MethodGet, "/api/v1/hosts", "", "", "", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, http.NoBody)
			if tt.cookie != "" {
				req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: tt.cookie})
			}
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if tt.host != "" {
				req.Host = tt.host
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			assert.Equal(t, tt.status, w.Code)
		})
	}
}

func TestAuthenticationWith_DatabaseOutage(t *testing.T) {
	sessions := &memSessions{byHash: map[string]*auth.Session{}}
	keys := &fakeKeys{err: auth.ErrInvalidCredentials}
	a := auth.NewAuthenticatorWith(true, []string{"cfg-key"}, keys, sessions)
	token, _, err := a.Login(context.Background(), "cfg-key", time.Hour)
	require.NoError(t, err)
	reached := false
	h := AuthenticationWith(a, createTestLogger())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	do := func(key, cookie string) (*httptest.ResponseRecorder, bool) {
		reached = false
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody)
		if key != "" {
			req.Header.Set("X-API-Key", key)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w, reached
	}
	w, _ := do("sk_db", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)

	down := errors.New("dial tcp 192.0.2.5:5432: connection refused")
	keys.err, sessions.lookupErr = down, down
	for name, credentials := range map[string][2]string{
		"API key":        {"sk_db", ""},
		"session cookie": {"", token},
	} {
		w, passed := do(credentials[0], credentials[1])
		assert.Equal(t, http.StatusServiceUnavailable, w.Code, name)
		assert.False(t, passed, name)
		assert.NotContains(t, w.Body.String(), "192.0.2.5", name)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, "Credentials could not be checked", raw["error"], name)
	}
	w, _ = do("cfg-key", "")
	assert.Equal(t, http.StatusOK, w.Code, "config keys do not need the database")

	keys.err, sessions.lookupErr = auth.ErrInvalidCredentials, nil
	w, _ = do("", token)
	assert.Equal(t, http.StatusOK, w.Code, "the same session works again after the outage")
}

func TestAuthenticationWith_HeaderKeyWinsOverCookie(t *testing.T) {
	h, token := newSessionTestHandler(t)

	// An invalid explicit key is rejected even with a valid session cookie,
	// so scripts never silently run as the browser session.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody)
	req.Header.Set("X-API-Key", "wrong")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestAuthenticationWith_CanceledRequest(t *testing.T) {
	h, _ := newSessionTestHandler(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody).WithContext(ctx)
	req.Header.Set("X-API-Key", "unchecked")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, statusClientClosedRequest, w.Code)
}

func TestAuthenticationWith_CanceledSessionLookup(t *testing.T) {
	sessions := &memSessions{byHash: map[string]*auth.Session{}, lookupErr: context.Canceled}
	a := auth.NewAuthenticatorWith(true, nil, nil, sessions)
	h := AuthenticationWith(a, createTestLogger())(http.NotFoundHandler())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody).WithContext(ctx)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "unchecked"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, statusClientClosedRequest, w.Code)
}

func TestCrossOriginUnsafe(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		host    string
		headers map[string]string
		want    bool
	}{
		{"GET is safe", http.MethodGet, "a.lan", map[string]string{"Origin": "http://evil.example"}, false},
		{"no Origin (non-browser)", http.MethodPost, "a.lan", nil, false},
		{"same host", http.MethodPost, "a.lan:8080", map[string]string{"Origin": "http://a.lan:8080"}, false},
		{"foreign host", http.MethodPost, "a.lan:8080", map[string]string{"Origin": "http://evil.example"}, true},
		{"Origin null", http.MethodPost, "a.lan", map[string]string{"Origin": "null"}, true},
		// nginx default: Host rewritten to the upstream; Fetch metadata still says same-origin.
		{"proxy rewrites Host, same-origin fetch", http.MethodPost, "127.0.0.1:8080",
			map[string]string{"Origin": "https://scan.example", "Sec-Fetch-Site": "same-origin"}, false},
		{"proxy rewrites Host, X-Forwarded-Host", http.MethodPost, "127.0.0.1:8080",
			map[string]string{"Origin": "https://scan.example", "X-Forwarded-Host": "scan.example"}, false},
		{"Vite dev proxy (loopback)", http.MethodPost, "127.0.0.1:8080",
			map[string]string{"Origin": "http://localhost:5173"}, false},
		{"Vite dev proxy, same-origin fetch", http.MethodPost, "127.0.0.1:8080",
			map[string]string{"Origin": "http://localhost:5173", "Sec-Fetch-Site": "same-origin"}, false},
		{"cross-site per Fetch metadata wins over matching Origin", http.MethodPost, "a.lan",
			map[string]string{"Origin": "http://a.lan", "Sec-Fetch-Site": "cross-site"}, true},
		{"sibling service on same site", http.MethodDelete, "scan.home.lan",
			map[string]string{"Origin": "http://wiki.home.lan", "Sec-Fetch-Site": "same-site"}, true},
		{"loopback origin, non-loopback host", http.MethodPost, "scan.lan",
			map[string]string{"Origin": "http://localhost:5173"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/api/v1/scans", http.NoBody)
			req.Host = tt.host
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			assert.Equal(t, tt.want, crossOriginUnsafe(req))
		})
	}
}

func TestAuthenticationWith_SessionEndpointRejectsCrossOrigin(t *testing.T) {
	h, _ := newSessionTestHandler(t)
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/v1/auth/session", http.NoBody)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		assert.Equal(t, http.StatusForbidden, w.Code, method)
	}

	// Same-origin sign-in reaches the handler (the stub handler returns 200).
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/session", http.NoBody)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAuthenticationWith_OIDCSessionRole(t *testing.T) {
	const issuer = "https://idp.example/tenant"
	a := auth.NewAuthenticatorWith(true, []string{"cfg-key"}, nil, &memSessions{byHash: map[string]*auth.Session{}}).
		WithOIDCIssuer(issuer)
	var seen *auth.SessionInfo
	h := AuthenticationWith(a, createTestLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = r.Context().Value(SessionInfoKey).(*auth.SessionInfo)
		w.WriteHeader(http.StatusOK)
	}))
	login := func(role string) string {
		token, _, err := a.LoginOIDC(context.Background(),
			auth.OIDCIdentity{Issuer: issuer, Subject: "u-" + role, DisplayName: role, Role: role}, time.Hour)
		require.NoError(t, err)
		return token
	}
	keyToken, _, err := a.Login(context.Background(), "cfg-key", time.Hour)
	require.NoError(t, err)
	reader, operator, admin := login(auth.RoleReadonly), login(auth.RoleOperator), login(auth.RoleAdmin)

	tests := []struct {
		name, method, path, token string
		status                    int
	}{
		{"reader previews", http.MethodPost, "/api/v1/catalog/contributions/preview", reader, http.StatusOK},
		{"reader cannot publish", http.MethodPost, "/api/v1/catalog/contributions", reader, http.StatusForbidden},
		{"reader cannot edit", http.MethodPut, "/api/v1/catalog/contributions/preview", reader, http.StatusForbidden},
		{"reader reads", http.MethodGet, "/api/v1/hosts", reader, http.StatusOK},
		{"reader cannot write", http.MethodPost, "/api/v1/scans", reader, http.StatusForbidden},
		{"reader cannot delete", http.MethodDelete, "/api/v1/hosts/1", reader, http.StatusForbidden},
		{"reader previews catalog", http.MethodPost, "/api/v1/local-rules/preview", reader, http.StatusOK},
		{"reader catalog confirm denied", http.MethodPost, "/api/v1/local-rules/confirm",
			reader, http.StatusForbidden},
		{"operator catalog confirm denied", http.MethodPost, "/api/v1/local-rules/confirm",
			operator, http.StatusForbidden},
		{"admin can confirm catalog", http.MethodPost, "/api/v1/local-rules/confirm", admin, http.StatusOK},
		{"reader cannot list sessions", http.MethodGet, "/api/v1/auth/sessions", reader, http.StatusForbidden},
		{"operator starts a scan", http.MethodPost, "/api/v1/scans/1/start", operator, http.StatusOK},
		{"operator cannot change settings", http.MethodPut, "/api/v1/admin/settings", operator, http.StatusForbidden},
		{"reader cannot read sign-in settings", http.MethodGet, "/api/v1/admin/sign-in", reader, http.StatusForbidden},
		{"reader cannot test sign-in", http.MethodPost, "/api/v1/admin/sign-in/test", reader, http.StatusForbidden},
		{"operator cannot read sign-in", http.MethodGet, "/api/v1/admin/sign-in", operator, http.StatusForbidden},
		{"operator cannot test sign-in", http.MethodPost, "/api/v1/admin/sign-in/test", operator, http.StatusForbidden},
		{"admin reads sign-in settings", http.MethodGet, "/api/v1/admin/sign-in", admin, http.StatusOK},
		{"admin tests sign-in", http.MethodPost, "/api/v1/admin/sign-in/test", admin, http.StatusOK},
		{"admin changes settings", http.MethodPut, "/api/v1/admin/settings", admin, http.StatusOK},
		{"admin revokes sessions", http.MethodDelete, "/api/v1/auth/sessions/1", admin, http.StatusOK},
		{"config key session is admin", http.MethodPut, "/api/v1/admin/settings", keyToken, http.StatusOK},
		{"reader can sign out", http.MethodDelete, "/api/v1/auth/session", reader, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, http.NoBody)
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: tt.token})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			assert.Equal(t, tt.status, w.Code)
		})
	}

	t.Run("session info reaches the handler", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: operator})
		h.ServeHTTP(httptest.NewRecorder(), req)
		require.NotNil(t, seen)
		assert.Equal(t, auth.RoleOperator, seen.Role)
	})
}

func TestAuthenticationWith_OIDCEndpointsArePublic(t *testing.T) {
	h, _ := newSessionTestHandler(t)
	for _, path := range []string{"/api/v1/auth/oidc/login", "/api/v1/auth/oidc/callback"} {
		req := httptest.NewRequest(http.MethodGet, path, http.NoBody)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, path)
	}
}

func TestAuthenticationWith_RecordsWhoStartsScans(t *testing.T) {
	const issuer = "https://idp.example.test"
	a := auth.NewAuthenticatorWith(true, []string{"cfg-key"}, nil, &memSessions{byHash: map[string]*auth.Session{}}).
		WithOIDCIssuer(issuer)
	var starter *db.Starter
	h := AuthenticationWith(a, createTestLogger())(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		starter = db.StarterFrom(r.Context())
	}))
	get := func(token, key string) db.Starter {
		t.Helper()
		starter = nil
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody)
		if token != "" {
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
		}
		req.Header.Set("X-API-Key", key)
		h.ServeHTTP(httptest.NewRecorder(), req)
		require.NotNil(t, starter)
		return *starter
	}
	login := func(subject string) string {
		token, _, err := a.LoginOIDC(context.Background(), auth.OIDCIdentity{
			Issuer: issuer, Subject: subject, DisplayName: "Example User", Role: auth.RoleAdmin}, time.Hour)
		require.NoError(t, err)
		return token
	}

	first := get(login("one"), "")
	assert.Equal(t, db.StarterUser, first.Kind)
	assert.Equal(t, "Example User", first.Name)
	assert.Equal(t, first, get(login("one"), ""), "every session of a user is the same user")
	assert.NotEqual(t, first.ID, get(login("two"), "").ID)
	key := get("", "cfg-key")
	assert.Equal(t, db.StarterAPIKey, key.Kind)
	assert.NotEmpty(t, key.ID)
	assert.NotContains(t, key.ID, "cfg-key", "the key itself is never recorded")
}

type databaseKeyStub struct{ key *auth.APIKeyInfo }

func (s databaseKeyStub) LookupActiveAPIKeyRole(context.Context, string, time.Time) (string, error) {
	if s.key == nil {
		return "", sql.ErrNoRows
	}
	return s.key.Role, nil
}

func (s databaseKeyStub) ValidateAPIKey(_ context.Context, value string) (*auth.APIKeyInfo, error) {
	if s.key == nil || value != "fake-database-key" {
		return nil, auth.ErrInvalidCredentials
	}
	return s.key, nil
}

func TestAuthenticationWith_APIKeyRoles(t *testing.T) {
	key := &auth.APIKeyInfo{ID: "example-id", Name: "Example scan key"}
	store := &memSessions{byHash: map[string]*auth.Session{}}
	a := auth.NewAuthenticatorWith(true, []string{"fake-config-key"}, databaseKeyStub{key}, store)
	handler := AuthenticationWith(a, createTestLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/scans" &&
			r.Header.Get("X-API-Key") == "fake-database-key" {
			assert.Equal(t, &db.Starter{Kind: db.StarterAPIKey, ID: "key example-id", Name: "Example scan key"},
				db.StarterFrom(r.Context()))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	requests := []struct {
		method, path string
		adminOnly    bool
	}{
		{http.MethodGet, "/hosts", false},
		{http.MethodPost, "/scans", false},
		{http.MethodGet, "/ws", false},
		{http.MethodGet, "/ws/scans", false},
		{http.MethodGet, "/admin/settings", false},
		{http.MethodPut, "/admin/settings", true},
		{http.MethodGet, "/webhooks", true},
		{http.MethodGet, "/admin/logs", true},
		{http.MethodGet, "/ws/logs", true},
		{http.MethodGet, "/auth/sessions", true},
		{http.MethodGet, "/admin/snmp/credentials", true},
		{http.MethodGet, "/alerts/rules", true},
		{http.MethodGet, "/hosts/example/alerts", true},
		{http.MethodGet, "/apikeys", true},
		{http.MethodPost, "/apikeys", true},
		{http.MethodPut, "/apikeys/example", true},
		{http.MethodDelete, "/apikeys/example", true},
	}
	for _, role := range []string{auth.RoleAdmin, auth.RoleOperator, auth.RoleReadonly, "", "unknown"} {
		t.Run("role="+role, func(t *testing.T) {
			key.Role = role
			token, _, err := a.Login(t.Context(), "fake-database-key", time.Hour)
			if !auth.IsSessionRole(role) {
				require.ErrorIs(t, err, auth.ErrInvalidCredentials)
				// A stored session can outlive a change to an invalid key role.
				token = "fake-existing-token"
				store.byHash[auth.HashToken(token)] = &auth.Session{
					APIKeyID: sql.NullString{String: key.ID, Valid: true},
					Role:     sql.NullString{String: role, Valid: role != ""},
				}
			} else {
				require.NoError(t, err)
			}
			for _, req := range requests {
				for _, via := range []string{"header", "cookie", "config"} {
					t.Run(via+" "+req.method+" "+req.path, func(t *testing.T) {
						request := httptest.NewRequest(req.method, "/api/v1"+req.path, http.NoBody)
						switch via {
						case "header":
							request.Header.Set("X-API-Key", "fake-database-key")
						case "cookie":
							request.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
						case "config":
							request.Header.Set("Authorization", "Bearer fake-config-key")
						}
						if req.path == "/ws" || req.path == "/ws/scans" || req.path == "/ws/logs" {
							request.Header.Set("Connection", "Upgrade")
							request.Header.Set("Upgrade", "websocket")
						}
						rec := httptest.NewRecorder()
						handler.ServeHTTP(rec, request)
						want := http.StatusNoContent
						switch {
						case via == "config":
						case !auth.IsSessionRole(role):
							want = http.StatusUnauthorized
						case role != auth.RoleAdmin && req.adminOnly:
							want = http.StatusForbidden
						case role == auth.RoleReadonly && req.method == http.MethodPost:
							want = http.StatusForbidden
						}
						assert.Equal(t, want, rec.Code)
					})
				}
			}
		})
	}
}
