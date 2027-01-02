// Package middleware provides HTTP middleware functions for the Scanorama API server.
// This package implements logging, metrics, authentication, rate limiting, and other
// cross-cutting concerns for API requests.
package middleware

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anstrom/scanorama/internal/api/requestid"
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
	// authSessionPathV1 is the web UI sign-in endpoint; it authenticates itself.
	authSessionPathV1 = "/api/v1/auth/session"
	// The OIDC sign-in endpoints are browser navigations that authenticate
	// through the provider.
	oidcLoginPathV1    = "/api/v1/auth/oidc/login"
	oidcCallbackPathV1 = "/api/v1/auth/oidc/callback"
	apiPrefixV1        = "/api/v1"
	unknownValue       = "unknown"
	headerFetchSite    = "Sec-Fetch-Site"

	// statusClientClosedRequest is the 499 the handlers package also answers
	// with when the client went away before the response.
	statusClientClosedRequest = 499
)

// ContextKey represents a context key type.
type ContextKey string

const (
	// StartTimeKey is the context key for request start time.
	StartTimeKey ContextKey = "start_time"
	// APIKeyInfoKey is the context key for API key information.
	APIKeyInfoKey ContextKey = "api_key_info"
	// ConfigKeyIDKey holds the derived identifier of an authenticated config key.
	ConfigKeyIDKey ContextKey = "config_key_id"
	// SessionInfoKey is the context key for the *auth.SessionInfo of a
	// request authenticated by a web UI session.
	SessionInfoKey ContextKey = "session_info"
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
	allowed, _ := rl.Check(ip)
	return allowed
}

// Check reports whether the request fits in the window and, if not, when a
// slot becomes available without any further accepted requests.
func (rl *RateLimiter) Check(ip string) (bool, time.Duration) {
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
		if len(filtered) == 0 {
			return false, rl.window
		}
		return false, filtered[0].Add(rl.window).Sub(now)
	}

	// Add current request
	filtered = append(filtered, now)
	rl.requests[ip] = filtered

	return true, 0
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
	return AuthenticationWith(auth.NewAuthenticator(true, configKeys, database), logger)
}

// AuthenticationWith creates the authentication middleware over a shared
// Authenticator. Requests authenticate with an API key (X-API-Key or
// Authorization: Bearer) or, for the web UI, the session cookie.
func AuthenticationWith(a *auth.Authenticator, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isPublicPath(r.URL.Path) {
				// Sign-in and sign-out are public but still must not be
				// triggerable from another origin (login CSRF, forced logout).
				if r.URL.Path == authSessionPathV1 && crossOriginUnsafe(r) {
					writeAuthError(w, r, http.StatusForbidden, "Cross-origin request rejected", "")
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			if apiKey := apiKeyFromHeaders(r); apiKey != "" {
				authenticateKey(a, logger, next, w, r, apiKey)
				return
			}

			if cookie, err := r.Cookie(auth.SessionCookieName); err == nil && cookie.Value != "" {
				authenticateSession(a, logger, next, w, r, cookie.Value)
				return
			}

			logger.Warn("API request without authentication",
				"request_id", GetRequestID(r),
				"path", SafeRequestPath(r),
				"remote_addr", getClientIP(r))
			writeAuthError(w, r, http.StatusUnauthorized, "Authentication required",
				"Provide API key in X-API-Key header or Authorization: Bearer <key>")
		})
	}
}

// SafeRequestPath conceals the identifier on API key management requests.
func SafeRequestPath(r *http.Request) string {
	const keyPath = apiPrefixV1 + "/apikeys/"
	if strings.HasPrefix(r.URL.Path, keyPath) {
		return keyPath + "{id}"
	}
	return r.URL.Path
}

// isPublicPath reports paths that never require authentication. The session
// endpoint authenticates its own requests.
func isPublicPath(path string) bool {
	switch path {
	case healthPathV1, versionPathV1, livenessPathV1, authSessionPathV1, oidcLoginPathV1, oidcCallbackPathV1:
		return true
	}
	return false
}

