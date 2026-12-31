package db

import (
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestPortCorroboratedDeviceName(t *testing.T) {
	const (
		address   = "192.0.2.42"
		watch     = "apple-watch"
		watchName = "Watch"
		phone     = "phone"
	)
	for _, tc := range []struct {
		label, name, mac, vendor, model, pin string
		port, oldPort, closed                bool
		product, role, os                    string
	}{
		{label: "watch", name: watchName, port: true, product: watch, role: "wearable", os: "apple-watchos"},
		{label: "randomized", name: "apple-watch-til-anna.example", port: true, mac: "02:00:5e:00:53:42",
			vendor: "Example Adapter", product: watch, role: "wearable", os: "apple-watchos"},
		{label: "iphone", name: "iPhone", port: true, product: "apple-iphone", role: phone, os: "apple-ios"},
		{label: "iphone token", name: "Åsas-iPhone", port: true, product: "apple-iphone",
			role: phone, os: "apple-ios"},
		{label: "ipad", name: "iPad", port: true, product: "apple-ipad", role: "tablet"},
		{label: "ipad token", name: "annas_iPad-2", port: true, product: "apple-ipad", role: "tablet"},
		{label: "name only", name: watchName},
		{label: "port only", port: true, role: phone},
		{label: "closed", name: watchName, port: true, closed: true},
		{label: "old period", name: watchName, port: true, oldPort: true},
		{label: "unknown adapter", name: watchName, port: true, mac: "00:00:5e:00:53:42",
			vendor: "Unknown", product: watch, role: "wearable", os: "apple-watchos"},
		{label: "Apple adapter", name: watchName, port: true, mac: "00:00:5e:00:53:42",
			vendor: "Apple, Inc.", product: watch, role: "wearable", os: "apple-watchos"},
		{label: "foreign adapter", name: watchName, port: true, mac: "00:00:5e:00:53:42",
			vendor: "Example Adapter", role: phone},
		{label: "galaxy", name: "galaxy-watch", port: true, role: phone},
		{label: "watch server", name: "watch-server", port: true, role: phone},
		{label: "embedded token", name: "annas-iphonecase", port: true, role: phone},
		{label: "Unicode prefix without separator", name: "øiphone", port: true, role: phone},
		{label: "reported model", name: watchName, port: true, model: "iPhone15,2",
			product: "apple-iphone-14-pro", role: phone, os: "apple-ios"},
		{label: "unmapped watch model", name: watchName, port: true, model: "Watch7,1", role: "wearable"},
		{label: "Apple TV", name: "iPhone", port: true, model: "AppleTV14,1",
			product: "apple-tv-4k-3", role: "tv_media", os: "apple-tvos"},
		{label: "user choice", name: watchName, port: true, pin: "apple-tv",
			product: "apple-tv", role: phone},
	} {
		t.Run(tc.label, func(t *testing.T) {
			rules := defaultRules(t)
			now := time.Now().UTC()
			id := uuid.New()
			h := &resolverHost{}
			h.Host.Address, h.Host.Period = address, 2
			e := &HostEvidence{}
			e.Address, e.Period = address, h.Host.Period
			e.Adapter = AdapterSighting{MAC: tc.mac, Vendor: tc.vendor, ObservedAt: now}
			if tc.name != "" {
				e.ReverseNames = []ObservedName{{Name: tc.name, ObservedAt: now}}
				e.Hostnames = []string{tc.name}
			}
			e.MDNSModel = tc.model
			if tc.model != "" {
				e.Replies = []probe.Observation{{
					Source: mdnsDeviceSource, ObservedAt: now,
					Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")},
					Facts:  []capability.StoredFact{mdnsFact("mdns.device.model", tc.model)},
				}}
			}
			if tc.port {
				e.Listeners = []Listener{{EvidenceEndpoint: EvidenceEndpoint{
					Address: address, Transport: ProtocolTCP, Port: 62078, Source: SourcePortScan, ObservedAt: now,
				}}}
				if tc.oldPort {
					e.Period--
				}
				if tc.closed {
					h.Ports = []identity.PortState{{
						Endpoint: identity.Endpoint{Address: address, Port: 62078, Transport: ProtocolTCP},
						Period:   h.Host.Period, ClosedAt: now,
					}}
				}
				e.OpenPorts = []devicetype.Port{{Number: 62078, Protocol: ProtocolTCP}}
			}
			if tc.pin != "" {
				h.Decisions = []identity.OperatorDecision{{
					ID: uuid.NewString(), Kind: productcatalog.Hardware, Scope: identity.HostScope(),
					Action: identity.ActionSelect, Target: identity.Target{ProductID: tc.pin}, DecidedAt: now,
				}}
			}
			require.NoError(t, (resolverHosts{id: h}).addEvidence(map[uuid.UUID]*HostEvidence{id: e}, rules, true))
			a := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo).Resolve(&h.ResolverInput, now)
			if tc.product == "" {
				assert.Nil(t, a.Identity.Hardware.ProductID)
			} else {
				require.NotNil(t, a.Identity.Hardware.ProductID)
				assert.Equal(t, tc.product, *a.Identity.Hardware.ProductID)
			}
			if tc.model == "Watch7,1" {
				assert.Equal(t, identity.AnswerReported, a.Identity.Hardware.State)
				require.NotNil(t, a.Identity.Hardware.Label)
				assert.Equal(t, tc.model, *a.Identity.Hardware.Label)
				require.NotNil(t, a.Established.Role)
				assert.Contains(t, a.Established.Role.Evidence, devicetype.Evidence{
					Source: devicetype.EvidenceMDNSModel, Detail: tc.model, Points: 90,
				})
			}
			if tc.role != "" {
				require.NotNil(t, a.Established.Role)
				assert.Equal(t, tc.role, string(a.Established.Role.Type))
			}
			if tc.os == "" {
				assert.Nil(t, a.Identity.OS.ProductID)
			} else {
				require.NotNil(t, a.Identity.OS.ProductID)
				assert.Equal(t, tc.os, *a.Identity.OS.ProductID)
			}
			switch tc.product {
			case watch, "apple-iphone", "apple-ipad":
				assert.Equal(t, "62078/tcp", a.Identity.Hardware.Evidence.OpenPort)
				assert.Equal(t, "dns.reverse", a.Identity.Hardware.Evidence.Source)
			}
			assert.Nil(t, a.Identity.OS.Version)
		})
	}
}

