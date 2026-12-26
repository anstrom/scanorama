package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"

	httpSwagger "github.com/swaggo/http-swagger/v2"

	"github.com/anstrom/scanorama/docs/swagger"
)

const (
	swaggerIndexPath = "/swagger/index.html"
	swaggerSpecPath  = "/swagger/doc.json"
	// swaggerLogoStyle is the style element the Swagger UI adds at runtime,
	// for its logo. If an update changes it, the logo loses its colors.
	swaggerLogoStyle = ".logo_small_svg__cls-2{fill:#fff}.logo_small_svg__cls-3{fill:#85ea2d}"
)

var (
	inlineScript    = regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	inlineStyle     = regexp.MustCompile(`(?s)<style>(.*?)</style>`)
	inlineStyleAttr = regexp.MustCompile(`\sstyle="([^"]*)"`)
)

// newSwaggerHandler serves the Swagger UI. Its index page starts the UI from
// an inline script, which the policy of middleware.SecurityHeaders blocks, so
// that one page gets a policy of its own. Everything else under /swagger/
// keeps the strict one.
func newSwaggerHandler() http.Handler {
	ui := httpSwagger.Handler(
		httpSwagger.URL(swaggerSpecPath),
		httpSwagger.DeepLinking(true),
		httpSwagger.DocExpansion("none"),
	)
	policy := swaggerIndexPolicy(renderSwaggerIndex(ui))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == swaggerSpecPath && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(swaggerSpec())
			return
		}
		if r.URL.Path == swaggerIndexPath {
			w.Header().Set("Content-Security-Policy", policy)
		}
		ui.ServeHTTP(w, r)
	})
}

// swaggerSpec returns the API spec without the empty host that swag's template
// always writes: Swagger 2.0 allows no host, but not an empty one. It renders
// the spec once, because ReadDoc writes to the shared SwaggerInfo.
var swaggerSpec = sync.OnceValue(func() []byte {
	doc := []byte(swagger.SwaggerInfo.ReadDoc())
	var spec map[string]json.RawMessage
	if err := json.Unmarshal(doc, &spec); err != nil {
		return doc
	}
	if string(spec["host"]) == `""` {
		delete(spec, "host")
	}
	without, err := json.Marshal(spec)
	if err != nil {
		return doc
	}
	return without
})

// swaggerIndexPolicy returns the content security policy for the index page:
// the default one plus exactly the inline code that page contains, by hash,
// the style of the logo, and the data: images of the Swagger UI style sheet.
// Any other inline script or style, eval and foreign sources stay blocked. The
// page's hashes are taken from the rendered page, so they follow updates of the
// http-swagger module.
func swaggerIndexPolicy(index []byte) string {
	return strings.Join([]string{
		"default-src 'self'",
		"script-src 'self'" + cspHashes(inlineScript, index),
		"style-src 'self'" + cspHashes(inlineStyle, index) + cspHash([]byte(swaggerLogoStyle)),
		"style-src-attr 'unsafe-hashes'" + cspHashes(inlineStyleAttr, index),
		"img-src 'self' data:",
		"frame-ancestors 'none'",
		"base-uri 'self'",
		"form-action 'self'",
	}, "; ")
}

// cspHash returns the CSP source for one piece of inline code, with a leading
// space.
func cspHash(code []byte) string {
	sum := sha256.Sum256(code)
	return " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// cspHashes returns the CSP sources for the inline code that pattern captures
// in page.
func cspHashes(pattern *regexp.Regexp, page []byte) string {
	var b strings.Builder
	for _, m := range pattern.FindAllSubmatch(page, -1) {
		b.WriteString(cspHash(m[1]))
	}
	return b.String()
}

// renderSwaggerIndex returns the index page. It is the same for every request.
func renderSwaggerIndex(ui http.Handler) []byte {
	req, err := http.NewRequest(http.MethodGet, swaggerIndexPath, http.NoBody)
	if err != nil {
		return nil // unreachable: the method and path are constants
	}
	req.RequestURI = swaggerIndexPath // http-swagger routes on it
	page := &pageBuffer{header: make(http.Header)}
	ui.ServeHTTP(page, req)
	return page.body.Bytes()
}

// pageBuffer is an http.ResponseWriter that keeps the body.
type pageBuffer struct {
	header http.Header
	body   bytes.Buffer
}

func (p *pageBuffer) Header() http.Header         { return p.header }
func (p *pageBuffer) Write(b []byte) (int, error) { return p.body.Write(b) }
func (p *pageBuffer) WriteHeader(int)             {}
