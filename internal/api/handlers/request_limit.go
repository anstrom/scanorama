package handlers

import (
	"context"
	"net/http"
)

// DefaultMaxRequestBodySize is the largest request body accepted (10MB) when
// none is configured. A limit keeps a client from exhausting memory.
const DefaultMaxRequestBodySize int64 = 10 * 1024 * 1024

type requestBodyLimitKey struct{}

// LimitRequestBody sets the largest request body, in bytes, that the handlers
// behind it read (api.max_request_size). 0 means DefaultMaxRequestBodySize.
func LimitRequestBody(limit int64) func(http.Handler) http.Handler {
	if limit <= 0 {
		limit = DefaultMaxRequestBodySize
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestBodyLimitKey{}, limit)))
		})
	}
}

// maxRequestBodySize returns the limit LimitRequestBody set for r.
func maxRequestBodySize(r *http.Request) int64 {
	if limit, ok := r.Context().Value(requestBodyLimitKey{}).(int64); ok {
		return limit
	}
	return DefaultMaxRequestBodySize
}
