package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
)

const (
	socketTestKeyID  = "fake-key-id"
	socketTestKey    = "fake-websocket-api-key"
	socketTestToken  = "fake-websocket-session-token"
	socketOIDCIssuer = "https://issuer.example.test"
)

type socketCredentialState struct {
	role  string
	ended bool
}

type socketCredentials struct {
	auth.SessionStore
	state atomic.Pointer[socketCredentialState]
	oidc  bool
}

func (s *socketCredentials) ValidateAPIKey(_ context.Context, key string) (*auth.APIKeyInfo, error) {
	state := s.state.Load()
	if key != socketTestKey || state.ended {
		return nil, auth.ErrInvalidCredentials
	}
	return &auth.APIKeyInfo{ID: socketTestKeyID, Role: state.role}, nil
}

func (s *socketCredentials) LookupActiveAPIKeyRole(_ context.Context, id string, _ time.Time) (string, error) {
	state := s.state.Load()
	if id != socketTestKeyID || state.ended {
		return "", sql.ErrNoRows
	}
	return state.role, nil
}

func (s *socketCredentials) LookupSession(_ context.Context, hash string, _ time.Time) (*auth.Session, error) {
	state := s.state.Load()
	if hash != auth.HashToken(socketTestToken) || state.ended {
		return nil, sql.ErrNoRows
	}
	session := &auth.Session{Role: sql.NullString{String: state.role, Valid: true}}
	if s.oidc {
		session.OIDCIssuer = sql.NullString{String: socketOIDCIssuer, Valid: true}
		session.OIDCSubject = sql.NullString{String: "example-identity", Valid: true}
	} else {
		session.APIKeyID = sql.NullString{String: socketTestKeyID, Valid: true}
	}
	return session, nil
}

func TestWebSocketRechecksCredential(t *testing.T) {
	for _, tc := range []struct {
		name       string
		credential string
		after      socketCredentialState
		deny       bool
	}{
		{"revoked key", "key", socketCredentialState{ended: true}, true},
		{"unknown key role", "key", socketCredentialState{role: "unknown"}, true},
		{"demoted key", "key", socketCredentialState{role: auth.RoleOperator}, true},
		{"demoted key session", "key session", socketCredentialState{role: auth.RoleReadonly}, true},
		{"ended key session", "key session", socketCredentialState{ended: true}, true},
		{"ended OIDC session", "oidc session", socketCredentialState{ended: true}, true},
		{"valid key", "key", socketCredentialState{role: auth.RoleAdmin}, false},
		{"valid OIDC session", "oidc session", socketCredentialState{role: auth.RoleAdmin}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{"/ws", "/ws/scans", "/ws/logs"} {
				t.Run(path, func(t *testing.T) {
					testSocketRecheck(t, path, tc.credential, tc.after, tc.deny)
				})
			}
		})
	}
}

func testSocketRecheck(t *testing.T, path, credential string, after socketCredentialState, deny bool) {
	t.Helper()
	store := &socketCredentials{oidc: credential == "oidc session"}
	store.state.Store(&socketCredentialState{role: auth.RoleAdmin})
	a := auth.NewAuthenticatorWith(true, nil, store, store).WithOIDCIssuer(socketOIDCIssuer)
	h := newWebSocketHandler(createTestLogger(), nil, 20*time.Millisecond)
	router := http.NewServeMux()
	router.HandleFunc("/api/v1/ws", h.GeneralWebSocket)
	router.HandleFunc("/api/v1/ws/scans", h.ScanWebSocket)
	router.HandleFunc("/api/v1/ws/logs", h.LogsWebSocket)
	server := httptest.NewServer(middleware.AuthenticationWith(a, createTestLogger())(router))
	t.Cleanup(server.Close)
	t.Cleanup(h.Shutdown)

	header := make(http.Header)
	if credential == "key" {
		header.Set("X-API-Key", socketTestKey)
	} else {
		header.Set("Cookie", auth.SessionCookieName+"="+socketTestToken)
	}
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1"+path, header)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	pings := make(chan struct{}, 1)
	pong := conn.PingHandler()
	conn.SetPingHandler(func(data string) error {
		select {
		case pings <- struct{}{}:
		default:
		}
		return pong(data)
	})
	closed := make(chan error, 1)
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				closed <- err
				return
			}
		}
	}()
	waitPing := func() {
		t.Helper()
		select {
		case <-pings:
		case err := <-closed:
			t.Fatalf("socket closed before ping: %v", err)
		case <-time.After(2 * time.Second):
			t.Fatal("socket did not ping")
		}
	}
	waitPing()
	store.state.Store(&after)
	if !deny {
		waitPing()
		waitPing()
		return
	}
	select {
	case err := <-closed:
		var closeErr *websocket.CloseError
		require.ErrorAs(t, err, &closeErr)
		assert.Equal(t, websocket.ClosePolicyViolation, closeErr.Code)
	case <-time.After(2 * time.Second):
		t.Fatal("socket never closed after access changed")
	}
}

func TestSocketPingerAllowsOneStoreFailure(t *testing.T) {
	var err error
	p := socketPinger{check: func(context.Context) error { return err }}
	err = auth.ErrStoreUnavailable
	assert.True(t, p.canPing(t.Context()))
	assert.False(t, p.canPing(t.Context()))

	err = nil
	assert.True(t, p.canPing(t.Context()))
	err = context.DeadlineExceeded
	assert.True(t, p.canPing(t.Context()), "a successful check renews the grace")
	err = auth.ErrSessionNotFound
	assert.False(t, p.canPing(t.Context()), "a definite denial ends the connection")
}
