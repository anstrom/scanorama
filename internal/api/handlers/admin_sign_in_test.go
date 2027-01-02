package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
)

type signInProviderStub struct {
	current func() auth.OIDCConnection
	test    func(context.Context) auth.OIDCConnection
}

func (s signInProviderStub) Connection() auth.OIDCConnection { return s.current() }

func (s signInProviderStub) TestConnection(ctx context.Context) auth.OIDCConnection {
	return s.test(ctx)
}

func TestSignInHandler_TestOnlyAllowsAnEmptyRequestAndLimitsAttempts(t *testing.T) {
	const path = "/admin/sign-in/test"
	checked := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := 0
	provider := signInProviderStub{test: func(ctx context.Context) auth.OIDCConnection {
		assert.NoError(t, ctx.Err())
		tests++
		return auth.OIDCConnection{CheckedAt: checked, FullCheck: true}
	}}
	h := NewSignInHandler(SignInSettings{}, provider)
	router := mux.NewRouter()
	router.HandleFunc(path, h.Test).Methods(http.MethodPost)
	post := func(uri, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, uri, strings.NewReader(body)))
		return w
	}
	assert.Equal(t, http.StatusBadRequest, post(path+"?issuer=ignored", "").Code)
	assert.Equal(t, http.StatusBadRequest, post(path, `{"issuer":"ignored"}`).Code)
	assert.Zero(t, tests)

	w := post(path, "")
	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, map[string]any{
		"state": "connected", "checked_at": checked.Format(time.RFC3339), "full_check": true,
	}, raw)
	w = post(path, "")
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
	assert.Equal(t, 1, tests)

	router = mux.NewRouter()
	router.HandleFunc(path, NewSignInHandler(SignInSettings{}, nil).Test).Methods(http.MethodPost)
	assert.Equal(t, http.StatusNotFound, post(path, "").Code)
}
