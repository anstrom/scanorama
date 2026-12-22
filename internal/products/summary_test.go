package products

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSummarySignalsAndCapabilities(t *testing.T) {
	catalog, err := Load(map[string][]byte{"products/example.yaml": []byte(`schema_version: 1
kind: product
id: example
name: Example
manufacturer: Example
provenance: Synthetic
rules:
  - {signal: http_title, operator: exact, pattern: A, strength: strong}
  - {signal: http_title, operator: exact, pattern: B, strength: strong}
`)})
	require.NoError(t, err)
	row := catalog.Summary().Products[0]
	require.Equal(t, []string{"http_title"}, row.Signals)
	require.Equal(t, []string{"http.title"}, row.Capabilities)
	require.Equal(t, []string{}, row.Aliases)
}
