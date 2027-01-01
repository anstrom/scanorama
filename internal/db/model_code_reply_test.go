package db

import (
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const modelCodeTestHints = `version: 1
devices:
  - device_id: acme
    brand: Acme
    model_hints: [acme-speaker]
`
const modelCodeTestTable = `version: 1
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

func TestMDNSModelCodeTable(t *testing.T) {
	rules := defaultRules(t)
	root := os.DirFS("../productcatalog/testdata/synthetic/catalog")
	devices, err := identity.LoadDeviceRecognitionFS([]byte(modelCodeTestHints), root, []byte(modelCodeTestTable))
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

func TestBundledModelCodeSupersedesLocalRefinement(t *testing.T) {
	const (
		address   = "192.0.2.42"
		privateID = "local-acme-z9"
	)
	products := map[string]identity.ProductInfo{
		"acme":         {Name: "Acme Devices", Kind: productcatalog.Hardware},
		"acme-speaker": {Name: "Acme SmartSpeaker", Kind: productcatalog.Hardware, Parent: "acme"},
		privateID:      {Name: "Acme Z9", Kind: productcatalog.Hardware, Parent: "acme", Model: true, Private: true},
	}
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(func(id string) (identity.ProductInfo, bool) {
		p, ok := products[id]
		return p, ok
	})
	for _, bundledProduct := range []string{"", "acme-speaker", "acme"} {
		h := &resolverHost{}
		h.Host.Address, h.Host.Period = address, 1
		h.RoleSignals = &devicetype.Signals{}
		rules := defaultRules(t)
		table := modelCodeTestTable
		if bundledProduct != "" {
			table += "        z9: " + bundledProduct + "\n"
		}
		root := os.DirFS("../productcatalog/testdata/synthetic/catalog")
		var err error
		rules.Devices, err = identity.LoadDeviceRecognitionFS([]byte(modelCodeTestHints), root, []byte(table))
		require.NoError(t, err)
		h.addReply(&probe.Observation{
			Source: mdnsDeviceSource, ObservedAt: now,
			Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")},
			Facts:  []capability.StoredFact{mdnsFact("mdns.device.model", "example-z9")},
		}, AdapterSighting{Vendor: "Acme", ObservedAt: now}, rules)
		bundled := resolver.Resolve(&h.ResolverInput, now)
		h.Reports = append(h.Reports, identity.Report{
			Kind: productcatalog.Hardware, Endpoint: identity.Endpoint{Address: address}, Period: 1,
			Source: mdnsDeviceSource, Service: "local-acme", ObservedAt: now,
			Target: identity.Target{ProductID: privateID}, Strength: identity.StrengthPrivate, LocalModelTable: true,
		})
		got := resolver.Resolve(&h.ResolverInput, now)
		assert.Equal(t, bundled.Established, got.Established)
		answer := got.Identity.Hardware
		if bundledProduct == "acme-speaker" {
			assert.Equal(t, &bundledProduct, answer.ProductID)
			assert.Empty(t, answer.Suggestions)
			continue
		}
		assert.Nil(t, answer.ProductID)
		assert.Equal(t, identity.AnswerReported, answer.State)
		require.Len(t, answer.Suggestions, 1)
		if bundledProduct == "" {
			bundledProduct = privateID
		}
		assert.Equal(t, &bundledProduct, answer.Suggestions[0].ProductID)
	}
}

func TestLocalTableRefinesUnknownAppleModelCode(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	const (
		address = "192.0.2.42"
		localID = "local-sample-mac"
		family  = "apple-mac"
	)
	resolver := (&ResolverPage{At: now}).Resolver(func(id string) (identity.ProductInfo, bool) {
		if id == localID {
			return identity.ProductInfo{
				Name: "Sample Mac", Kind: productcatalog.Hardware, Parent: family, Model: true, Private: true,
			}, true
		}
		return rules.Catalog.ProductInfo(id)
	})
	for _, tc := range []struct{ code, bundledID string }{
		{"Mac99,1", ""}, {"mAc14,2", "apple-macbook-air-m2-2022"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h := &resolverHost{}
			h.Host.Address, h.Host.Period = address, 1
			h.form.MAC, h.form.MDNSModel = "02:00:5e:00:53:42", tc.code
			h.Form = &h.form
			h.addReply(&probe.Observation{
				Source: mdnsDeviceSource, ObservedAt: now,
				Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")},
				Facts:  []capability.StoredFact{mdnsFact("mdns.device.model", tc.code)},
			}, AdapterSighting{}, rules)
			h.Reports = append(h.Reports, identity.Report{
				Kind: productcatalog.Hardware, Endpoint: identity.Endpoint{Address: address}, Period: 1,
				Source: mdnsDeviceSource, Service: "local-sample", ObservedAt: now,
				Target: identity.Target{ProductID: localID}, Strength: identity.StrengthPrivate, LocalModelTable: true,
			})
			answer := resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
			if tc.bundledID == "" {
				assert.Equal(t, identity.AnswerReported, answer.State)
				assert.Nil(t, answer.ProductID)
				require.Len(t, answer.Suggestions, 1)
				assert.Equal(t, new(localID), answer.Suggestions[0].ProductID)
				return
			}
			assert.Equal(t, &tc.bundledID, answer.ProductID)
			assert.Empty(t, answer.Suggestions)
		})
	}
}
