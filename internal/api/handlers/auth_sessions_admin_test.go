package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

type mockSessionAdmin struct {
	listFn       func(ctx context.Context) ([]auth.SessionInfo, error)
	revokeFn     func(ctx context.Context, id string) error
	revokeUserFn func(ctx context.Context, subject string) (int64, error)
}

func (m *mockSessionAdmin) RevokeUserSessions(ctx context.Context, subject string) (int64, error) {
	return m.revokeUserFn(ctx, subject)
}

func (m *mockSessionAdmin) ListSessions(ctx context.Context) ([]auth.SessionInfo, error) {
	return m.listFn(ctx)
}

func (m *mockSessionAdmin) RevokeSession(ctx context.Context, id string) error {
	return m.revokeFn(ctx, id)
}

func sessionsRouter(m *mockSessionAdmin) *mux.Router {
	h := NewAuthSessionsHandler(m, createTestLogger())
	r := mux.NewRouter()
	r.HandleFunc("/api/v1/auth/sessions", h.ListSessions).Methods(http.MethodGet)
	r.HandleFunc("/api/v1/auth/sessions", h.RevokeUserSessions).Methods(http.MethodDelete)
	r.HandleFunc("/api/v1/auth/sessions/{id}", h.RevokeSession).Methods(http.MethodDelete)
	return r
}

func TestAuthSessions_List(t *testing.T) {
	now := time.Now().UTC()
	m := &mockSessionAdmin{listFn: func(context.Context) ([]auth.SessionInfo, error) {
		return []auth.SessionInfo{{
			ID: "11111111-1111-1111-1111-111111111111", Method: auth.SessionMethodOIDC,
			DisplayName: "Ada", Role: auth.RoleReadonly, Subject: "oid-1", Username: "ada@contoso.example",
			CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		}}, nil
	}}
	w := httptest.NewRecorder()
	sessionsRouter(m).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/sessions", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	raw := decodeRaw(t, w)
	list, ok := raw["sessions"].([]any)
	require.True(t, ok)
	require.Len(t, list, 1)
	s := list[0].(map[string]any)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", s["id"])
	assert.Equal(t, "oidc", s["auth_method"])
	assert.Equal(t, "Ada", s["display_name"])
	assert.Equal(t, "readonly", s["role"])
	assert.Equal(t, "oid-1", s["oidc_subject"])
	assert.Equal(t, "ada@contoso.example", s["preferred_username"])
	assert.Contains(t, s, "created_at")
	assert.Contains(t, s, "expires_at")
}

func TestAuthSessions_ListEmptyAndError(t *testing.T) {
	m := &mockSessionAdmin{listFn: func(context.Context) ([]auth.SessionInfo, error) {
		return []auth.SessionInfo{}, nil
	}}
	w := httptest.NewRecorder()
	sessionsRouter(m).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/sessions", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"sessions":[]}`, w.Body.String())

	m.listFn = func(context.Context) ([]auth.SessionInfo, error) { return nil, errors.New("db down") }
	w = httptest.NewRecorder()
	sessionsRouter(m).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/sessions", http.NoBody))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestAuthSessions_Revoke(t *testing.T) {
	const id = "22222222-2222-2222-2222-222222222222"
	var revoked string
	m := &mockSessionAdmin{revokeFn: func(_ context.Context, got string) error {
		switch got {
		case id:
			revoked = got
			return nil
		case "33333333-3333-3333-3333-333333333333":
			return errors.New("db down")
		}
		return auth.ErrSessionNotFound
	}}
	r := sessionsRouter(m)
	do := func(path string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, path, http.NoBody))
		return w.Code
	}
	assert.Equal(t, http.StatusNoContent, do("/api/v1/auth/sessions/"+id))
	assert.Equal(t, id, revoked)
	assert.Equal(t, http.StatusBadRequest, do("/api/v1/auth/sessions/not-a-uuid"))
	assert.Equal(t, http.StatusNotFound, do("/api/v1/auth/sessions/44444444-4444-4444-4444-444444444444"))
	assert.Equal(t, http.StatusInternalServerError, do("/api/v1/auth/sessions/33333333-3333-3333-3333-333333333333"))
}

func TestAuthSessions_RevokeUser(t *testing.T) {
	var got string
	m := &mockSessionAdmin{revokeUserFn: func(_ context.Context, subject string) (int64, error) {
		got = subject
		if subject == "broken" {
			return 0, errors.New("db down")
		}
		return 2, nil
	}}
	r := sessionsRouter(m)
	do := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/auth/sessions"+query, http.NoBody))
		return w
	}

	w := do("?subject=oid-1")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "oid-1", got)
	assert.Equal(t, float64(2), decodeRaw(t, w)["revoked"])

	assert.Equal(t, http.StatusBadRequest, do("").Code)
	assert.Equal(t, http.StatusBadRequest, do("?subject=%20").Code)
	assert.Equal(t, http.StatusInternalServerError, do("?subject=broken").Code)
}
