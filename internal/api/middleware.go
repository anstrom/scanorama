package api

import (
	"bufio"
	"fmt"
	"mime"
	"net"
	"net/http"
	"time"

	gorilla "github.com/gorilla/handlers"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/api/requestid"
)

// Metrics constants.
const (
	statusServerErrorMin = 500
	metricsLabelMethod   = "method"
	metricsLabelStatus   = "status"
	httpMethodGET        = "GET"
	httpMethodPOST       = "POST"
	httpMethodPUT        = "PUT"
	httpMethodDELETE     = "DELETE"
	httpMethodOPTIONS    = "OPTIONS"
	contentTypeJSON      = "application/json"
)

// setupMiddleware configures middleware for the API server.
func (s *Server) setupMiddleware(apiConfig *Config, trustedProxies *middleware.TrustedProxies) {
	// Request ID first: every later middleware and handler logs it and puts
	// it in error responses.
	s.router.Use(requestid.Middleware)

	// Resolve the client IP before anything logs it or rate-limits on it.
	s.router.Use(middleware.ClientIP(trustedProxies))

	// Basic recovery middleware to prevent panics
	s.router.Use(s.recoveryMiddleware)

	// Basic logging middleware
	s.router.Use(s.loggingMiddleware)

	// Security headers middleware (always active)
	s.router.Use(middleware.SecurityHeaders())

	// Rate limiting middleware (conditional)
	if apiConfig.RateLimitEnabled {
		s.router.Use(middleware.RateLimit(apiConfig.RateLimitRequests, apiConfig.RateLimitWindow, s.logger))
	}

	// CORS middleware
	if apiConfig.EnableCORS {
		corsOptions := gorilla.AllowedOrigins(apiConfig.CORSOrigins)
		corsHeaders := gorilla.AllowedHeaders([]string{"Content-Type", "Authorization", "X-API-Key", requestid.Header})
		methods := []string{httpMethodGET, httpMethodPOST, httpMethodPUT, httpMethodDELETE, httpMethodOPTIONS}
		corsMethods := gorilla.AllowedMethods(methods)
		corsExposed := gorilla.ExposedHeaders([]string{requestid.Header})
		s.router.Use(gorilla.CORS(corsOptions, corsHeaders, corsMethods, corsExposed))
	}

	// Authentication middleware (supports both config and database keys)
	if apiConfig.AuthEnabled {
		s.router.Use(middleware.AuthenticationWith(s.authenticator, s.logger))
	}

	// Content type validation
	s.router.Use(s.contentTypeMiddleware)
}

// recoveryMiddleware recovers from panics and returns a 500 error.
func (s *Server) recoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				s.logger.Error("Panic in API handler",
					"request_id", requestid.FromContext(r.Context()),
					"error", err,
					"path", r.URL.Path,
					"method", r.Method)

				if !headersSent(w) {
					s.writeError(w, r, http.StatusInternalServerError, fmt.Errorf("internal server error"))
				}
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// loggingMiddleware logs HTTP requests.
func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		// Wrap response writer to capture status code
		wrapped := &responseWriter{ResponseWriter: w, statusCode: 200}

		next.ServeHTTP(wrapped, r)

		duration := time.Since(start)

		s.logger.Info("HTTP request",
			"request_id", requestid.FromContext(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"status", wrapped.statusCode,
			"duration", duration,
			"remote_addr", r.RemoteAddr,
			"client_ip", middleware.ClientIPFromRequest(r),
			"user_agent", r.UserAgent())

		// Record metrics
		s.metrics.Counter("http_requests_total", map[string]string{
			metricsLabelMethod: r.Method,
			metricsLabelStatus: fmt.Sprintf("%d", wrapped.statusCode),
		})

		s.metrics.Histogram("http_request_duration_seconds", duration.Seconds(), map[string]string{
			metricsLabelMethod: r.Method,
		})

		// Prometheus HTTP metrics (use route template to avoid high cardinality)
		if s.prom != nil {
			pathLabel := r.URL.Path
			if route := mux.CurrentRoute(r); route != nil {
				if tmpl, err := route.GetPathTemplate(); err == nil && tmpl != "" {
					pathLabel = routeLabel(tmpl)
				}
			}
			s.prom.IncrementHTTPRequests(r.Method, pathLabel, fmt.Sprintf("%d", wrapped.statusCode))
			s.prom.RecordHTTPDuration(r.Method, pathLabel, duration)
			if wrapped.statusCode >= statusServerErrorMin {
				s.prom.IncrementHTTPErrors(r.Method, pathLabel, "server_error")
			}
		}
	})
}

// contentTypeMiddleware validates content type for POST/PUT requests.
func (s *Server) contentTypeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == httpMethodPOST || r.Method == httpMethodPUT {
			contentType := r.Header.Get("Content-Type")
			if contentType != "" {
				mediaType, _, err := mime.ParseMediaType(contentType)
				if err != nil || mediaType != contentTypeJSON {
					s.writeError(w, r, http.StatusUnsupportedMediaType,
						fmt.Errorf("unsupported content type: %s", contentType))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// responseWriter wraps http.ResponseWriter to capture status code.
type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

// Unwrap returns the wrapped writer, so http.ResponseController reaches the
// connection: a handler that runs longer than the server's write timeout
// extends its own write deadline through it.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// Hijack implements http.Hijacker interface to support WebSocket upgrades
func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hijacker, ok := rw.ResponseWriter.(http.Hijacker); ok {
		return hijacker.Hijack()
	}
	return nil, nil, fmt.Errorf("responseWriter does not implement http.Hijacker")
}

// headersSent checks if headers have been sent.
func headersSent(w http.ResponseWriter) bool {
	// This is a simplified check - in real implementations you might use
	// reflection or other techniques to determine if headers were sent
	return false
}
