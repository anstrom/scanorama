package api

import (
	"bufio"
	"errors"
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
	statusNoResponse     = 0 // recorded for a request cut before any response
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

	// Logging and metrics go outside recovery, so they record the response
	// recovery gives a panicking request.
	s.router.Use(s.loggingMiddleware)
	s.router.Use(s.recoveryMiddleware)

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

// recoveryMiddleware recovers from handler panics.
func (s *Server) recoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := wrapResponseWriter(w)
		defer func() {
			if recovered := recover(); recovered != nil {
				s.recoverPanic(rw, r, recovered)
			}
		}()
		next.ServeHTTP(rw, r)
	})
}

// recoverPanic answers a request whose handler panicked. One with no response
// yet gets a 500. A response that has started cannot be replaced, so the
// connection is cut to show the client that it is incomplete.
// http.ErrAbortHandler asks for that cut itself and is not logged as a panic.
func (s *Server) recoverPanic(rw *responseWriter, r *http.Request, recovered any) {
	abort := recovered == http.ErrAbortHandler
	if !abort {
		s.logger.Error("Panic in API handler",
			"request_id", requestid.FromContext(r.Context()),
			"error", recovered,
			"path", middleware.SafeRequestPath(r),
			"method", r.Method)

		if !rw.wroteHeader {
			// The handler set these for the response it did not send.
			rw.Header().Del("Content-Length")
			rw.Header().Del("Content-Encoding")
			s.writeError(rw, r, http.StatusInternalServerError, fmt.Errorf("internal server error"))
			return
		}
	}

	rw.aborted = true
	switch {
	case rw.hijacked:
		// The connection is the handler's, and net/http leaves it alone.
		if !abort {
			return
		}
	case rw.wroteHeader:
		// Send what was written, so the client gets the status that is recorded.
		_ = rw.FlushError()
	default:
		rw.statusCode = statusNoResponse
	}
	panic(http.ErrAbortHandler)
}

// loggingMiddleware logs HTTP requests.
func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrapped := wrapResponseWriter(w)
		// Deferred: an aborted request leaves the handler chain as a panic.
		defer s.recordRequest(r, wrapped, time.Now())
		next.ServeHTTP(wrapped, r)
	})
}

// recordRequest logs a finished request and counts it in the metrics.
func (s *Server) recordRequest(r *http.Request, rw *responseWriter, start time.Time) {
	duration := time.Since(start)
	status := fmt.Sprintf("%d", rw.statusCode)

	s.logger.Info("HTTP request",
		"request_id", requestid.FromContext(r.Context()),
		"method", r.Method,
		"path", middleware.SafeRequestPath(r),
		"status", rw.statusCode,
		"duration", duration,
		"remote_addr", r.RemoteAddr,
		"client_ip", middleware.ClientIPFromRequest(r),
		"user_agent", r.UserAgent())

	// Record metrics
	s.metrics.Counter("http_requests_total", map[string]string{
		metricsLabelMethod: r.Method,
		metricsLabelStatus: status,
	})

	// The handler of a hijacked connection returns when the connection closes,
	// so its duration is not a response time.
	timed := !rw.hijacked
	if timed {
		s.metrics.Histogram("http_request_duration_seconds", duration.Seconds(), map[string]string{
			metricsLabelMethod: r.Method,
		})
	}

	// Prometheus HTTP metrics (use route template to avoid high cardinality)
	if s.prom == nil {
		return
	}
	pathLabel := r.URL.Path
	if route := mux.CurrentRoute(r); route != nil {
		if tmpl, err := route.GetPathTemplate(); err == nil && tmpl != "" {
			pathLabel = routeLabel(tmpl)
		}
	}
	s.prom.IncrementHTTPRequests(r.Method, pathLabel, status)
	if timed {
		s.prom.RecordHTTPDuration(r.Method, pathLabel, duration)
	}
	switch {
	case rw.aborted:
		s.prom.IncrementHTTPErrors(r.Method, pathLabel, "aborted")
	case rw.statusCode >= statusServerErrorMin:
		s.prom.IncrementHTTPErrors(r.Method, pathLabel, "server_error")
	}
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

// responseWriter wraps http.ResponseWriter to record the response the client
// gets. The logging and recovery middleware share one per request.
type responseWriter struct {
	http.ResponseWriter
	statusCode int
	// wroteHeader is set once the response has started: a final status is
	// written, or the connection is hijacked.
	wroteHeader bool
	hijacked    bool
	// aborted is set when the connection is cut instead of completing the response.
	aborted bool
}

// wrapResponseWriter returns w as a *responseWriter, wrapping it unless it is one.
func wrapResponseWriter(w http.ResponseWriter) *responseWriter {
	if rw, ok := w.(*responseWriter); ok {
		return rw
	}
	return &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.ResponseWriter.WriteHeader(code)
	// net/http ignores a second status. Informational ones other than 101
	// precede the final status.
	if !rw.wroteHeader && (code >= http.StatusOK || code == http.StatusSwitchingProtocols) {
		rw.statusCode = code
		rw.wroteHeader = true
	}
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	rw.wroteHeader = true // without WriteHeader this sends 200
	return rw.ResponseWriter.Write(b)
}

// FlushError sends the buffered response. http.ResponseController calls it, so
// a flush cannot bypass the wrapper through Unwrap.
func (rw *responseWriter) FlushError() error {
	err := http.NewResponseController(rw.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		rw.wroteHeader = true
	}
	return err
}

// Flush implements http.Flusher.
func (rw *responseWriter) Flush() {
	_ = rw.FlushError()
}

// Unwrap returns the wrapped writer, so http.ResponseController reaches the
// connection: a handler that runs longer than the server's write timeout
// extends its own write deadline through it.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// Hijack implements http.Hijacker interface to support WebSocket upgrades
func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := rw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("responseWriter does not implement http.Hijacker")
	}
	conn, buf, err := hijacker.Hijack()
	if err == nil {
		rw.hijacked = true
		// Only WebSocket upgrades hijack, and the upgrader writes its 101 on
		// the connection, past WriteHeader.
		if !rw.wroteHeader {
			rw.statusCode = http.StatusSwitchingProtocols
			rw.wroteHeader = true
		}
	}
	return conn, buf, err
}
