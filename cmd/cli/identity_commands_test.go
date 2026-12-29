package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
)

const inventoryHost = "00000000-0000-4000-8000-000000000001"

func TestInventoryCommands(t *testing.T) {
	const host = "/hosts/" + inventoryHost
	const decision = `{"action":"unknown","kind":"hardware","scope":{"type":"host"},"supersedes":[]}`
	const pin = `{"action":"select","kind":"os","scope":{"type":"host"},"family":"Linux",
		"product_id":"ubuntu","version":"22.04","supersedes":["d1"]}`
	const history = `{"data":[{"id":"d1","action":"select","kind":null,"scope":null,"product_id":null}]}`
	const preview = `{"action":"rollback","revision":"r1"}`
	const answer = `{"identity":{"hardware":{"state":"unknown"},"software":[]},"notes":"private","vendor":"unrelated"}`
	for _, tc := range []struct{ args, method, path, body, response, want string }{
		{"hosts identity " + inventoryHost, "GET", host, "", answer, "unknown"},
		{"hosts decisions " + inventoryHost + " --page 2", "GET", host + decisionsPath + "?page=2",
			"", history, "data"},
		{"hosts decide " + inventoryHost + " input.json", "POST", host + decisionsPath, decision, answer, "unknown"},
		{"hosts decide " + inventoryHost + " input.json", "POST", host + decisionsPath, pin,
			`{"identity":{"os":{"state":"accepted","family":"Linux"}}}`, `"family": "Linux"`},
		{"catalog", "GET", "/catalog/products", "", `{"revision":"r1","products":[]}`, "products"},
		{"catalog plex", "GET", "/catalog/products/plex", "", `{"revision":"r1","product":{"id":"plex"}}`, "plex"},
		{"local-rules list", "GET", "/local-rules", "", `{"revision":"r1","rules":[]}`, "rules"},
		{"local-rules lookup " + inventoryHost, "GET", "/local-rules" + host,
			"", `{"revision":"r1","matches":[],"identity":{"hardware":{"state":"accepted"}}}`, "accepted"},
		{"local-rules preview input.json", "POST", "/local-rules/preview", preview,
			`{"handle":"once","target":{"after":{"identity":{"os":{"state":"accepted"}}}}}`, "accepted"},
		{"local-rules confirm once", "POST", "/local-rules/confirm", `{"handle":"once"}`, `{"revision":"r2"}`, "r2"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.method, r.Method)
				assert.Equal(t, "/api/v1"+tc.path, r.RequestURI)
				assert.Equal(t, "test-key", r.Header.Get("X-API-Key"))
				if tc.body != "" {
					data, err := io.ReadAll(r.Body)
					assert.NoError(t, err)
					assert.JSONEq(t, tc.body, string(data))
				}
				_, _ = io.WriteString(w, tc.response)
			}))
			defer server.Close()
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "input.json"), []byte(tc.body), 0600))
			got := runCLI(t, dir, server.URL, strings.Fields(tc.args)...)
			require.Zero(t, got.code, got.stderr)
			require.Contains(t, got.stdout, tc.want)
			if tc.response == history {
				require.JSONEq(t, history, got.stdout)
			}
			require.NotContains(t, got.stdout, "private")
			require.NotContains(t, got.stdout, "unrelated")
		})
	}
}

func TestDecisionConflict(t *testing.T) {
	for _, tc := range []struct{ name, response, want string }{
		{"live", `{"message":"changed","current_decision_ids":["d1"]}`, `Current decision IDs ["d1"]`},
		{"empty", `{"message":"changed","current_decision_ids":[]}`, "Current decision IDs []"},
		{"absent", `{"message":"changed"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, http.MethodPost, r.Method)
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, tc.response)
			}))
			defer server.Close()
			got := runDecisionFile(t, server.URL, `{"action":"revoke","supersedes":["old"]}`)
			require.EqualValues(t, 1, requests.Load())
			require.Contains(t, got.stderr, "changed")
			if tc.want == "" {
				require.NotContains(t, got.stderr, "Current decision IDs")
			} else {
				require.Contains(t, got.stderr, tc.want)
			}
		})
	}
}

func runDecisionFile(t *testing.T, server, body string) cliResult {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "input.json"), []byte(body), 0600))
	got := runCLI(t, dir, server, "hosts", "decide", inventoryHost, "input.json")
	require.Equal(t, 1, got.code)
	require.Empty(t, got.stdout)
	require.NotContains(t, got.stderr, "Usage:")
	return got
}

func TestInvalidDecisionFiles(t *testing.T) {
	// The CLI checks JSON syntax. The API owns validation of the decision fields.
	router := mux.NewRouter()
	h := &handlers.HostHandler{}
	router.HandleFunc("/api/v1/hosts/{id}/identity/decisions", h.DecideHostIdentity).Methods(http.MethodPost)
	server := httptest.NewServer(router)
	defer server.Close()
	badJSON := runDecisionFile(t, server.URL, `{"action":`)
	require.Contains(t, badJSON.stderr, "expected one JSON request object")
	unknown := runDecisionFile(t, server.URL, `{"action":"unknown","supersedes":[],"typo":true}`)
	require.Contains(t, unknown.stderr, "unknown field")
	noFamily := runDecisionFile(t, server.URL,
		`{"action":"select","kind":"os","scope":{"type":"host"},"product_id":"ubuntu","supersedes":[]}`)
	require.Contains(t, noFamily.stderr, "family is required")
}

func TestInventoryReadError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"access denied"}`)
	}))
	defer server.Close()
	for _, args := range [][]string{{"catalog"}, {"local-rules", "list"}, {"hosts", "identity", inventoryHost}} {
		got := runCLI(t, t.TempDir(), server.URL, args...)
		require.Equal(t, 1, got.code)
		require.Empty(t, got.stdout)
		require.Contains(t, got.stderr, "access denied")
		require.NotContains(t, got.stderr, "Usage:")
	}
}