func TestPortNameDoesNotOverrideHardwareDecisionsOrScope(t *testing.T) {
	const watch = "apple-watch"
	for _, tc := range []struct {
		label, pin, form              string
		port, floating, both, service bool
		action                        identity.DecisionAction
		want                          devicetype.Type
	}{
		{label: "confirm watch", pin: watch, port: true, want: devicetype.Wearable},
		{label: "choose watch", pin: watch, want: devicetype.Wearable},
		{label: "choose iPhone model", pin: "apple-iphone-14-pro", want: devicetype.Phone},
		{label: "choose product with no configured type", pin: "apple-tv", port: true, want: devicetype.Phone},
		{label: "reject watch", pin: watch, port: true, action: identity.ActionReject, want: devicetype.Phone},
		{label: "two names", port: true, both: true},
		{label: "virtual", port: true, form: devicetype.Virtual},
		{label: "floating", port: true, floating: true},
		{label: "service without listener", service: true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			const ip, port = "192.0.2.42", 62078
			now := time.Now().UTC()
			id := uuid.New()
			h := &resolverHost{}
			h.Host.Address, h.Host.Period, h.Host.Floating = ip, 2, tc.floating
			e := &HostEvidence{}
			e.Address, e.Period = ip, h.Host.Period
			e.HardwareOverride = tc.form
			e.ReverseNames = []ObservedName{{Name: "Watch", ObservedAt: now}}
			if tc.both {
				e.ReverseNames = append(e.ReverseNames, ObservedName{Name: "iPhone", ObservedAt: now})
			}
			endpoint := identity.Endpoint{Address: ip, Transport: ProtocolTCP, Port: port}
			if tc.port {
				e.Listeners = []Listener{{EvidenceEndpoint: EvidenceEndpoint{
					Address: ip, Transport: ProtocolTCP, Port: port, Source: SourcePortScan, ObservedAt: now,
				}}}
				e.OpenPorts = []devicetype.Port{{Number: port, Protocol: ProtocolTCP}}
			} else if tc.service {
				h.add(&identity.Report{
					Endpoint: endpoint, Source: "banner-grab", Kind: productcatalog.Software, ObservedAt: now,
					Strength: identity.StrengthObserved, Target: identity.Target{ProductID: "nginx"},
				})
			}
			action := tc.action
			if tc.pin != "" {
				if action == "" {
					action = identity.ActionSelect
				}
				h.Decisions = []identity.OperatorDecision{{
					ID: uuid.NewString(), Kind: productcatalog.Hardware, Scope: identity.HostScope(),
					Action: action, Target: identity.Target{ProductID: tc.pin}, DecidedAt: now,
				}}
			}
			rules := defaultRules(t)
			require.NoError(t, (resolverHosts{id: h}).addEvidence(map[uuid.UUID]*HostEvidence{id: e}, rules, true))
			got := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo).Resolve(&h.ResolverInput, now)
			if action == identity.ActionSelect {
				require.NotNil(t, got.Identity.Hardware.ProductID)
				assert.Equal(t, tc.pin, *got.Identity.Hardware.ProductID)
			} else {
				assert.Nil(t, got.Identity.Hardware.ProductID)
			}
			if tc.want != "" {
				require.NotNil(t, got.Established.Role)
				assert.Equal(t, tc.want, got.Established.Role.Type)
			}
		})
	}
}