func apiKeyFromHeaders(r *http.Request) string {
	if key := r.Header.Get("X-API-Key"); key != "" {
		return key
	}
	if authHeader := r.Header.Get("Authorization"); strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimPrefix(authHeader, "Bearer ")
	}
	return ""
}

func authenticateKey(
	a *auth.Authenticator, logger *slog.Logger, next http.Handler,
	w http.ResponseWriter, r *http.Request, apiKey string,
) {
	cred, err := a.ValidateKey(r.Context(), apiKey)
	if err != nil && !errors.Is(err, auth.ErrInvalidCredentials) {
		writeAuthUnchecked(logger, w, r, err)
		return
	}
	if err != nil {
		logger.Warn("API request with invalid key",
			"request_id", GetRequestID(r),
			"path", SafeRequestPath(r),
			"remote_addr", getClientIP(r))
		writeAuthError(w, r, http.StatusUnauthorized, "Authentication failed: Invalid API key", "")
		return
	}
	if !allowRole(logger, w, r, cred.Role) {
		return
	}
	if cred.APIKey != nil {
		logger.Debug("API request authenticated via database",
			"request_id", GetRequestID(r),
			"path", SafeRequestPath(r),
			"key_id", cred.APIKey.ID,
			"key_name", cred.APIKey.Name,
			"remote_addr", getClientIP(r))
		// Store key info in context for potential use by handlers
		r = r.WithContext(context.WithValue(r.Context(), APIKeyInfoKey, cred.APIKey))
		r = withStarter(r, db.StarterAPIKey, auth.IdentityOf("key", cred.APIKey.ID), cred.APIKey.Name)
	} else {
		r = r.WithContext(context.WithValue(r.Context(), ConfigKeyIDKey, cred.ConfigKeyHash))
		r = withStarter(r, db.StarterAPIKey, auth.IdentityOf("config-key", cred.ConfigKeyHash), "")
		logger.Debug("API request authenticated via config",
			"request_id", GetRequestID(r),
			"path", SafeRequestPath(r),
			"remote_addr", getClientIP(r))
	}
	next.ServeHTTP(w, withWebSocketAccessCheck(r, cred.Role, func(ctx context.Context) (string, error) {
		return a.CurrentKeyRole(ctx, cred)
	}))
}

func authenticateSession(
	a *auth.Authenticator, logger *slog.Logger, next http.Handler,
	w http.ResponseWriter, r *http.Request, token string,
) {
	info, err := a.Session(r.Context(), token)
	if err != nil && !errors.Is(err, auth.ErrSessionNotFound) {
		writeAuthUnchecked(logger, w, r, err)
		return
	}
	if err != nil {
		logger.Info("API request with invalid or expired session",
			"request_id", GetRequestID(r),
			"path", SafeRequestPath(r),
			"remote_addr", getClientIP(r))
		writeAuthError(w, r, http.StatusUnauthorized, "Session expired or invalid", "Sign in again")
		return
	}
	// The cookie is SameSite=Strict, but sibling services on the same site
	// could still send it; reject state-changing cross-origin requests.
	if crossOriginUnsafe(r) {
		logger.Warn("Cross-origin request with session cookie rejected",
			"request_id", GetRequestID(r),
			"path", SafeRequestPath(r),
			"origin", r.Header.Get("Origin"),
			"remote_addr", getClientIP(r))
		writeAuthError(w, r, http.StatusForbidden, "Cross-origin request rejected", "")
		return
	}
	if !allowRole(logger, w, r, info.Role) {
		return
	}
	r = withStarter(r, db.StarterUser, info.Identity, cmp.Or(info.DisplayName, info.Username))
	r = r.WithContext(context.WithValue(r.Context(), SessionInfoKey, info))
	next.ServeHTTP(w, withWebSocketAccessCheck(r, info.Role, func(ctx context.Context) (string, error) {
		current, err := a.Session(ctx, token)
		if err != nil {
			return "", err
		}
		return current.Role, nil
	}))
}

