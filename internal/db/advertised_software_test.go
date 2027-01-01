package db

import (
	"database/sql"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestAdvertisedSoftware(t *testing.T) {
	rules := defaultRules(t)
	catalog := rules.Catalog
	at := time.Now().UTC()
	resolver := (&ResolverPage{At: at}).Resolver(catalog.ProductInfo)
	const address = "192.0.2.42"
	const port = 12345
	listener := Listener{EvidenceEndpoint: EvidenceEndpoint{
		Address: address, Transport: "tcp", Port: port, ObservedAt: at,
	}}
	resolve := func(t *testing.T, service, version string, listeners ...Listener) []identity.SoftwareAnswer {
		t.Helper()
		facts := mdnsReplies([]MDNSService{{Type: service, Port: port, Version: version}})[0].Facts
		e := &HostEvidence{}
		e.Listeners = listeners
		e.Replies = []probe.Observation{{
			Source: mdnsServiceSource, ObservedAt: at, Facts: facts,
			Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")},
		}}
		h := &resolverHost{}
		h.Host.Address = address
		h.addAdvertisedSoftware(e, catalog)
		for i := range e.Replies {
			h.addReply(&e.Replies[i], AdapterSighting{}, rules)
		}
		got := resolver.Resolve(&h.ResolverInput, at).Identity
		require.Nil(t, got.OS.Shown)
		return got.Software
	}
	for _, tc := range []struct{ service, similar, product, version string }{
		{"_home-assistant._tcp", "_home-assistant-api._tcp", "home-assistant", "2025.3.1"},
		{"_esphomelib._tcp", "_esphome._tcp", "esphome", "2025.3.1"},
		{"_xbmc-jsonrpc-h._tcp", "_jsonrpc-h._tcp", "kodi", ""},
		{"_heos-audio._tcp", "_heos._tcp", "heos", "4.123.456"},
		{"_homey._tcp", "_homey-api._tcp", "homey", "14.2.3"},
	} {
		t.Run(tc.product, func(t *testing.T) {
			got := resolve(t, tc.service, tc.version, listener)
			require.Len(t, got, 1)
			require.Equal(t, identity.AnswerAccepted, got[0].State)
			require.Equal(t, tc.product, *got[0].ProductID)
			if tc.version == "" {
				require.Nil(t, got[0].Version)
			} else {
				require.Equal(t, new(tc.version), got[0].Version)
			}
			require.Equal(t, mdnsServiceSource, got[0].Evidence.Source)
			require.Empty(t, resolve(t, tc.similar, tc.version, listener))
			require.Empty(t, resolve(t, tc.service, tc.version))
			wrong := listener
			wrong.Port++
			require.Empty(t, resolve(t, tc.service, tc.version, wrong))
			wrong = listener
			wrong.Transport = "udp"
			require.Empty(t, resolve(t, tc.service, tc.version, wrong))
			wrong = listener
			wrong.Address = "192.0.2.43"
			require.Empty(t, resolve(t, tc.service, tc.version, wrong))
			wrong = listener
			wrong.ObservedAt = at.Add(time.Hour)
			wrong.ClosedAt = sql.NullTime{Time: at, Valid: true}
			require.Empty(t, resolve(t, tc.service, tc.version, wrong), "reopened since the announcement")
			scanned := listener
			scanned.ObservedAt = at.Add(time.Hour)
			require.Len(t, resolve(t, tc.service, tc.version, scanned), 1, "only scanned again")
			scanned.ClosedAt = sql.NullTime{Time: at.Add(-time.Second), Valid: true}
			require.Len(t, resolve(t, tc.service, tc.version, scanned), 1, "closed before the announcement")
		})
	}
}

func TestHomeySoftwareOnNAS(t *testing.T) {
	rules := defaultRules(t)
	at := time.Now().UTC()
	resolver := (&ResolverPage{At: at}).Resolver(rules.Catalog.ProductInfo)
	const address = "192.0.2.42"
	const service, version, port = "_homey._tcp", "14.2.3", 12345
	h := &resolverHost{}
	h.Host.Address, h.Host.DeviceType = address, devicetype.NAS
	h.RoleSignals = &devicetype.Signals{MDNSServices: []string{"_adisk._tcp", "_afpovertcp._tcp", "_smb._tcp"}}
	h.add(&identity.Report{
		Kind: productcatalog.Hardware, Target: identity.Target{ProductID: "synology-ds923-plus"},
		Endpoint: identity.Endpoint{Address: address}, Source: "example.device",
		Strength: identity.StrengthDevice, ObservedAt: at,
	})
	h.addSystem(&EvidenceEndpoint{Source: "snmp", Address: address, ObservedAt: at},
		identity.Target{ProductID: "synology-dsm"}, identity.Release{Version: "7.2.1"}, "")
	baseline := resolver.Resolve(&h.ResolverInput, at)
	require.Equal(t, new("synology-ds923-plus"), baseline.Identity.Hardware.ProductID)
	require.Equal(t, new("synology-dsm"), baseline.Identity.OS.ProductID)
	require.Equal(t, devicetype.NAS, baseline.Established.Role.Type)

	replies := mdnsReplies([]MDNSService{{Type: service, Version: version, Port: port}})
	ad := probe.Observation{Source: mdnsServiceSource, ObservedAt: at, Facts: replies[0].Facts,
		Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")}}
	h.RoleSignals.MDNSServices = append(h.RoleSignals.MDNSServices, service)
	h.addReply(&ad, AdapterSighting{}, rules)
	evidence := &HostEvidence{Replies: []probe.Observation{ad}}
	evidence.Listeners = []Listener{{EvidenceEndpoint: EvidenceEndpoint{
		Address: address, Transport: "tcp", Port: port, ObservedAt: at,
	}}}
	h.addAdvertisedSoftware(evidence, rules.Catalog)

	got := resolver.Resolve(&h.ResolverInput, at)
	require.Equal(t, baseline.Identity.Hardware, got.Identity.Hardware)
	require.Equal(t, baseline.Identity.OS, got.Identity.OS)
	require.Equal(t, devicetype.NAS, got.Established.Role.Type)
	require.Len(t, got.Identity.Software, 1)
	require.Equal(t, new("homey"), got.Identity.Software[0].ProductID)
	require.Equal(t, new(version), got.Identity.Software[0].Version)
}
