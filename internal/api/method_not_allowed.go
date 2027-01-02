package api

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/gorilla/mux"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/api/requestid"
)

// apiRouter returns the /api/v1 subrouter. On it and on the main router a
// known path with the wrong method is 405 with Allow, not 404.
func (s *Server) apiRouter() *mux.Router {
	api := s.router.PathPrefix("/api/v1").Subrouter()
	s.router.MethodNotAllowedHandler = s.methodNotAllowedHandler()
	api.NotFoundHandler = s.apiNotFoundHandler()
	return api
}

// methodNotAllowedHandler answers a request whose path a route serves, but not
// with the request's method: 405 with an Allow header naming the methods that
// path takes. mux runs it without the router's middleware, so it adds the
// request ID and security headers itself.
func (s *Server) methodNotAllowedHandler() http.Handler {
	return withUnroutedMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.writeMethodNotAllowed(w, r, s.allowedMethods(r))
	}))
}

// withUnroutedMiddleware applies the router middleware a response to a
// request no route matched needs, since mux runs none for it: a request ID
// and the security headers.
func withUnroutedMiddleware(h http.Handler) http.Handler {
	return requestid.Middleware(middleware.SecurityHeaders()(h))
}

// apiNotFoundHandler is the /api/v1 subrouter's NotFoundHandler. gorilla/mux
// v1.8.1 loses a method mismatch inside a subrouter (each child route's
// /api/v1 prefix matcher clears it), so a known path with the wrong method
// arrives here as not found. It answers 405 when some route serves the path,
// and otherwise a JSON 404 in the API's error shape: an unknown API path,
// or an ID that is not a UUID where {id} matches only UUIDs.
func (s *Server) apiNotFoundHandler() http.Handler {
	return withUnroutedMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allowed := s.allowedMethods(r); len(allowed) > 0 {
			s.writeMethodNotAllowed(w, r, allowed)
			return
		}
		apihandlers.WriteError(w, r, http.StatusNotFound,
			fmt.Errorf("no API route for %s", middleware.SafeRequestPath(r)))
	}))
}

// writeMethodNotAllowed writes the 405 response. It logs at debug level, not
// through writeError's error log: a client's wrong method is not a server
// error, and this path runs outside the rate limit.
func (s *Server) writeMethodNotAllowed(w http.ResponseWriter, r *http.Request, allowed []string) {
	requestID := requestid.FromContext(r.Context())
	s.logger.Debug("Method not allowed",
		"request_id", requestID, "method", r.Method, "path", middleware.SafeRequestPath(r), "allow", allowed)

	if len(allowed) > 0 {
		w.Header().Set("Allow", strings.Join(allowed, ", "))
	}
	apihandlers.WriteError(w, r, http.StatusMethodNotAllowed,
		fmt.Errorf("method %s not allowed on %s", r.Method, middleware.SafeRequestPath(r)))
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
