// Package middleware provides HTTP middleware functions for the Scanorama API server.
// This package implements logging, metrics, authentication, rate limiting, and other
// cross-cutting concerns for API requests.
package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
)

const (
	respKeyRequestID = "request_id"
	respKeyTimestamp = "timestamp"
	respKeyError     = "error"
	respKeyMessage   = "message"
	contentTypeJSON  = "application/json"
	healthPathV1     = "/api/v1/health"
	versionPathV1    = "/api/v1/version"
	livenessPathV1   = "/api/v1/liveness"
	unknownValue     = "unknown"
)

// ContextKey represents a context key type.
type ContextKey string

const (
	// RequestIDKey is the context key for request IDs.
	RequestIDKey ContextKey = "request_id"
	// StartTimeKey is the context key for request start time.
	StartTimeKey ContextKey = "start_time"
	// APIKeyInfoKey is the context key for API key information.
	APIKeyInfoKey ContextKey = "api_key_info"
)

// RateLimiter implements a simple in-memory rate limiter.
type RateLimiter struct {
	requests map[string][]time.Time
	mutex    sync.RWMutex
	limit    int
	window   time.Duration
}

// NewRateLimiter creates a new rate limiter.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		requests: make(map[string][]time.Time),
		limit:    limit,
		window:   window,
	}
}

// Allow checks if a request from the given IP is allowed.
func (rl *RateLimiter) Allow(ip string) bool {
	rl.mutex.Lock()
	defer rl.mutex.Unlock()

	now := time.Now()
	cutoff := now.Add(-rl.window)

	// Get existing requests for this IP
	requests, exists := rl.requests[ip]
	if !exists {
		requests = make([]time.Time, 0)
	}

	// Filter out old requests
	filtered := make([]time.Time, 0, len(requests))
	for _, reqTime := range requests {
		if reqTime.After(cutoff) {
			filtered = append(filtered, reqTime)
		}
	}

	// Check if we're under the limit
	if len(filtered) >= rl.limit {
		rl.requests[ip] = filtered
		return false
	}

	// Add current request
	filtered = append(filtered, now)
	rl.requests[ip] = filtered

	return true
}

// Cleanup removes old entries from the rate limiter.
func (rl *RateLimiter) Cleanup() {
	rl.mutex.Lock()
	defer rl.mutex.Unlock()

	now := time.Now()
	cutoff := now.Add(-rl.window * 2) // Keep some buffer

	for ip, requests := range rl.requests {
		filtered := make([]time.Time, 0, len(requests))
		for _, reqTime := range requests {
			if reqTime.After(cutoff) {
				filtered = append(filtered, reqTime)
			}
		}

		if len(filtered) == 0 {
			delete(rl.requests, ip)
		} else {
			rl.requests[ip] = filtered
		}
	}
}

