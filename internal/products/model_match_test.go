package products

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchModelName(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	for _, tc := range []struct{ label, product, model string }{
		{"USW-Flex-2", "ubiquiti", "USW-Flex"},
		{"Ubiquiti_USW_Flex.local.", "ubiquiti", "USW-Flex"},
		{"UDM-PRO.example", "ubiquiti", "UDM-Pro"},
		{"WiiM-Pro", "wiim-pro", "WiiM Pro"},
		{"Phantom108dB-ABC123.local", "devialet", "Phantom 108 dB"},
		{"Phantom-I-108dB", "devialet", "Phantom I 108 dB"},
		{"Phantxm108dB", "devialet", "Phantom 108 dB"},
		{"Phantom109dB", "", ""},
		{"Phantom-X-108dB", "", ""},
		{"Phantom", "", ""},
		{"USW-Flex-Office", "", ""},
		{"USW-FlexMini", "", ""},
		{"some.USW-Flex.local", "", ""},
		{"USW-Flax", "", ""},
		{"*.USW-Flex.local", "", ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			assert.Equal(t, ModelMatch{ProductID: tc.product, Model: tc.model}, catalog.MatchModelName(tc.label))
		})
	}
}

func TestModelNamesFollowCatalog(t *testing.T) {
	const acme = `schema_version: 1
kind: product
id: acme
name: Acme
manufacturer: Acme
models: [Box-One, Box-One-2, Reader-Plus, SmartSpeaker, Acme, "123"]
provenance: Synthetic
`
	const beta = `schema_version: 1
kind: product
id: beta
name: Beta
manufacturer: Beta
models: [ReaderPlus, SmartSpeeker]
provenance: Synthetic
`
	base, err := Load(map[string][]byte{"products/acme.yaml": []byte(acme)})
	require.NoError(t, err)
	catalog, err := base.WithDefinition("products/beta.yaml", []byte(beta))
	require.NoError(t, err)
	assert.Equal(t, ModelMatch{"acme", "Box-One-2"}, catalog.MatchModelName("box-one-2"))
	assert.Equal(t, ModelMatch{"acme", "Box-One-2"}, catalog.MatchModelName("box-one-2-3"))
	assert.Equal(t, ModelMatch{"acme", "Reader-Plus"}, base.MatchModelName("readerplus"))
	assert.Equal(t, ModelMatch{"beta", "ReaderPlus"}, catalog.MatchModelName("Beta-ReaderPlus"))
	assert.Empty(t, catalog.MatchModelName("readerplus"))
	assert.Empty(t, catalog.MatchModelName("SmartSpeoker"))
	assert.Empty(t, catalog.MatchModelName("acme"))
	assert.Empty(t, catalog.MatchModelName("123"))
}