func TestPlayStationNameAndRemotePlayPort(t *testing.T) {
	const (
		address   = "192.0.2.42"
		port      = 9295
		ps4       = "PS4-Z9Q2T7.example"
		azureWave = "AzureWave Technology"
		mac       = "00:00:5e:00:53:42"
		sony      = "Sony Interactive Entertainment Inc."
	)
	for _, tc := range []struct {
		label, name, vendor, mac string
		open, closed, accepted   bool
		newerHint, equalHint     bool
	}{
		{label: "PS4 with module", name: ps4, vendor: azureWave, mac: mac, open: true, accepted: true},
		{label: "PS4 with Sony both rules", name: ps4, vendor: sony, mac: mac, open: true, accepted: true},
		{label: "PS4 both rules with port closed", name: ps4, vendor: sony, mac: mac, open: true, closed: true},
		{label: "PS4 newer name-only hint", name: ps4, vendor: sony, mac: mac,
			open: true, accepted: true, newerHint: true},
		{label: "PS4 same-time name-only hint", name: ps4, vendor: sony, mac: mac,
			open: true, accepted: true, equalHint: true},
		{label: "PS4 with unlisted maker", name: ps4, vendor: "Example Networks", mac: mac, open: true},
		{label: "PS4 without listener", name: ps4, vendor: azureWave, mac: mac},
		{label: "PS4 with closed port", name: ps4, vendor: azureWave, mac: mac, open: true, closed: true},
		{label: "non-default name", name: "ps4-backup-server", vendor: azureWave, mac: mac, open: true},
		{label: "port and maker without name", name: "lab-console", vendor: azureWave, mac: mac, open: true},
		{label: "PS5 with short suffix", name: "ps5-12", vendor: azureWave, mac: mac, open: true},
		{label: "PS5 with long suffix", name: "ps5-1234", vendor: azureWave, mac: mac, open: true},
		{label: "PS5 with AzureWave module", name: "ps5-307", vendor: "AzureWave Technologies (Shanghai) Inc.",
			mac: mac, open: true, accepted: true},
		{label: "PS5 with Hon Hai module", name: "ps5-428", vendor: "Hon Hai Precision Ind.",
			mac: mac, open: true, accepted: true},
		{label: "PS5 with Foxconn module", name: "ps5-428", vendor: "FOXCONN INTERCONNECT TECHNOLOGY",
			mac: mac, open: true, accepted: true},
		{label: "randomized MAC", name: ps4, vendor: "Example Networks", mac: "02:00:5e:00:53:42",
			open: true, accepted: true},
		{label: "missing MAC", name: ps4, vendor: "Example Networks", open: true, accepted: true},
		{label: "unknown maker", name: ps4, vendor: "Unknown", mac: mac, open: true, accepted: true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			rules := defaultRules(t)
			id, now := uuid.New(), time.Now().UTC()
			h := &resolverHost{}
			h.Host.Address, h.Host.Period = address, 2
			e := &HostEvidence{}
			e.Address, e.Period = address, h.Host.Period
			e.Adapter = AdapterSighting{Vendor: tc.vendor, MAC: tc.mac, ObservedAt: now}
			e.ReverseNames = []ObservedName{{Name: tc.name, ObservedAt: now}}
			e.Hostnames = []string{tc.name}
			if tc.newerHint || tc.equalHint {
				hint := ObservedName{Name: "ps4-livingroom", ObservedAt: now}
				if tc.newerHint {
					hint.ObservedAt = now.Add(time.Second)
				}
				e.ReverseNames = append(e.ReverseNames, hint)
			}
			if tc.open {
				e.Listeners = []Listener{{EvidenceEndpoint: EvidenceEndpoint{
					Address: address, Transport: ProtocolTCP, Port: port, Source: SourcePortScan, ObservedAt: now,
				}}}
				e.OpenPorts = []devicetype.Port{{Number: port, Protocol: ProtocolTCP}}
			}
			if tc.closed {
				h.Ports = []identity.PortState{{
					Endpoint: identity.Endpoint{Address: address, Transport: ProtocolTCP, Port: port},
					Period:   h.Host.Period, ClosedAt: now.Add(time.Second),
				}}
			}
			require.NoError(t, (resolverHosts{id: h}).addEvidence(map[uuid.UUID]*HostEvidence{id: e}, rules, true))
			at := now.Add(time.Minute)
			result := (&ResolverPage{At: at}).Resolver(rules.Catalog.ProductInfo).Resolve(&h.ResolverInput, at)
			if !tc.accepted {
				assert.Nil(t, result.Identity.Hardware.ProductID)
				if tc.vendor == sony {
					require.Len(t, result.Identity.Hardware.Suggestions, 1)
					assert.Equal(t, "sony-playstation", *result.Identity.Hardware.Suggestions[0].ProductID)
				}
				return
			}
			require.NotNil(t, result.Identity.Hardware.ProductID)
			assert.Equal(t, "sony-playstation", *result.Identity.Hardware.ProductID)
			require.NotNil(t, result.Identity.Hardware.Evidence)
			assert.Equal(t, "9295/tcp", result.Identity.Hardware.Evidence.OpenPort)
			assert.Equal(t, now, result.Identity.Hardware.Evidence.ObservedAt)
			require.NotNil(t, result.Established.Role)
			assert.Equal(t, devicetype.GameConsole, result.Established.Role.Type)
		})
	}
}
