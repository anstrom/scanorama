package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuiltinHandlers(t *testing.T) {
	cfg := createTestConfig()

	server, err := New(cfg, nil)
	require.NoError(t, err)

	tests := []struct {
		name           string
		path           string
		method         string
		expectedStatus int
		checkResponse  func(t *testing.T, body []byte)
	}{
		{
			name:           "liveness endpoint",
			path:           "/api/v1/liveness",
			method:         "GET",
			expectedStatus: http.StatusOK,
			checkResponse: func(t *testing.T, body []byte) {
				var response map[string]interface{}
				err := json.Unmarshal(body, &response)
				require.NoError(t, err)
				assert.Equal(t, "alive", response["status"])
			},
		},
		{
			name:           "health endpoint",
			path:           "/api/v1/health",
			method:         "GET",
			expectedStatus: http.StatusOK,
			checkResponse: func(t *testing.T, body []byte) {
				var response map[string]interface{}
				err := json.Unmarshal(body, &response)
				require.NoError(t, err)
				assert.Equal(t, "healthy", response["status"])
				assert.Contains(t, response, "timestamp")
				assert.Contains(t, response, "checks")
			},
		},
		{
			name:           "version endpoint",
			path:           "/api/v1/version",
			method:         "GET",
			expectedStatus: http.StatusOK,
			checkResponse: func(t *testing.T, body []byte) {
				var response map[string]interface{}
				err := json.Unmarshal(body, &response)
				require.NoError(t, err)
				assert.Contains(t, response, "version")
				assert.Contains(t, response, "service")
			},
		},
		{
			name:           "metrics endpoint",
			path:           "/api/v1/metrics",
			method:         "GET",
			expectedStatus: http.StatusOK,
			checkResponse: func(t *testing.T, body []byte) {
				// Metrics should return some form of metrics data
				assert.NotEmpty(t, body)
			},
		},
		{
			name:           "unknown API path is 404, not the web UI",
			path:           "/api/v1/does-not-exist",
			method:         "GET",
			expectedStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, http.NoBody)
			rec := httptest.NewRecorder()

			server.router.ServeHTTP(rec, req)

			assert.Equal(t, tt.expectedStatus, rec.Code)
			if tt.checkResponse != nil {
				tt.checkResponse(t, rec.Body.Bytes())
			}
		})
	}
}

func serve(t *testing.T, server *Server, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, http.NoBody)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	server.router.ServeHTTP(rec, req)
	return rec
}

// uiServed reports whether the embedded UI handler answered: 200 with the app
// when `make ui` ran before the build, otherwise 503 with the build hint.
func uiServed(rec *httptest.ResponseRecorder) bool {
	return (rec.Code == http.StatusOK || rec.Code == http.StatusServiceUnavailable) &&
		strings.HasPrefix(rec.Header().Get("Content-Type"), "text/")
}

func TestRouter_ServesWebUIAtRoot(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	for _, path := range []string{"/", "/scans/diff"} {
		t.Run(path, func(t *testing.T) {
			rec := serve(t, server, http.MethodGet, path, nil)
			assert.True(t, uiServed(rec), "status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
		})
	}
}

func TestRouter_UILeavesAPIStatusCodesAlone(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	// Same codes as before the UI was embedded, except that a known /api/v1
	// path with the wrong method is now 405 rather than 404.
	tests := []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/v1/does-not-exist", http.StatusNotFound},
		{http.MethodGet, "/api/v1/does-not-exist", http.StatusNotFound},
		{http.MethodGet, "/api/v1/devices", http.StatusNotFound},
		{http.MethodPost, "/api/v1/devices", http.StatusNotFound},
		{http.MethodGet, "/api/v1/devices/42", http.StatusNotFound},
		{http.MethodPut, "/api/v1/devices/42", http.StatusNotFound},
		{http.MethodDelete, "/api/v1/devices/42", http.StatusNotFound},
		{http.MethodPost, "/api/v1/devices/42/hosts/7", http.StatusNotFound},
		{http.MethodDelete, "/api/v1/devices/42/hosts/7", http.StatusNotFound},
		{http.MethodPatch, "/api/v1/hosts", http.StatusMethodNotAllowed},
		{http.MethodHead, "/api/v1/hosts", http.StatusMethodNotAllowed},
		{http.MethodPost, "/metrics", http.StatusMethodNotAllowed},
		{http.MethodHead, "/metrics", http.StatusMethodNotAllowed},
		{http.MethodPost, "/hosts", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			rec := serve(t, server, tt.method, tt.path, nil)
			assert.Equal(t, tt.want, rec.Code)
		})
	}
}

