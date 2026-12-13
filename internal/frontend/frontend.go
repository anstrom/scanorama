// Package frontend serves the web UI that is embedded into the scanorama binary.
//
// `make ui` builds the React app (frontend/) and copies the output into dist/.
// A binary built without that step embeds only the dist/.keep placeholder and
// answers UI requests with a short "not built" page instead of the app.
package frontend

import (
	"embed"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var embedded embed.FS

const (
	indexFile = "index.html"
	// Vite content-hashes everything under assets/, so it can be cached forever.
	assetsPrefix    = "assets/"
	cacheImmutable  = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache"
	headerCache     = "Cache-Control"
	errUnavailable  = "web UI unavailable"
	headerCSP       = "Content-Security-Policy"
	// The API-wide policy is default-src 'self'. The UI keeps that for scripts
	// and connections but needs inline styles: React style props and the toast
	// and chart libraries set them at runtime.
	uiCSP = "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
		"frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
	notBuiltMessage = "Scanorama web UI is not built into this binary.\n\n" +
		"Build it with `make dist` (or `make ui && make build`), or run the Vite dev server: " +
		"`npm --prefix frontend run dev`.\n"
)

// Handler returns the handler for the embedded UI.
func Handler() http.Handler {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		// fs.Sub only fails on an invalid path; "dist" is a constant.
		panic("frontend: " + err.Error())
	}
	return NewHandler(sub)
}

// nonUIPrefixes belong to the API router; unmatched requests there are a 404,
// never the UI.
var nonUIPrefixes = []string{"/api/", "/metrics", "/swagger", "/docs", "/api-docs"}

// IsUIPath reports whether a URL path belongs to the web UI rather than to the
// API, metrics or API documentation.
func IsUIPath(urlPath string) bool {
	if urlPath == "/api" {
		return false
	}
	for _, prefix := range nonUIPrefixes {
		if strings.HasPrefix(urlPath, prefix) {
			return false
		}
	}
	return true
}

// NewHandler serves a single-page app from fsys. Existing files are served as-is;
// other paths get index.html so client-side routes survive a hard refresh. Paths
// that look like files (under assets/ or with an extension) are a 404 when
// missing, so a stale page asking for an old bundle fails clearly instead of
// receiving HTML. Non-UI paths (see IsUIPath) and methods other than GET/HEAD
// are always a 404, as they were before the UI was embedded.
func NewHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServerFS(fsys)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || !IsUIPath(r.URL.Path) {
			http.NotFound(w, r)
			return
		}

		w.Header().Set(headerCSP, uiCSP)
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" && name != indexFile && isFile(fsys, name) {
			if strings.HasPrefix(name, assetsPrefix) {
				w.Header().Set(headerCache, cacheImmutable)
			} else {
				w.Header().Set(headerCache, cacheRevalidate)
			}
			fileServer.ServeHTTP(w, r)
			return
		}
		if name != indexFile && (strings.HasPrefix(name, assetsPrefix) || path.Ext(name) != "") {
			http.NotFound(w, r)
			return
		}

		if !isFile(fsys, indexFile) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(notBuiltMessage))
			return
		}

		w.Header().Set(headerCache, cacheRevalidate)
		// ServeFileFS would redirect a request for /index.html to /, so read
		// the file through the FS and serve its content directly.
		serveIndex(w, r, fsys)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, fsys fs.FS) {
	f, err := fsys.Open(indexFile)
	if err != nil {
		http.Error(w, errUnavailable, http.StatusInternalServerError)
		return
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		http.Error(w, errUnavailable, http.StatusInternalServerError)
		return
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		http.Error(w, errUnavailable, http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, indexFile, info.ModTime(), rs)
}

func isFile(fsys fs.FS, name string) bool {
	info, err := fs.Stat(fsys, name)
	return err == nil && !info.IsDir()
}
