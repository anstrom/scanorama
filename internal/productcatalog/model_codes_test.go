package productcatalog

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelCodeTableExample(t *testing.T) {
	products := map[string]*Product{
		"acme": {ID: "acme", Kind: Hardware, Vendor: "Acme"},
		"acme-speaker": {ID: "acme-speaker", Kind: Hardware, Vendor: "Acme", Model: "S1",
			Relations: Relations{Parent: "acme"}},
	}
	for _, tc := range []struct{ name, pattern, want string }{
		{"fixed text", `^unit-(?P<code>[a-z][0-9]+)$`, "unit-a70"},
		{"text after the code", `^unit-(?P<code>[a-z][0-9]+)\.v1$`, "unit-a70.v1"},
		{"only the code", `^(?P<code>[a-z][0-9]+)$`, "a70"},
		{"choice", `^(?:unit|device)-(?P<code>[a-z][0-9]+)$`, ""},
		{"optional text", `^(?:unit-)?(?P<code>[a-z][0-9]+)$`, ""},
		{"variable suffix", `^unit-(?P<code>[a-z][0-9]+)-[0-9a-f]{6}$`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := ModelCodeTable{ID: "acme", Pattern: tc.pattern, Fallback: "acme", AdapterBrand: "Acme",
				Source: "https://example.com/models", License: "MIT", Codes: map[string]string{"a70": "acme-speaker"}}
			assert.Empty(t, table.Example("a70"), "a table must be compiled first")
			require.NoError(t, table.Compile(products))
			assert.Equal(t, tc.want, table.Example("a70"))
			assert.Empty(t, table.Example("no-code"), "an example must match the table")
			if tc.want != "" {
				assert.Equal(t, "acme-speaker", table.Lookup(tc.want))
			}
		})
	}
}
