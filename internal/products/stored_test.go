package products

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCertificateNames(t *testing.T) {
	signals := Signals{}
	signals.AddCertificateNames(nil, []string{
		"*.linkplay", "linkplay.example", "WiiMPro.local", "192.0.2.3", "URI:linkplay",
		"admin@linkplay", " WiiMPro ", "WiiM Pro", "WiiMPro..",
	})
	require.Empty(t, signals)

	signals.AddCertificateNames(nil, []string{"private.example", "WIIM-PRO."})
	require.Equal(t, Signals{tlsProduct: {"wiim-pro"}}, signals)
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	require.Equal(t, "wiim-pro", catalog.Evaluate(signals).ProductID)

	cn := "Linkplay"
	signals.AddCertificateNames(&cn, []string{"WiiMPro"})
	require.Equal(t, Signals{tlsProduct: {"wiim-pro", "linkplay"}}, signals)
}

func TestStoredIdentity(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	signals := Signals{}
	for _, cn := range []string{"WiiM Pro", "WIIMPRO", " wiim-pro "} {
		signals.AddCertificateCN(&cn)
		signals.AddHTTPHeaders([]byte(`{"Server":"Linkplay/1.2.3","Other":"private"}`))
	}
	assert.Equal(t, Signals{tlsProduct: {"wiim-pro"}, httpServer: {"linkplay"}}, signals)
	result := catalog.Evaluate(signals)
	assert.Equal(t, "wiim-pro", result.ProductID)
	require.Len(t, result.ProductCandidates, 1)
	assert.Len(t, result.ProductCandidates[0].Evidence, 1)
	assert.Equal(t, []string{"linkplay"}, matchIDs(result.PlatformMatches))

	signals.AddHTTPHeaders([]byte(`{"Server":"WiiMPro/2"}`))
	assert.Equal(t, "wiim-pro", catalog.Evaluate(Signals{httpServer: signals[httpServer]}).ProductID)
	signals["os_text"] = []string{"Synology DiskStation"}
	conflict := catalog.Evaluate(signals)
	assert.True(t, conflict.Ambiguous)
	assert.Empty(t, conflict.ProductID)
}

func TestMissingAndUntrustedIdentity(t *testing.T) {
	signals := Signals{}
	signals.AddCertificateCN(nil)
	signals.AddHTTPHeaders(nil)
	for _, raw := range []string{"", " ", "WiiM Pro Plus", "WiiMPro.example", "Linkplay/1",
		"WiiMPro\x00", "WiiMPro\n", "ESP-IDF", strings.Repeat(" ", maxIdentityBytes) + "WiiMPro"} {
		signals.AddCertificateCN(&raw)
	}
	for _, headers := range []string{
		"null", "{", "{}", `{"Server":null}`, `{"Server":["Linkplay"]}`, `{"X-Powered-By":"Linkplay"}`,
		`{"Server":"Linkplay/1 private"}`, `{"Server":"WiiMPro\r\n"}`, `{"Server":"ESP-IDF/secret"}`,
		`{"Server":"WiiMPro/1"}` + strings.Repeat(" ", maxHeaderBytes),
		`{"Server":"WiiMPro/` + strings.Repeat("1", maxIdentityBytes) + `"}`,
	} {
		signals.AddHTTPHeaders([]byte(headers))
	}
	assert.Empty(t, signals)

	// Even callers bypassing the adapters cannot expose private values via broad rules.
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	candidate, err := catalog.WithDefinition(proposalPath, productProposal(`
  - {signal: tls_product, operator: regex, pattern: '.+', strength: strong}
  - {signal: http_server, operator: regex, pattern: '.+', strength: strong}
`))
	require.NoError(t, err)
	result := candidate.Evaluate(Signals{tlsProduct: {"private.example", "Linkplay"},
		httpServer: {"ESP-IDF/1.2", "private"}})
	assert.Empty(t, result.ProductID)
	require.Len(t, result.ProductCandidates, 1)
	evidence := result.ProductCandidates[0].Evidence
	require.Len(t, evidence, 2)
	assert.Equal(t, "esp-idf", evidence[0].Value)
	assert.Equal(t, "linkplay", evidence[1].Value)
	assert.True(t, evidence[0].Shared && evidence[1].Shared)
}

func TestOtherProductOnSharedStack(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	candidate, err := catalog.WithDefinition(proposalPath, productProposal(
		"  - {signal: http_title, operator: exact, pattern: Synthetic Lamp, strength: strong}\n"))
	require.NoError(t, err)
	signals := Signals{}
	signals.AddHTTPHeaders([]byte(`{"Server":"ESP-IDF/5.0"}`))
	stack := candidate.Evaluate(signals)
	assert.Empty(t, stack.ProductCandidates)
	assert.Equal(t, []string{"esp-idf"}, matchIDs(stack.PlatformMatches))
	signals["http_title"] = []string{"Synthetic Lamp"}
	lamp := candidate.Evaluate(signals)
	assert.Equal(t, "synthetic-product", lamp.ProductID)
	assert.Equal(t, stack.PlatformMatches, lamp.PlatformMatches)
}

func TestMatchesStoredToken(t *testing.T) {
	for _, test := range []struct {
		signal   string
		operator Operator
		pattern  string
		want     bool
	}{
		{tlsProduct, OperatorExact, "wiim-pro", true},
		{tlsProduct, OperatorExact, "esp-idf", false},
		{tlsProduct, OperatorExact, "WiiM Pro", false},
		{tlsProduct, OperatorPrefix, "link", true},
		{tlsProduct, OperatorPrefix, "gateway-", false},
		{tlsProduct, OperatorContains, "iim", true},
		{tlsProduct, OperatorContains, ".local", false},
		{tlsProduct, OperatorRegex, "^(linkplay|other)$", true},
		{tlsProduct, OperatorRegex, `^[0-9]{4}-[0-9]{4}-[0-9]{4}\.local$`, false},
		{httpServer, OperatorExact, "esp-idf", true},
		{httpServer, OperatorExact, "nginx", false},
		{httpServer, OperatorPrefix, "esp", true},
		{httpServer, OperatorPrefix, "nginx", false},
		{httpServer, OperatorContains, "play", true},
		{httpServer, OperatorContains, "httpd", false},
		{httpServer, OperatorRegex, "(?i)ESP-IDF", true},
		{httpServer, OperatorRegex, "^nginx", false},
		{"hostname", OperatorExact, "nginx", true},
	} {
		rule := Rule{Signal: test.signal, Operator: test.operator, Pattern: test.pattern}
		assert.Equal(t, test.want, matchesStoredToken(rule), "%s %s %q", test.signal, test.operator, test.pattern)
	}
}
