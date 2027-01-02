package auth_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/auth/oidctest"
)

func TestOIDCConnection_RecoversAndKeepsWorkingProvider(t *testing.T) {
	p := oidctest.New(t)
	var unavailable atomic.Bool
	var keyRequests atomic.Int32
	const privateText = "fixture-private-provider-answer"
	p.Responses = map[string]http.HandlerFunc{
		oidctest.KeysPath: func(w http.ResponseWriter, r *http.Request) {
			keyRequests.Add(1)
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Empty(t, r.Header.Get("Authorization"))
			assert.Empty(t, r.Header.Get("Cookie"))
			if unavailable.Load() {
				http.Error(w, privateText, http.StatusBadGateway)
				return
			}
			p.ServeKeys(w, r)
		},
	}
	o := uncheckedOIDC(t, p, time.Second)
	assert.True(t, o.Connection().CheckedAt.IsZero())
	unavailable.Store(true)
	failed := o.TestConnection(t.Context())
	assert.Equal(t, "The signing keys request returned HTTP 502.", failed.Reason)
	assert.NotContains(t, failed.Reason, privateText)
	assert.False(t, o.Ready())
	assert.Equal(t, failed, o.Connection())

	unavailable.Store(false)
	connected := o.TestConnection(t.Context())
	assert.Empty(t, connected.Reason)
	assert.True(t, connected.FullCheck)
	assert.True(t, connected.CheckedAt.After(failed.CheckedAt))
	require.True(t, o.Ready())
	assert.EqualValues(t, 2, keyRequests.Load())
	assert.Zero(t, p.TokenRequests)

	// A working sign-in has a verifier with cached keys. Concurrent manual
	// failures, discovery and reads must preserve that verifier and its keys.
	claims := oidctest.TokenOptions{Claims: map[string]any{"roles": "Scanorama.Admin"}}
	_, err := login(t, p, o, claims)
	require.NoError(t, err)
	unavailable.Store(true)
	var work sync.WaitGroup
	work.Go(func() { o.TestConnection(t.Context()) })
	work.Go(func() { o.TestConnection(t.Context()) })
	work.Go(func() { assert.NoError(t, o.Discover(t.Context())) })
	work.Go(func() { assert.True(t, o.Ready()); o.Connection() })
	work.Wait()
	assert.Equal(t, failed.Reason, o.Connection().Reason)
	_, err = login(t, p, o, claims)
	require.NoError(t, err)
}

func TestOIDCConnection_CancelsAndTimesOutWhileFetchingKeys(t *testing.T) {
	p := oidctest.New(t)
	entered := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	p.Responses = map[string]http.HandlerFunc{
		oidctest.KeysPath: func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			entered <- struct{}{}
			<-r.Context().Done()
			stopped <- struct{}{}
		},
	}
	o := uncheckedOIDC(t, p, time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan auth.OIDCConnection, 1)
	go func() { result <- o.TestConnection(ctx) }()
	awaitOIDCEvent(t, entered)
	cancel()
	awaitOIDCEvent(t, stopped)
	assert.True(t, awaitOIDCEvent(t, result).CheckedAt.IsZero())
	assert.False(t, o.Ready())

	o = uncheckedOIDC(t, p, 200*time.Millisecond)
	assert.Equal(t, "The provider did not answer in time.", o.TestConnection(t.Context()).Reason)
	awaitOIDCEvent(t, stopped)
	require.NoError(t, o.Discover(t.Context()))
	assert.True(t, o.Ready())
	assert.Equal(t, "The provider did not answer in time.", o.Connection().Reason)
}

func TestOIDCConnection_UsesAdvertisedKeysOnAnotherOrigin(t *testing.T) {
	p := oidctest.New(t)
	var keyRequests atomic.Int32
	keys := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keyRequests.Add(1)
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		p.ServeKeys(w, r)
	}))
	t.Cleanup(keys.Close)
	p.Responses = map[string]http.HandlerFunc{
		oidctest.DiscoveryPath: func(w http.ResponseWriter, _ *http.Request) {
			serveDiscoveryDocument(w, p, keys.URL+oidctest.KeysPath)
		},
	}
	o := uncheckedOIDC(t, p, time.Second, func(settings *auth.OIDCSettings) { settings.HTTPClient = keys.Client() })
	assert.Empty(t, o.TestConnection(t.Context()).Reason)
	assert.True(t, o.Ready())
	assert.EqualValues(t, 1, keyRequests.Load())
}

