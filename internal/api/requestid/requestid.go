// Package requestid gives every API request an ID: it is taken from the
// X-Request-ID request header when that is well formed, generated otherwise,
// echoed in the response header and stored in the request context, where the
// handlers and middleware packages read it for logs and error bodies.
package requestid

import (
	"context"
	"net/http"

	"github.com/google/uuid"
)

// Header is the request and response header that carries the ID.
const Header = "X-Request-ID"

// Unknown is what FromContext returns for a context with no request ID.
const Unknown = "unknown"

// maxLength bounds a client-supplied ID, so it cannot bloat logs.
const maxLength = 128

type contextKey struct{}

// NewContext returns a copy of ctx that carries id.
func NewContext(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

// FromContext returns the request ID stored in ctx, or Unknown.
func FromContext(ctx context.Context) string {
	if id, ok := ctx.Value(contextKey{}).(string); ok && id != "" {
		return id
	}
	return Unknown
}

// Middleware assigns the request ID. Register it before any middleware that
// logs or writes error responses, so they can read the ID.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(Header)
		if !valid(id) {
			id = uuid.NewString()
		}
		w.Header().Set(Header, id)
		next.ServeHTTP(w, r.WithContext(NewContext(r.Context(), id)))
	})
}

// valid reports whether a client-supplied ID is safe to echo and log:
// 1 to maxLength characters from [A-Za-z0-9._:-].
func valid(id string) bool {
	if id == "" || len(id) > maxLength {
		return false
	}
	for _, c := range []byte(id) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.', c == ':':
		default:
			return false
		}
	}
	return true
}