// Authentication creates an authentication middleware supporting both config and database API keys.
func Authentication(configKeys []string, database *db.DB, logger *slog.Logger) func(http.Handler) http.Handler {
	// Build config key set for fast lookup
	configKeySet := make(map[string]bool)
	for _, key := range configKeys {
		configKeySet[key] = true
	}

	// Create database repository if available
	var keyRepo *auth.APIKeyRepository
	if database != nil {
		keyRepo = auth.NewAPIKeyRepository(database)
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Skip authentication for health checks
			if r.URL.Path == healthPathV1 || r.URL.Path == versionPathV1 || r.URL.Path == livenessPathV1 {
				next.ServeHTTP(w, r)
				return
			}

			// Get API key from header
			apiKey := r.Header.Get("X-API-Key")
			if apiKey == "" {
				// Try Authorization header as backup
				authHeader := r.Header.Get("Authorization")
				if strings.HasPrefix(authHeader, "Bearer ") {
					apiKey = strings.TrimPrefix(authHeader, "Bearer ")
				}
			}

			if apiKey == "" {
				logger.Warn("API request without authentication",
					"request_id", GetRequestID(r),
					"path", r.URL.Path,
					"remote_addr", getClientIP(r))

				w.Header().Set("Content-Type", contentTypeJSON)
				w.WriteHeader(http.StatusUnauthorized)
				response := map[string]interface{}{
					respKeyError:     "Authentication required",
					respKeyMessage:   "Provide API key in X-API-Key header or Authorization: Bearer <key>",
					respKeyRequestID: GetRequestID(r),
					respKeyTimestamp: time.Now().UTC(),
				}
				_ = json.NewEncoder(w).Encode(response)
				return
			}

			// Try database authentication first (new system)
			var keyInfo *auth.APIKeyInfo
			if keyRepo != nil {
				if dbKeyInfo, err := keyRepo.ValidateAPIKey(apiKey); err == nil {
					keyInfo = dbKeyInfo
					logger.Debug("API request authenticated via database",
						"request_id", GetRequestID(r),
						"path", r.URL.Path,
						"key_id", keyInfo.ID,
						"key_name", keyInfo.Name,
						"remote_addr", getClientIP(r))

					// Store key info in context for potential use by handlers
					ctx := r.Context()
					ctx = context.WithValue(ctx, APIKeyInfoKey, keyInfo)
					r = r.WithContext(ctx)

					next.ServeHTTP(w, r)
					return
				}
			}

			// Fall back to config-based authentication (existing system)
			if configKeySet[apiKey] {
				logger.Debug("API request authenticated via config",
					"request_id", GetRequestID(r),
					"path", r.URL.Path,
					"remote_addr", getClientIP(r))

				next.ServeHTTP(w, r)
				return
			}

			// Authentication failed
			logger.Warn("API request with invalid key",
				"request_id", GetRequestID(r),
				"path", r.URL.Path,
				"remote_addr", getClientIP(r))

			w.Header().Set("Content-Type", contentTypeJSON)
			w.WriteHeader(http.StatusUnauthorized)
			response := map[string]interface{}{
				respKeyError:     "Authentication failed: Invalid API key",
				respKeyRequestID: GetRequestID(r),
				respKeyTimestamp: time.Now().UTC(),
			}
			_ = json.NewEncoder(w).Encode(response)
		})
	}
}

// RateLimit creates a rate limiting middleware.
func RateLimit(requests int, window time.Duration, logger *slog.Logger) func(http.Handler) http.Handler {
	limiter := NewRateLimiter(requests, window)

	// Start cleanup goroutine
	go func() {
		ticker := time.NewTicker(window)
		defer ticker.Stop()
		for range ticker.C {
			limiter.Cleanup()
		}
	}()

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			clientIP := getClientIP(r)

			if !limiter.Allow(clientIP) {
				logger.Warn("Rate limit exceeded",
					"request_id", GetRequestID(r),
					"client_ip", clientIP,
					"path", r.URL.Path,
					"limit", requests,
					"window", window)

				w.Header().Set("Content-Type", contentTypeJSON)
				w.Header().Set("X-RateLimit-Limit", strconv.Itoa(requests))
				w.Header().Set("X-RateLimit-Window", window.String())
				w.WriteHeader(http.StatusTooManyRequests)

				response := map[string]interface{}{
					respKeyError:     "Rate limit exceeded",
					respKeyMessage:   fmt.Sprintf("Maximum %d requests per %s", requests, window),
					respKeyRequestID: GetRequestID(r),
					respKeyTimestamp: time.Now().UTC(),
					"retry_after":    window.Seconds(),
				}
				_ = json.NewEncoder(w).Encode(response)
				return
			}

			// Add rate limit headers
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(requests))
			w.Header().Set("X-RateLimit-Window", window.String())

			next.ServeHTTP(w, r)
		})
	}
}

// GetRequestID extracts the request ID from context.
func GetRequestID(r *http.Request) string {
	if requestID, ok := r.Context().Value(RequestIDKey).(string); ok {
		return requestID
	}
	return unknownValue
}

// getClientIP extracts the real client IP address from the request.
func getClientIP(r *http.Request) string {
	// Check X-Forwarded-For header first (for load balancers/proxies)
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		// Take the first IP if multiple are present
		if ips := strings.Split(xff, ","); len(ips) > 0 {
			return strings.TrimSpace(ips[0])
		}
	}

	// Check X-Real-IP header
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return xri
	}

	// Fall back to RemoteAddr
	if strings.Contains(r.RemoteAddr, ":") {
		if ip := strings.Split(r.RemoteAddr, ":")[0]; ip != "" {
			return ip
		}
	}

	return unknownValue
}

// SecurityHeaders adds common security headers.
func SecurityHeaders() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Security headers
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("X-XSS-Protection", "1; mode=block")
			w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
			w.Header().Set("Content-Security-Policy", "default-src 'self'")

			next.ServeHTTP(w, r)
		})
	}
}