func TestOIDCConnection_RejectsCrossOriginDiscoveryAndKeyRedirects(t *testing.T) {
	other := oidctest.New(t)
	var foreignRequests atomic.Int32
	other.Responses = map[string]http.HandlerFunc{
		oidctest.KeysPath: func(w http.ResponseWriter, _ *http.Request) {
			foreignRequests.Add(1)
			w.WriteHeader(http.StatusNoContent)
		},
	}
	for _, tc := range []struct{ name, path, reason string }{
		{"discovery", oidctest.DiscoveryPath, "The discovery document request returned HTTP 302."},
		{"keys", oidctest.KeysPath, "The signing keys request returned HTTP 302."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := oidctest.New(t)
			p.Responses = map[string]http.HandlerFunc{
				tc.path: func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, other.Issuer()+oidctest.KeysPath, http.StatusFound)
				},
			}
			o := uncheckedOIDC(t, p, time.Second)
			assert.Equal(t, tc.reason, o.TestConnection(t.Context()).Reason)
			assert.False(t, o.Ready())
		})
	}
	assert.Zero(t, foreignRequests.Load())
}

func TestOIDCConnection_AllowsOnlyThreeDiscoveryRedirects(t *testing.T) {
	for _, tc := range []struct{ name, next, reason string }{
		{"three", "/provider", ""},
		{"four", "/third", "The discovery document request returned HTTP 302."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := oidctest.New(t)
			p.Responses = map[string]http.HandlerFunc{
				oidctest.DiscoveryPath: oidcRedirectTo("/first"),
				"/first":               oidcRedirectTo("/second"),
				"/second":              oidcRedirectTo(tc.next),
				"/third":               oidcRedirectTo("/provider"),
				"/provider": func(w http.ResponseWriter, _ *http.Request) {
					serveDiscoveryDocument(w, p, p.Issuer()+oidctest.KeysPath)
				},
			}
			o := uncheckedOIDC(t, p, time.Second)
			assert.Equal(t, tc.reason, o.TestConnection(t.Context()).Reason)
			assert.Equal(t, tc.reason == "", o.Ready())
		})
	}
}

func TestOIDCConnection_DoesNotFollowSameOriginKeyRedirect(t *testing.T) {
	p := oidctest.New(t)
	p.Responses = map[string]http.HandlerFunc{
		oidctest.KeysPath: oidcRedirectTo("/keys-final"),
		"/keys-final":     p.ServeKeys,
	}
	o := uncheckedOIDC(t, p, time.Second)
	assert.Equal(t, "The signing keys request returned HTTP 302.", o.TestConnection(t.Context()).Reason)
	assert.False(t, o.Ready())
}

func TestOIDCConnection_DiscoverySuccessClearsDiscoveryFailure(t *testing.T) {
	p := oidctest.New(t)
	var available atomic.Bool
	p.Responses = map[string]http.HandlerFunc{
		oidctest.DiscoveryPath: func(w http.ResponseWriter, _ *http.Request) {
			if !available.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			serveDiscoveryDocument(w, p, p.Issuer()+oidctest.KeysPath)
		},
	}
	o := uncheckedOIDC(t, p, time.Second)
	failed := o.TestConnection(t.Context())
	assert.Equal(t, "The discovery document request returned HTTP 503.", failed.Reason)
	assert.False(t, o.Ready())
	available.Store(true)
	require.NoError(t, o.Discover(t.Context()))
	assert.True(t, o.Ready())
	current := o.Connection()
	assert.False(t, current.FullCheck)
	assert.Empty(t, current.Reason)
	assert.True(t, current.CheckedAt.After(failed.CheckedAt))
}

func serveDiscoveryDocument(w http.ResponseWriter, p *oidctest.Provider, keys string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"issuer": p.Issuer(), "jwks_uri": keys,
		"authorization_endpoint": p.Issuer() + "/authorize", "token_endpoint": p.Issuer() + oidctest.TokenPath,
	})
}

func oidcRedirectTo(location string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, location, http.StatusFound) }
}

func uncheckedOIDC(
	t *testing.T, p *oidctest.Provider, timeout time.Duration, mutate ...func(*auth.OIDCSettings),
) *auth.OIDC {
	t.Helper()
	settings := auth.OIDCSettings{
		Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
		RedirectURL: redirectURL, SignInTimeout: timeout,
	}
	for _, change := range mutate {
		change(&settings)
	}
	o, err := auth.NewOIDC(settings, nil)
	require.NoError(t, err)
	return o
}

func awaitOIDCEvent[T any](t *testing.T, event <-chan T) T {
	t.Helper()
	select {
	case value := <-event:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the provider")
		var zero T
		return zero
	}
}
