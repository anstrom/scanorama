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

func TestLocalMDNSDryRun(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t, testNetwork("net-1", "office", "192.168.1.0/24", true))
	api.exclusions = []string{"192.168.1.4/32"}
	var out bytes.Buffer
	opts := localOpts(newFakeSweep(), discoverOptions{NetworkName: "office", DryRun: true})
	opts.Browse = func(_ context.Context, cidr string, skip func(net.IP) bool) ([]dnssd.Service, error) {
		require.Equal(t, "192.168.1.0/24", cidr)
		require.True(t, skip(net.ParseIP("192.168.1.4")))
		return []dnssd.Service{{Address: netip.MustParseAddr("192.168.1.5"), Type: "_ipp._tcp",
			Port: 631, Model: "Printer"}}, nil
	}
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))
	require.Contains(t, out.String(), "Printer")
	require.Contains(t, out.String(), "Inventory unchanged")
	require.NotContains(t, api.calls, "GET /scans/import/snapshot")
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

func TestLocalMDNSUpload(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t, testNetwork("net-1", "office", "192.168.1.0/24", true))
	opts := localOpts(newFakeSweep(), discoverOptions{NetworkName: "office"})
	var browsedAt time.Time
	opts.Browse = func(_ context.Context, cidr string, _ func(net.IP) bool) ([]dnssd.Service, error) {
		browsedAt = time.Now()
		require.Equal(t, "192.168.1.0/24", cidr)
		require.Equal(t, "GET /scans/import/snapshot", api.calls[len(api.calls)-1])
		return []dnssd.Service{
			{Address: netip.MustParseAddr("192.168.1.5"), Type: "_airplay._tcp", Port: 7000, Model: "Receiver"},
			{Address: netip.MustParseAddr("192.168.1.5"), Type: "_googlecast._tcp", Port: 8009, Model: "Receiver Plus"},
			{Address: netip.MustParseAddr("192.168.1.8"), Type: "_ipp._tcp", Port: 631},
			{Address: netip.MustParseAddr("192.168.1.8"), Type: "_lab._udp"},
		}, nil
	}
	var out bytes.Buffer
	started := time.Now()
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))
	body := api.bodies["POST /discovery/mdns"]
	require.Equal(t, "192.168.1.0/24", body["network"])
	require.Equal(t, "12:15:13", body["snapshot"])
	at, err := time.Parse(time.RFC3339Nano, body["observed_at"].(string))
	require.NoError(t, err)
	require.WithinRange(t, at, started, browsedAt)
	require.Equal(t, time.UTC, at.Location())
	require.Equal(t, []any{
		map[string]any{"address": "192.168.1.5", "type": "_airplay._tcp", "port": float64(7000), "model": "Receiver"},
		map[string]any{"address": "192.168.1.5", "type": "_googlecast._tcp", "port": float64(8009),
			"model": "Receiver Plus"},
		map[string]any{"address": "192.168.1.8", "type": "_ipp._tcp", "port": float64(631)},
		map[string]any{"address": "192.168.1.8", "type": "_lab._udp", "port": float64(0)},
	}, body["services"])
	require.Contains(t, out.String(), "Unrecognized")
	require.Contains(t, out.String(), "Server catalog differs")
	require.Contains(t, out.String(), "Unknown endpoints: 1  Already known listings: 1")
	require.Contains(t, out.String(), "Hosts: 2  Service endpoints: 3  Unrecognized types: 1")
	require.Contains(t, out.String(), "mDNS import complete. Hosts saved 1, skipped 1")
	require.NotContains(t, api.calls, "POST /discovery/import")
}

func TestLocalMDNSNoUpload(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	var out bytes.Buffer
	opts := localOpts(newFakeSweep(), discoverOptions{CIDR: "192.168.1.0/24", DryRun: true})
	require.ErrorContains(t, discoverRun(client, &out, &out, opts, time.Millisecond), "--dry-run requires")
	require.Empty(t, api.calls)
	opts.DryRun = false
	calls := 0
	opts.Browse = func(context.Context, string, func(net.IP) bool) ([]dnssd.Service, error) {
		calls++
		return nil, nil
	}
	api.fail["GET /scans/import/snapshot"] = http.StatusForbidden
	require.ErrorContains(t, discoverRun(client, &out, &out, opts, time.Millisecond), "snapshot")
	require.Zero(t, calls)
	delete(api.fail, "GET /scans/import/snapshot")
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))
	require.Equal(t, 1, calls)
	require.NotContains(t, api.calls, "POST /discovery/mdns")
}

func TestLocalMDNSUploadFailure(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	var out bytes.Buffer
	opts := localOpts(newFakeSweep(), discoverOptions{CIDR: "192.168.1.0/24"})
	opts.Browse = func(context.Context, string, func(net.IP) bool) ([]dnssd.Service, error) {
		return []dnssd.Service{{Address: netip.MustParseAddr("192.168.1.8"), Type: "_ipp._tcp", Port: 631}}, nil
	}
	api.fail["POST /discovery/mdns"] = http.StatusForbidden
	require.ErrorContains(t, discoverRun(client, &out, &out, opts, time.Millisecond), "upload mDNS")
	delete(api.fail, "POST /discovery/mdns")
	require.ErrorContains(t, discoverRun(client, &out, &out, opts, time.Millisecond), "inconsistent mDNS host counts")
	require.NotContains(t, out.String(), "mDNS import complete")
}
