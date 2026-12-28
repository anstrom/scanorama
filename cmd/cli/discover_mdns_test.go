package cli

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/enrichment/dnssd"
)

func TestLocalMDNSNetwork(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t, testNetwork("net-1", "office", "192.168.1.0/24", true))
	api.exclusions = []string{"192.168.1.4/32"}
	var out bytes.Buffer
	opts := localOpts(newFakeSweep(), discoverOptions{NetworkName: "office"})
	opts.Browse = func(_ context.Context, cidr string, skip func(net.IP) bool) ([]dnssd.Service, error) {
		require.Equal(t, "192.168.1.0/24", cidr)
		require.True(t, skip(net.ParseIP("192.168.1.4")))
		return []dnssd.Service{{Address: netip.MustParseAddr("192.168.1.5"), Type: "_ipp._tcp",
			Port: 631, Model: "Printer"}}, nil
	}
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))
	require.Contains(t, out.String(), "Printer")
	require.Contains(t, out.String(), "Inventory unchanged")
	for _, call := range api.calls {
		require.Contains(t, call, "GET ")
	}
}

func TestLocalMDNSRefusals(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t, testNetwork("net-1", "office", "192.168.1.0/24", false))
	api.fail["GET /exclusions/applicable"] = http.StatusInternalServerError
	for _, o := range []discoverOptions{
		{NetworkName: "office"}, {CIDR: "192.168.1.0/24"}, {AllNetworks: true}, {Add: true}, {MethodSet: true},
	} {
		opts := localOpts(newFakeSweep(), o)
		opts.Browse = func(context.Context, string, func(net.IP) bool) ([]dnssd.Service, error) {
			t.Fatal("must not send multicast")
			return nil, nil
		}
		var out bytes.Buffer
		require.Error(t, discoverRun(client, &out, &out, opts, time.Millisecond))
	}
}
