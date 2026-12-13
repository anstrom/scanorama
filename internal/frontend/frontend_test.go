package frontend

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testIndex = "<!doctype html><div id=root></div>"

func builtUI() fstest.MapFS {
	return fstest.MapFS{
		"index.html":           {Data: []byte(testIndex)},
		"assets/index-abc.js":  {Data: []byte("console.log(1)")},
		"assets/index-abc.css": {Data: []byte("body{}")},
		"favicon.svg":          {Data: []byte("<svg/>")},
	}
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, http.NoBody))
	return w
}

func TestHandler_ServesIndexAtRoot(t *testing.T) {
	w := get(t, NewHandler(builtUI()), "/")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, testIndex, w.Body.String())
	assert.Equal(t, cacheRevalidate, w.Header().Get(headerCache))
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, uiCSP, w.Header().Get(headerCSP))
}

func TestHandler_UnknownAPIPathKeepsAPIPolicy(t *testing.T) {
	w := get(t, NewHandler(builtUI()), "/api/v1/nope")

	assert.Empty(t, w.Header().Get(headerCSP), "API 404s keep the middleware's CSP")
}

func TestHandler_ServesIndexForExplicitPathWithoutRedirect(t *testing.T) {
	w := get(t, NewHandler(builtUI()), "/index.html")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, testIndex, w.Body.String())
}

func TestHandler_HashedAssetsAreImmutable(t *testing.T) {
	w := get(t, NewHandler(builtUI()), "/assets/index-abc.js")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "console.log(1)", w.Body.String())
	assert.Equal(t, cacheImmutable, w.Header().Get(headerCache))
}

func TestHandler_OtherStaticFilesRevalidate(t *testing.T) {
	w := get(t, NewHandler(builtUI()), "/favicon.svg")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, cacheRevalidate, w.Header().Get(headerCache))
}

func TestHandler_ClientRoutesFallBackToIndex(t *testing.T) {
	for _, target := range []string{"/devices/42", "/networks", "/../etc/passwd"} {
		t.Run(target, func(t *testing.T) {
			w := get(t, NewHandler(builtUI()), target)

			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, testIndex, w.Body.String())
			assert.Equal(t, cacheRevalidate, w.Header().Get(headerCache))
		})
	}
}

func TestHandler_MissingFilesAre404(t *testing.T) {
	for _, target := range []string{"/assets/index-old.js", "/assets/nope", "/favicon.ico", "/robots.txt"} {
		t.Run(target, func(t *testing.T) {
			w := get(t, NewHandler(builtUI()), target)

			assert.Equal(t, http.StatusNotFound, w.Code)
			assert.NotContains(t, w.Body.String(), testIndex)
		})
	}
}

func TestIsUIPath(t *testing.T) {
	ui := []string{"/", "/devices/42", "/assets/index-abc.js", "/apis", "/networks"}
	for _, p := range ui {
		assert.True(t, IsUIPath(p), p)
	}
	nonUI := []string{"/api", "/api/", "/api/v1/hosts", "/metrics", "/swagger/index.html", "/docs", "/docs/", "/api-docs"}
	for _, p := range nonUI {
		assert.False(t, IsUIPath(p), p)
	}
}

func TestHandler_WritesAre404(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			w := httptest.NewRecorder()
			NewHandler(builtUI()).ServeHTTP(w, httptest.NewRequest(method, "/hosts", http.NoBody))
			assert.Equal(t, http.StatusNotFound, w.Code)
		})
	}
}

func TestHandler_DirectoryFallsBackToIndex(t *testing.T) {
	w := get(t, NewHandler(builtUI()), "/assets/")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, testIndex, w.Body.String())
}

func TestHandler_UnknownAPIPathIs404(t *testing.T) {
	for _, target := range []string{"/api", "/api/v1/nope", "/metrics", "/docs"} {
		t.Run(target, func(t *testing.T) {
			w := get(t, NewHandler(builtUI()), target)

			assert.Equal(t, http.StatusNotFound, w.Code)
			assert.NotContains(t, w.Body.String(), testIndex)
		})
	}
}

func TestHandler_NotBuiltReturns503WithHint(t *testing.T) {
	placeholderOnly := fstest.MapFS{".keep": {Data: []byte("placeholder")}}

	for _, target := range []string{"/", "/devices"} {
		t.Run(target, func(t *testing.T) {
			w := get(t, NewHandler(placeholderOnly), target)

			assert.Equal(t, http.StatusServiceUnavailable, w.Code)
			assert.Contains(t, w.Body.String(), "make dist")
		})
	}
}

func TestHandler_EmbeddedFSIsUsable(t *testing.T) {
	// Whether or not `make ui` ran, the embedded handler must answer the root:
	// 200 with the app, or 503 with the build hint.
	w := get(t, Handler(), "/")

	require.Contains(t, []int{http.StatusOK, http.StatusServiceUnavailable}, w.Code)
}
