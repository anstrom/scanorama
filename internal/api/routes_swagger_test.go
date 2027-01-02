package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/docs/swagger"
	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
)

// undocumentedRoutes are registered routes that are deliberately absent from
// the OpenAPI spec, keyed by "METHOD /path-template".
var undocumentedRoutes = map[string]string{
	// WebSocket upgrades: not request/response endpoints.
	"GET /api/v1/ws":       "websocket",
	"GET /api/v1/ws/scans": "websocket",
	"GET /api/v1/ws/logs":  "websocket",
	// API docs and the Prometheus scrape endpoint live outside /api/v1.
	"GET /docs":     "docs redirect",
	"GET /docs/":    "docs redirect",
	"GET /api-docs": "docs redirect",
	"GET /metrics":  "prometheus exposition format",
	"ANY /swagger/": "swagger UI",
}

// normalizePath blanks path parameters, whose names differ between the routes
// ({id}) and the spec ({scanId}). A mux parameter's regexp may hold braces of
// its own ({id:[0-9a-f]{8}-...}), so it skips to the matching close brace.
func normalizePath(p string) string {
	var b strings.Builder
	depth := 0
	for _, c := range p {
		switch {
		case c == '{':
			if depth == 0 {
				b.WriteString("{}")
			}
			depth++
		case c == '}':
			depth--
		case depth == 0:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// documentedOperations returns "METHOD /api/v1/path" for every operation in
// the generated spec, with normalized path parameters.
func documentedOperations(t *testing.T) map[string]bool {
	t.Helper()
	var spec struct {
		BasePath string                    `json:"basePath"`
		Paths    map[string]map[string]any `json:"paths"`
	}
	require.NoError(t, json.Unmarshal([]byte(swagger.SwaggerInfo.ReadDoc()), &spec))
	require.NotEmpty(t, spec.Paths, "generated spec has no paths")

	ops := make(map[string]bool)
	for path, methods := range spec.Paths {
		for method := range methods {
			ops[strings.ToUpper(method)+" "+normalizePath(spec.BasePath+path)] = true
		}
	}
	return ops
}

// TestRoutes_AllDocumentedInSwagger fails when a route is registered without
// swagger annotations, or when the spec documents a route that is not
// registered. `make docs` only regenerates the spec from the
// annotations, so its drift check cannot catch a route that has none.
func TestRoutes_AllDocumentedInSwagger(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)
	documented := documentedOperations(t)

	var missing []string
	seen := make(map[string]bool)
	registered := make(map[string]bool) // normalized, for the reverse check
	walkErr := server.router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		if route.GetHandler() == nil {
			return nil // a subrouter such as /api/v1; Walk visits its routes next
		}
		tmpl, err := route.GetPathTemplate()
		if err != nil {
			return err
		}
		methods, err := route.GetMethods()
		if err != nil {
			methods = []string{"ANY"} // no method matcher, e.g. the /swagger/ mount
		}
		for _, method := range methods {
			key := method + " " + tmpl
			seen[key] = true
			registered[method+" "+normalizePath(tmpl)] = true
			if _, ok := undocumentedRoutes[key]; ok {
				continue
			}
			if !documented[method+" "+normalizePath(tmpl)] {
				missing = append(missing, key)
			}
		}
		return nil
	})
	require.NoError(t, walkErr)

	sort.Strings(missing)
	require.Empty(t, missing,
		"routes registered without swagger annotations; annotate the handlers and run `make docs`")

	// The spec must not describe routes that do not exist.
	var stale []string
	for op := range documented {
		if !registered[op] {
			stale = append(stale, op)
		}
	}
	sort.Strings(stale)
	require.Empty(t, stale, "swagger documents operations with no registered route")

	// Keep the exclusion list honest: every entry must still be a route.
	for key := range undocumentedRoutes {
		require.True(t, seen[key], "undocumentedRoutes lists %q, which is no longer registered", key)
	}
	require.True(t, seen[http.MethodPost+" /api/v1/profiles/{id}/clone"], "router walk missed the API routes")
}

// TestResponseFields checks the generated contract. A field with omitempty
// can be absent from every HTTP response and still appear in client types.
func TestResponseFields(t *testing.T) {
	var spec struct {
		Definitions map[string]struct {
			Properties map[string]any `json:"properties"`
		} `json:"definitions"`
	}
	require.NoError(t, json.Unmarshal([]byte(swagger.SwaggerInfo.ReadDoc()), &spec))
	for _, tt := range []struct {
		schema       string
		keep, absent []string
	}{
		{"HostResponse", []string{"notes", "discovery_method", "tags"},
			[]string{"description", "metadata", "last_scan_id", "discovered_by"}},
		{"ScheduleResponse", []string{"enabled", "network_name", "run_count", "success_count", "error_count",
			"last_error", "last_duration"},
			[]string{"description", "max_run_time", "retry_delay", "avg_duration", "created_by"}},
		{"ProfileResponse", []string{"usage_count", "last_used", "max_host_group_size", "min_host_group_size",
			"default", "scripts"}, []string{"created_by", "tags"}},
		{"ScanResponse", []string{"schedule_id", "nmap_version"}, []string{"created_by", "tags"}},
		{"ScanResult", []string{"hostname", "service"}, []string{"version", "banner"}},
	} {
		t.Run(tt.schema, func(t *testing.T) {
			fields := spec.Definitions["handlers."+tt.schema].Properties
			for _, key := range tt.keep {
				require.Contains(t, fields, key)
			}
			for _, key := range tt.absent {
				require.NotContains(t, fields, key)
			}
		})
	}
}

func TestProfileForkRouteReturnsNotFound(t *testing.T) {
	router := mux.NewRouter()
	(&Server{}).setupProfileRoutes(router, &apihandlers.ProfileHandler{})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/profiles/example/fork", http.NoBody))
	require.Equal(t, http.StatusNotFound, w.Code)
}