func TestRouter_UIGetsSecurityHeaders(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)

	rec := serve(t, server, http.MethodGet, "/", nil)
	assert.Equal(t, "DENY", rec.Header().Get("X-Frame-Options"))
	assert.NotEmpty(t, rec.Header().Get("Content-Security-Policy"))
}

func TestRouter_AuthEnabledServesUIButProtectsAPI(t *testing.T) {
	cfg := createTestConfig()
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{"test-key"}
	server, err := New(cfg, nil)
	require.NoError(t, err)

	assert.True(t, uiServed(serve(t, server, http.MethodGet, "/", nil)), "UI shell loads without a key")
	assert.True(t, uiServed(serve(t, server, http.MethodGet, "/hosts", nil)), "client routes load without a key")
	assert.Equal(t, http.StatusUnauthorized, serve(t, server, http.MethodGet, "/metrics", nil).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(t, server, http.MethodGet, "/api/v1/status", nil).Code)
	assert.Equal(t, http.StatusOK,
		serve(t, server, http.MethodGet, "/api/v1/version", map[string]string{"X-API-Key": "test-key"}).Code)
}

func TestRouter_AuthSessionEndpoint(t *testing.T) {
	decode := func(rec *httptest.ResponseRecorder) map[string]any {
		var raw map[string]any
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&raw))
		return raw
	}

	t.Run("auth enabled: public, reports signed out", func(t *testing.T) {
		cfg := createTestConfig()
		cfg.API.AuthEnabled = true
		cfg.API.APIKeys = []string{"test-key"}
		server, err := New(cfg, nil)
		require.NoError(t, err)

		rec := serve(t, server, http.MethodGet, "/api/v1/auth/session", nil)
		require.Equal(t, http.StatusOK, rec.Code)
		raw := decode(rec)
		assert.Equal(t, true, raw["auth_enabled"])
		assert.Equal(t, false, raw["authenticated"])

		// Without a database there is nowhere to keep sessions.
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/session",
			strings.NewReader(`{"api_key":"test-key"}`))
		req.Header.Set("Content-Type", "application/json")
		post := httptest.NewRecorder()
		server.router.ServeHTTP(post, req)
		assert.Equal(t, http.StatusServiceUnavailable, post.Code)
	})

	t.Run("auth disabled: reports auth off", func(t *testing.T) {
		server, err := New(createTestConfig(), nil)
		require.NoError(t, err)
		rec := serve(t, server, http.MethodGet, "/api/v1/auth/session", nil)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, false, decode(rec)["auth_enabled"])
	})
}

func TestMetricsExporter_ExposesHTTPMetricsWithRouteTemplate(t *testing.T) {
	cfg := createTestConfig()
	server, err := New(cfg, nil)
	require.NoError(t, err)

	// 1) Hit a real route to exercise loggingMiddleware and metrics
	req := httptest.NewRequest(http.MethodGet, "/api/v1/version", http.NoBody)
	rec := httptest.NewRecorder()
	server.router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// 2) Fetch Prometheus metrics
	mreq := httptest.NewRequest(http.MethodGet, "/metrics", http.NoBody)
	mrec := httptest.NewRecorder()
	server.router.ServeHTTP(mrec, mreq)
	require.Equal(t, http.StatusOK, mrec.Code)

	body := mrec.Body.String()
	// Ensure our API request counter is present with templated path
	require.Contains(t, body, "scanorama_api_requests_total")
	require.Contains(t, body, "path=\"/api/v1/version\"")
	require.Contains(t, body, "method=\"GET\"")

	// Standard Go collector should be registered
	require.Contains(t, body, "go_goroutines")
}
