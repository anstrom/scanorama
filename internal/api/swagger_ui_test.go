package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const strictPolicy = "default-src 'self'"

func getPage(t *testing.T, server *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
	return w
}

// directive returns the sources of one directive of a policy.
func directive(policy, name string) []string {
	for _, d := range strings.Split(policy, ";") {
		if f := strings.Fields(d); len(f) > 0 && f[0] == name {
			return f[1:]
		}
	}
	return nil
}

// A browser runs the page's inline script only if the policy names its hash.
// This also fails when an http-swagger update changes the page in a way the
// hashes no longer cover.
func TestSwaggerIndex_PolicyAllowsExactlyItsInlineCode(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)
	w := getPage(t, server, "/swagger/index.html")
	require.Equal(t, http.StatusOK, w.Code)
	page := w.Body.String()
	policy := w.Header().Get("Content-Security-Policy")

	hash := func(code string) string {
		sum := sha256.Sum256([]byte(code))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	cut := func(open, end string) string {
		_, rest, ok := strings.Cut(page, open)
		require.True(t, ok, "page has no %s", open)
		code, _, ok := strings.Cut(rest, end)
		require.True(t, ok)
		return code
	}
	script := cut("<script>", "</script>")
	assert.Contains(t, script, "SwaggerUIBundle(")
	assert.Equal(t, []string{"'self'", hash(script)}, directive(policy, "script-src"))
	assert.Equal(t, []string{"'self'", hash(cut("<style>", "</style>")), hash(swaggerLogoStyle)},
		directive(policy, "style-src"))
	assert.True(t, strings.Contains(
		getPage(t, server, "/swagger/swagger-ui-standalone-preset.js").Body.String(), swaggerLogoStyle),
		"the logo's style changed; update swaggerLogoStyle")
	assert.Equal(t, []string{"'unsafe-hashes'", hash(cut(` style="`, `"`))}, directive(policy, "style-src-attr"))
	assert.Equal(t, []string{"'self'", "data:"}, directive(policy, "img-src"))
	assert.Equal(t, []string{"'self'"}, directive(policy, "default-src"))
	assert.NotContains(t, policy, "unsafe-inline")
	assert.NotContains(t, policy, "unsafe-eval")

	// Every script tag is one of the forms the policy covers.
	for _, tag := range regexp.MustCompile(`<script[^>]*>`).FindAllString(page, -1) {
		assert.Regexp(t, `^<script( src="\./[^"]+")?>$`, tag)
	}
	assert.NotRegexp(t, `\son[a-z]+="`, page, "inline event handlers are not covered")
}

func TestSwaggerPolicy_OnlyOnTheIndexPage(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)
	for _, path := range []string{
		"/docs", "/swagger/", "/swagger/doc.json", "/swagger/swagger-ui-bundle.js",
		"/swagger/other/index.html", "/api/v1/liveness",
	} {
		assert.Equal(t, strictPolicy, getPage(t, server, path).Header().Get("Content-Security-Policy"), path)
	}
}

// Without a host in the spec, "Try it out" calls the server the page came from.
func TestSwaggerSpec_NamesNoHost(t *testing.T) {
	server, err := New(createTestConfig(), nil)
	require.NoError(t, err)
	var spec map[string]any
	w := getPage(t, server, "/swagger/doc.json")
	assert.Equal(t, "application/json; charset=utf-8", w.Header().Get("Content-Type"))
	require.NoError(t, json.NewDecoder(w.Body).Decode(&spec))
	assert.NotContains(t, spec, "host", "an empty host is not valid Swagger 2.0")

	// Nothing else differs from the generated file.
	file, err := os.ReadFile("../../docs/swagger/swagger.json")
	require.NoError(t, err)
	var generated map[string]any
	require.NoError(t, json.Unmarshal(file, &generated))
	assert.Equal(t, "/api/v1", spec["basePath"])
	assert.Empty(t, spec["schemes"])
	delete(spec, "schemes") // always written by the template; may be empty
	assert.Equal(t, generated, spec)
}