type webSocketAccessCheckKey struct{}

// WebSocketAccessCheck retrieves the recheck for the credential and path that
// authenticated the upgrade. Without authentication there is no check.
func WebSocketAccessCheck(ctx context.Context) func(context.Context) error {
	check, _ := ctx.Value(webSocketAccessCheckKey{}).(func(context.Context) error)
	return check
}

func withWebSocketAccessCheck(
	r *http.Request, previousRole string, role func(context.Context) (string, error),
) *http.Request {
	method, path := r.Method, r.URL.Path
	return r.WithContext(context.WithValue(r.Context(), webSocketAccessCheckKey{}, func(ctx context.Context) error {
		current, err := role(ctx)
		if err != nil {
			return err
		}
		// A demoted credential reconnects with its new role, even on a shared stream.
		if !requestRoleAllows(current, method, path) || auth.HigherRole(current, previousRole) != current {
			return auth.ErrInvalidCredentials
		}
		previousRole = current
		return nil
	}))
}

func requestRoleAllows(role, method, path string) bool {
	return auth.RoleAllows(role, method, strings.TrimPrefix(path, apiPrefixV1))
}

func allowRole(logger *slog.Logger, w http.ResponseWriter, r *http.Request, role string) bool {
	if requestRoleAllows(role, r.Method, r.URL.Path) {
		return true
	}
	logger.Warn("Request denied by role",
		"request_id", GetRequestID(r),
		"method", r.Method,
		"path", SafeRequestPath(r),
		"role", role,
		"remote_addr", getClientIP(r))
	writeAuthError(w, r, http.StatusForbidden, "Your role does not allow this action", "Signed in as "+role)
	return false
}

// CallerAPIKeyID returns the database key that authenticated the caller
// directly or started the caller's session.
func CallerAPIKeyID(ctx context.Context) string {
	if key, ok := ctx.Value(APIKeyInfoKey).(*auth.APIKeyInfo); ok && key != nil {
		return key.ID
	}
	if session, ok := ctx.Value(SessionInfoKey).(*auth.SessionInfo); ok && session != nil {
		return session.APIKeyID
	}
	return ""
}

// withStarter makes the scans the request creates record who started them.
func withStarter(r *http.Request, kind, id, name string) *http.Request {
	return r.WithContext(db.WithStarter(r.Context(), &db.Starter{Kind: kind, ID: id, Name: name}))
}

// crossOriginUnsafe reports a state-changing request sent from another origin.
func crossOriginUnsafe(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	// "none" is a request the user started, not a page.
	return r.Header.Get(headerFetchSite) != "none" && CrossOrigin(r)
}

// CrossOrigin reports whether a page of another origin sent the request,
// whatever its method. HTTP writes and WebSocket upgrades share it.
//
// Browsers label requests with Sec-Fetch-Site, which reflects the page the
// user is on and so survives reverse proxies that rewrite Host; it is
// authoritative when present. Browsers that leave it out (Chromium does on
// WebSocket handshakes) fall back to comparing Origin with the requested host
// or X-Forwarded-Host, treating loopback names as equivalent so the Vite dev
// proxy works.
//
// Neither header needs a trusted proxy: a page cannot set them on a WebSocket
// handshake, nor on a cross-origin fetch, where Sec-Fetch-Site is reserved to
// the browser and X-Forwarded-Host fails the CORS preflight. A client that is
// not a browser can set them, but could as well leave out Origin.
func CrossOrigin(r *http.Request) bool {
	switch r.Header.Get(headerFetchSite) {
	case "same-origin":
		return false
	case "same-site", "cross-site":
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false // non-browser client
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return true // includes "Origin: null"
	}
	return !originMatchesHost(u.Host, r.Host, r.Header.Get("X-Forwarded-Host"))
}

