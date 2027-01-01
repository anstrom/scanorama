package db

import (
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestMDNSModelCodeTable(t *testing.T) {
	const hints = `version: 1
devices:
  - device_id: acme
    brand: Acme
    model_hints: [acme-speaker]
`
	const table = `version: 1
model_codes:
  - input: mdns.device
    table:
      id: acme-models
      source: https://example.com/models
      license: Apache-2.0
      pattern: '^example-(?P<code>[a-z][0-9]+)$'
      adapter_brand: Acme
      fallback: acme
      codes:
        v2: acme-speaker
`
	rules := defaultRules(t)
	root := os.DirFS("../productcatalog/testdata/synthetic/catalog")
	devices, err := identity.LoadDeviceRecognitionFS([]byte(hints), root, []byte(table))
	require.NoError(t, err)
	rules.Devices = devices
	products := map[string]identity.ProductInfo{
		"acme":         {Name: "Acme Devices", Kind: productcatalog.Hardware},
		"acme-speaker": {Name: "Acme SmartSpeaker", Kind: productcatalog.Hardware, Parent: "acme"},
	}
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(func(id string) (identity.ProductInfo, bool) {
		product, ok := products[id]
		return product, ok
	})
	const (
		address = "192.0.2.42"
		known   = "example-V2"
	)
	for _, tc := range []struct {
		model, vendor, product, suggestion string
		stale                              bool
	}{
		{model: known, vendor: "Acme", product: "acme-speaker"},
		{model: known, vendor: "Example Networks"},
		{model: known},
		{model: known, vendor: "Acme", stale: true},
		{model: "example-v20", vendor: "Acme", suggestion: "acme"},
		{model: "example-v2-extra", vendor: "Acme"},
	} {
		t.Run(tc.model+"/"+tc.vendor, func(t *testing.T) {
			h := &resolverHost{}
			h.Host.Address, h.Host.Period = address, 1
			o := probe.Observation{Source: mdnsDeviceSource, ObservedAt: now,
				Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")},
				Facts:  []capability.StoredFact{mdnsFact("mdns.device.model", tc.model)}}
			adapter := AdapterSighting{Vendor: tc.vendor, ObservedAt: now}
			if tc.stale {
				adapter.ObservedAt = now.AddDate(0, -2, 0)
			}
			h.addReply(&o, adapter, rules)
			answer := resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
			if tc.product != "" {
				assert.Equal(t, identity.AnswerAccepted, answer.State)
				assert.Equal(t, &tc.product, answer.ProductID)
				require.NotNil(t, answer.Evidence)
				assert.Equal(t, &now, answer.Evidence.AdapterObservedAt)
				return
			}
			assert.Equal(t, identity.AnswerReported, answer.State)
			assert.Equal(t, &tc.model, answer.Label)
			assert.Nil(t, answer.ProductID)
			if tc.suggestion != "" {
				require.Len(t, answer.Suggestions, 1)
				assert.Equal(t, &tc.suggestion, answer.Suggestions[0].ProductID)
			} else {
				assert.Empty(t, answer.Suggestions)
			}
		})
	}
}
