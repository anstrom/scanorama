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
)

func TestAppleReportedModelCodes(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	for _, tc := range []struct {
		code, vendor, label, product, system string
	}{
		{"mAc14,2", "", "MacBook Air (M2, 2022)", "apple-macbook-air-m2-2022", "macOS 15.2"},
		{"Mac14,8", "Apple Inc.", "Mac Pro (2023)", "apple-mac-pro-2023", "macOS 15.2"},
		{"Mac99,1", "", "Apple Mac", "", "macOS 15.2"},
		{"Mac14,2", "Example Networks", "", "", ""},
		{"AudioAccessory5,1", "", "HomePod mini", "apple-homepod-mini", "HomePod Software 15.2"},
		{"audioaccessorysingle5,1", "", "HomePod mini", "apple-homepod-mini", "HomePod Software 15.2"},
		{"AudioAccessory99,1", "", "HomePod", "", ""},
	} {
		t.Run(tc.code+"/"+tc.vendor, func(t *testing.T) {
			const address = "192.0.2.42"
			h := &resolverHost{}
			h.Host.Address, h.Host.Period = address, 1
			h.form.MAC, h.form.MDNSModel = "02:00:5e:00:53:42", tc.code
			h.Form = &h.form
			o := probe.Observation{Source: mdnsDeviceSource, ObservedAt: now,
				Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")},
				Facts: []capability.StoredFact{mdnsFact("mdns.device.model", tc.code),
					mdnsFact("mdns.device.osvers", "15.2")}}
			h.addReply(&o, AdapterSighting{Vendor: tc.vendor}, rules)
			got := resolver.Resolve(&h.ResolverInput, now).Identity
			if tc.product == "" {
				assert.Nil(t, got.Hardware.ProductID)
			} else {
				assert.Equal(t, &tc.product, got.Hardware.ProductID)
			}
			if tc.label == "" {
				assert.Nil(t, got.Hardware.Shown)
			} else {
				require.NotNil(t, got.Hardware.Shown)
				assert.Equal(t, tc.label, got.Hardware.Shown.Label)
				if tc.product == "" {
					assert.Equal(t, identity.AnswerReported, got.Hardware.State)
					assert.Equal(t, &tc.code, got.Hardware.Label)
				}
			}
			if tc.system == "" {
				assert.Nil(t, got.OS.Shown)
			} else {
				require.NotNil(t, got.OS.Shown)
				assert.Equal(t, tc.system, got.OS.Shown.Label)
			}
		})
	}
}

func TestAppleServiceModelCodes(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	for _, service := range []string{"_airplay._tcp", "_raop._tcp", "_ipp._tcp"} {
		for _, vendor := range []string{"", "Apple", "Example Networks"} {
			for _, tc := range []struct{ code, label, id, system string }{
				{"Mac14,2", "MacBook Air (M2, 2022)", "apple-macbook-air-m2-2022", "macOS"},
				{"AudioAccessory5,1", "HomePod mini", "apple-homepod-mini", "HomePod Software"},
				{"Mac99,1", "Apple Mac", "", "macOS"},
				{"AudioAccessory99,1", "HomePod", "", ""},
			} {
				t.Run(service+"/"+vendor+"/"+tc.code, func(t *testing.T) {
					h := &resolverHost{}
					h.Host.Address, h.Host.Period = "192.0.2.42", 1
					addAppleService(h, rules, now, service, tc.code, vendor)
					got := resolver.Resolve(&h.ResolverInput, now).Identity
					if service == "_ipp._tcp" || vendor == "Example Networks" {
						assert.Nil(t, got.Hardware.Shown)
						assert.Nil(t, got.OS.Shown)
						return
					}
					if tc.id == "" {
						assert.Equal(t, identity.AnswerReported, got.Hardware.State)
						assert.Equal(t, &tc.code, got.Hardware.Label)
					} else {
						assert.Equal(t, &tc.id, got.Hardware.ProductID)
					}
					require.NotNil(t, got.Hardware.Shown)
					assert.Equal(t, tc.label, got.Hardware.Shown.Label)
					if tc.system == "" {
						assert.Nil(t, got.OS.Shown)
						return
					}
					require.NotNil(t, got.OS.Shown)
					wantSystem := tc.system
					if service == "_airplay._tcp" {
						wantSystem += " 15.2"
					}
					assert.Equal(t, wantSystem, got.OS.Shown.Label)
				})
			}
		}
	}
}

func addAppleService(h *resolverHost, rules ResolverRules, at time.Time, service, code, vendor string) {
	reply := mdnsReplies([]MDNSService{{Type: service, Port: 7000, Model: code, Version: "15.2"}})[0]
	h.addReply(&probe.Observation{Source: reply.Source, ObservedAt: at,
		Target: probe.Target{Endpoint: netip.MustParseAddrPort(h.Host.Address + ":0")}, Facts: reply.Facts,
	}, AdapterSighting{Vendor: vendor}, rules)
}
