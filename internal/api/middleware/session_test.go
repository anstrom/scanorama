package middleware

import (
	"context"
	"database/sql"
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
type memSessions struct{ byHash map[string]*auth.Session }

func (m *memSessions) CreateSession(_ context.Context, h string, c auth.Credential, exp time.Time) error {
	s := &auth.Session{ExpiresAt: exp}
	switch {
	case c.OIDC != nil:
		s.OIDCIssuer = sql.NullString{String: c.OIDC.Issuer, Valid: true}
		s.OIDCSubject = sql.NullString{String: c.OIDC.Subject, Valid: true}
		s.DisplayName = sql.NullString{String: c.OIDC.DisplayName, Valid: true}
		s.Role = sql.NullString{String: c.OIDC.Role, Valid: true}
	case c.APIKey != nil:
		s.APIKeyID = sql.NullString{String: c.APIKey.ID, Valid: true}
		s.APIKeyName = sql.NullString{String: c.APIKey.Name, Valid: true}
	default:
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

type decisionKeys struct{ key auth.APIKeyInfo }

func (keys decisionKeys) ValidateAPIKey(value string) (*auth.APIKeyInfo, error) {
	if value != "db-key" {
		return nil, auth.ErrInvalidCredentials
	}
	return &keys.key, nil
}

func TestDecisionActor(t *testing.T) {
	const (
		issuer = "https://idp.example/tenant"
		keyID  = "a30de659-50e1-4d52-a4e6-6b17d281e160"
	)
	keys := decisionKeys{key: auth.APIKeyInfo{ID: keyID, Name: "Office", KeyPrefix: "prefix"}}
	store := &memSessions{byHash: map[string]*auth.Session{}}
	a := auth.NewAuthenticatorWith(true, []string{"cfg-key"}, keys, store).WithOIDCIssuer(issuer)
	dbToken, _, err := a.Login(context.Background(), "db-key", time.Hour)
	require.NoError(t, err)
	configToken, _, err := a.Login(context.Background(), "cfg-key", time.Hour)
	require.NoError(t, err)
	userToken, _, err := a.LoginOIDC(context.Background(), auth.OIDCIdentity{
		Issuer: issuer, Subject: "sub-1", DisplayName: "Pat", Role: auth.RoleAdmin,
	}, time.Hour)
	require.NoError(t, err)
	for _, session := range store.byHash {
		session.ID = "transient-session-id"
	}
	key := db.DecisionActor{Kind: "api_key", Name: "Office", APIKeyID: keyID}
	config := db.DecisionActor{Kind: "config_key"}
	user := db.DecisionActor{Kind: "oidc", Name: "Pat", OIDCIssuer: issuer, OIDCSubject: "sub-1"}
	authenticate := AuthenticationWith(a, createTestLogger())
	for _, tc := range []struct {
		name, header, cookie string
		want                 db.DecisionActor
	}{
		{"database key header overrides session", "db-key", userToken, key},
		{"config key header overrides session", "cfg-key", userToken, config},
		{"database key session", "", dbToken, key},
		{"config key session", "", configToken, config},
		{"oidc session", "", userToken, user},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var actor db.DecisionActor
			h := authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				actor = DecisionActor(r.Context())
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/suggestions/id/accept", http.NoBody)
			req.Header.Set("X-Actor", "spoofed")
			req.Header.Set("X-API-Key", tc.header)
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: tc.cookie})
			assert.Equal(t, db.DecisionActor{Kind: "unauthenticated"}, DecisionActor(req.Context()))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			require.Equal(t, http.StatusNoContent, w.Code)
			assert.Equal(t, tc.want, actor)
		})
	}
}

func TestDecisionActorUnknownSessionMethod(t *testing.T) {
	ctx := context.WithValue(context.Background(), SessionInfoKey, &auth.SessionInfo{
		Method: "unknown", ID: "session", DisplayName: "Pat", Subject: "sub-1",
	})
	assert.Equal(t, db.DecisionActor{Kind: "unauthenticated"}, DecisionActor(ctx))
}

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
		{"reader reads", http.MethodGet, "/api/v1/hosts", reader, http.StatusOK},
		{"reader cannot write", http.MethodPost, "/api/v1/scans", reader, http.StatusForbidden},
		{"reader cannot delete", http.MethodDelete, "/api/v1/hosts/1", reader, http.StatusForbidden},
		{"reader cannot list sessions", http.MethodGet, "/api/v1/auth/sessions", reader, http.StatusForbidden},
		{"operator starts a scan", http.MethodPost, "/api/v1/scans/1/start", operator, http.StatusOK},
		{"operator cannot change settings", http.MethodPut, "/api/v1/admin/settings", operator, http.StatusForbidden},
		{"admin changes settings", http.MethodPut, "/api/v1/admin/settings", admin, http.StatusOK},
		{"admin revokes sessions", http.MethodDelete, "/api/v1/auth/sessions/1", admin, http.StatusOK},
		{"API key session is not limited", http.MethodPut, "/api/v1/admin/settings", keyToken, http.StatusOK},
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
