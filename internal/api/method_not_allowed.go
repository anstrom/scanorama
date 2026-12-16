package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/api/requestid"
)

// apiRouter returns the /api/v1 subrouter. On it and on the main router a
// known path with the wrong method is 405 with Allow, not 404.
func (s *Server) apiRouter() *mux.Router {
	api := s.router.PathPrefix("/api/v1").Subrouter()
	s.router.MethodNotAllowedHandler = s.methodNotAllowedHandler()
	api.NotFoundHandler = s.apiNotFoundHandler(func() http.Handler { return s.router.NotFoundHandler })
	return api
}

// methodNotAllowedHandler answers a request whose path a route serves, but not
// with the request's method: 405 with an Allow header naming the methods that
// path takes. mux runs it without the router's middleware, so it adds the
// request ID and security headers itself.
func (s *Server) methodNotAllowedHandler() http.Handler {
	return withMethodNotAllowedMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.writeMethodNotAllowed(w, r, s.allowedMethods(r))
	}))
}

// withMethodNotAllowedMiddleware applies the router middleware a 405 response
// needs: a request ID and the security headers.
func withMethodNotAllowedMiddleware(h http.Handler) http.Handler {
	return requestid.Middleware(middleware.SecurityHeaders()(h))
}

// apiNotFoundHandler is the /api/v1 subrouter's NotFoundHandler. gorilla/mux
// v1.8.1 loses a method mismatch inside a subrouter (each child route's
// /api/v1 prefix matcher clears it), so a known path with the wrong method
// arrives here as not found. It answers 405 when some route serves the path
// and hands everything else to fallback, the router's own NotFoundHandler.
func (s *Server) apiNotFoundHandler(fallback func() http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allowed := s.allowedMethods(r); len(allowed) > 0 {
			withMethodNotAllowedMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				s.writeMethodNotAllowed(w, r, allowed)
			})).ServeHTTP(w, r)
			return
		}
		if h := fallback(); h != nil {
			h.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

// writeMethodNotAllowed writes the 405 response. It logs at debug level, not
// through writeError's error log: a client's wrong method is not a server
// error, and this path runs outside the rate limit.
func (s *Server) writeMethodNotAllowed(w http.ResponseWriter, r *http.Request, allowed []string) {
	requestID := requestid.FromContext(r.Context())
	s.logger.Debug("Method not allowed",
		"request_id", requestID, "method", r.Method, "path", r.URL.Path, "allow", allowed)

	if len(allowed) > 0 {
		w.Header().Set("Allow", strings.Join(allowed, ", "))
	}
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusMethodNotAllowed)
	_ = json.NewEncoder(w).Encode(ErrorResponse{
		Error:     fmt.Sprintf("method %s not allowed on %s", r.Method, r.URL.Path),
		Timestamp: time.Now().UTC(),
		RequestID: requestID,
	})
}

// allowedMethods lists, sorted, the methods of every route whose other
// matchers accept r's path.
func (s *Server) allowedMethods(r *http.Request) []string {
	seen := make(map[string]bool)
	probe := r.Clone(r.Context())
	_ = s.router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		methods, err := route.GetMethods()
		if err != nil {
			return nil // the route matches any method, or is a subrouter
		}
		for _, method := range methods {
			if seen[method] {
				continue
			}
			probe.Method = method
			var match mux.RouteMatch
			if route.Match(probe, &match) && match.MatchErr == nil {
				seen[method] = true
			}
		}
		return nil
	})

	allowed := make([]string, 0, len(seen))
	for method := range seen {
		allowed = append(allowed, method)
	}
	sort.Strings(allowed)
	return allowed
}
