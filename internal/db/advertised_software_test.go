package db

import (
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

func TestAdvertisedSoftware(t *testing.T) {
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	at := time.Now().UTC()
	resolver := (&ResolverPage{At: at}).Resolver(catalog.ProductInfo)
	const address = "192.0.2.42"
	const port = 12345
	listener := Listener{EvidenceEndpoint: EvidenceEndpoint{
		Address: address, Transport: "tcp", Port: port, ObservedAt: at,
	}}
	resolve := func(service string, listeners ...Listener) []identity.SoftwareAnswer {
		facts := mdnsReplies([]MDNSService{{Type: service, Port: port, Version: "2025.3.1"}})[0].Facts
		e := &HostEvidence{}
		e.Listeners = listeners
		e.Replies = []probe.Observation{{
			Source: mdnsServiceSource, ObservedAt: at, Facts: facts,
			Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")},
		}}
		h := &resolverHost{}
		h.Host.Address = address
		h.addAdvertisedSoftware(e, catalog)
		return resolver.Resolve(&h.ResolverInput, at).Identity.Software
	}
	for _, tc := range []struct{ service, similar, product string }{
		{"_home-assistant._tcp", "_home-assistant-api._tcp", "home-assistant"},
		{"_esphomelib._tcp", "_esphome._tcp", "esphome"},
		{"_xbmc-jsonrpc-h._tcp", "_jsonrpc-h._tcp", "kodi"},
	} {
		t.Run(tc.product, func(t *testing.T) {
			got := resolve(tc.service, listener)
			require.Len(t, got, 1)
			require.Equal(t, identity.AnswerAccepted, got[0].State)
			require.Equal(t, tc.product, *got[0].ProductID)
			if tc.product == "kodi" {
				require.Nil(t, got[0].Version)
			} else {
				require.Equal(t, "2025.3.1", *got[0].Version)
			}
			require.Equal(t, mdnsServiceSource, got[0].Evidence.Source)
			require.Empty(t, resolve(tc.similar, listener))
			require.Empty(t, resolve(tc.service))
			wrong := listener
			wrong.Port++
			require.Empty(t, resolve(tc.service, wrong))
			wrong = listener
			wrong.Transport = "udp"
			require.Empty(t, resolve(tc.service, wrong))
			wrong = listener
			wrong.Address = "192.0.2.43"
			require.Empty(t, resolve(tc.service, wrong))
			wrong = listener
			wrong.ObservedAt = at.Add(time.Second)
			require.Empty(t, resolve(tc.service, wrong))
		})
	}
}