func originMatchesHost(originHost, host, forwardedHost string) bool {
	if strings.EqualFold(originHost, host) {
		return true
	}
	if forwardedHost != "" && strings.EqualFold(originHost, strings.TrimSpace(strings.Split(forwardedHost, ",")[0])) {
		return true
	}
	return isLoopbackHost(originHost) && isLoopbackHost(host)
}

func isLoopbackHost(hostport string) bool {
	h := hostport
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		h = host
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return ip.IsLoopback()
	}
	return strings.EqualFold(h, "localhost")
}

// writeAuthUnchecked answers a request whose credentials could not be
// checked. It must not be a 401: the credentials may well be valid, and the
// web UI takes a 401 as signed out.
func writeAuthUnchecked(logger *slog.Logger, w http.ResponseWriter, r *http.Request, err error) {
	// A client that hung up cancels the lookup; that says nothing about the database.
	if r.Context().Err() != nil {
		logger.Debug("API request ended before its credentials were checked",
			"request_id", GetRequestID(r),
			"path", SafeRequestPath(r),
			"error", err)
		w.WriteHeader(statusClientClosedRequest)
		return
	}
	logger.Error("API request credentials could not be checked",
		"request_id", GetRequestID(r),
		"path", SafeRequestPath(r),
		"remote_addr", getClientIP(r),
		"error", err)
	writeAuthError(w, r, http.StatusServiceUnavailable, "Credentials could not be checked",
		"The database is not available; try again shortly")
}

func writeAuthError(w http.ResponseWriter, r *http.Request, status int, msg, detail string) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	response := map[string]interface{}{
		respKeyError:     msg,
		respKeyRequestID: GetRequestID(r),
		respKeyTimestamp: time.Now().UTC(),
	}
	if detail != "" {
		response[respKeyMessage] = detail
	}
	_ = json.NewEncoder(w).Encode(response)
}

// isRateLimitExempt reports the monitoring endpoints the rate limit skips. A
// health check or load balancer sharing an IP with a busy client must not see
// 429 and mark the service down, and these requests do not count toward the
// client's budget.
func isRateLimitExempt(path string) bool {
	switch path {
	case healthPathV1, versionPathV1, livenessPathV1:
		return true
	}
	return false
}

// SetRetryAfter sets a whole-second delay and returns the same value for
// responses that describe the delay in their body.
func SetRetryAfter(w http.ResponseWriter, delay time.Duration) int {
	seconds := int((delay-1)/time.Second) + 1
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	return seconds
}

// RateLimit creates a rate limiting middleware. Requests to the health,
// liveness and version endpoints are exempt.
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
			if isRateLimitExempt(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			clientIP := getClientIP(r)

			if allowed, delay := limiter.Check(clientIP); !allowed {
				logger.Warn("Rate limit exceeded",
					"request_id", GetRequestID(r),
					"client_ip", clientIP,
					"path", SafeRequestPath(r),
					"limit", requests,
					"window", window)

				w.Header().Set("Content-Type", contentTypeJSON)
				w.Header().Set("X-RateLimit-Limit", strconv.Itoa(requests))
				w.Header().Set("X-RateLimit-Window", window.String())
				retryAfter := SetRetryAfter(w, delay)
				w.WriteHeader(http.StatusTooManyRequests)

				response := map[string]interface{}{
					respKeyError:     "Rate limit exceeded",
					respKeyMessage:   fmt.Sprintf("Maximum %d requests per %s", requests, window),
					respKeyRequestID: GetRequestID(r),
					respKeyTimestamp: time.Now().UTC(),
					"retry_after":    retryAfter,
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

// GetRequestID returns the request ID that requestid.Middleware stored in
// the request context, or "unknown".
func GetRequestID(r *http.Request) string {
	return requestid.FromContext(r.Context())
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
