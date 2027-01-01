package db

import (
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestRoborockCodeNames(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	const (
		address = "192.0.2.42"
		maker   = "Beijing Roborock Technology"
		family  = "Roborock Robot Vacuum"
		model   = "Roborock S8 Pro Ultra"
	)
	for _, tc := range []struct {
		code, vendor, label, reported string
		stale, suggested, chosen      bool
	}{
		{code: "a70", vendor: maker, label: model},
		{code: "A70.Example", vendor: "Roborock", label: model},
		{code: "a70", vendor: "Example Networks", label: family, suggested: true},
		{code: "a70", label: family, suggested: true},
		{code: "a70", vendor: maker, stale: true, label: family, suggested: true},
		{code: "z9876", vendor: maker, label: family},
		{code: "a7", vendor: maker, label: family},
		{code: "a700", vendor: maker, label: family},
		{code: "s5e", vendor: maker, label: "Roborock S5 Max"},
		{code: "sc05", vendor: maker, label: "Roborock Q7 TF+"},
		{code: "ss07", vendor: maker, label: "Roborock Q10"},
		{code: "m1s", vendor: maker, label: "Roborock 1S"},
		{code: "a40", vendor: maker, label: "Roborock Q7 / Q7+"},
		{code: "a75", vendor: maker, label: "Roborock Qrevo / P10"},
		{code: "a143", vendor: maker, label: "Roborock G20S Ultra / Saros R10 (China)"},
		{code: "sc99", vendor: maker, label: family},
		{code: "s5e"},
		{code: "a70-extra", vendor: maker},
		{code: "a70", vendor: maker, label: "Other Model", reported: "Other Model"},
		{code: "a70", vendor: maker, label: "Roborock S8", chosen: true},
	} {
		t.Run(tc.code+"/"+tc.vendor+"/"+tc.reported, func(t *testing.T) {
			h := &resolverHost{}
			h.Host.Address, h.Host.Period = address, 1
			e := &HostEvidence{}
			e.Type = "appliance"
			e.ReverseNames = []ObservedName{{Name: "roborock-vacuum-" + tc.code, ObservedAt: now}}
			if tc.vendor != "" {
				e.Adapter = AdapterSighting{Vendor: tc.vendor, ObservedAt: now}
			}
			if tc.stale {
				e.Adapter.ObservedAt = now.AddDate(0, -2, 0)
			}
			h.addName(e, rules.Devices)
			if tc.chosen {
				h.Decisions = []identity.OperatorDecision{{
					ID: "choice", Kind: productcatalog.Hardware, Scope: identity.HostScope(),
					Action: identity.ActionSelect, Target: identity.Target{ProductID: "roborock-s8"}, DecidedAt: now,
				}}
			}
			if tc.reported != "" {
				h.addReply(&probe.Observation{
					Source: mdnsDeviceSource, ObservedAt: now,
					Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")},
					Facts:  []capability.StoredFact{mdnsFact("mdns.device.model", tc.reported)},
				}, e.Adapter, rules)
			}
			got := resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
			if tc.label == "" {
				assert.Nil(t, got.Shown)
				return
			}
			require.NotNil(t, got.Shown)
			assert.Equal(t, tc.label, got.Shown.Label)
			if tc.suggested {
				assert.Equal(t, "suggested", got.Shown.State)
			} else {
				assert.NotEqual(t, "suggested", got.Shown.State)
			}
		})
	}
}
