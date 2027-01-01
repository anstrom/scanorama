//go:build integration

package scanning

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/media"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

func receiverServer(
	t *testing.T, plugin probe.Plugin, fixture string, status int,
) (assigned probe.Plugin, calls *atomic.Int32) {
	t.Helper()
	var data []byte
	if fixture != "" {
		var err error
		data, err = os.ReadFile("../enrichment/plugins/media/testdata/" + fixture)
		require.NoError(t, err)
	}
	calls = new(atomic.Int32)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, plugin.HTTP.Path, r.URL.RequestURI())
		calls.Add(1)
		if status == http.StatusForbidden {
			w.Header().Set("Server", "AirTunes/1.2")
		}
		w.WriteHeader(status)
		_, _ = w.Write(data)
	}))
	t.Cleanup(server.Close)
	if plugin.HTTP.TLS {
		server.StartTLS()
	} else {
		server.Start()
	}
	assigned = plugin
	assigned.HTTP.Port = netip.MustParseAddrPort(server.Listener.Addr().String()).Port()
	return assigned, calls
}

func TestReceiverInformationWithoutMDNS(t *testing.T) {
	dbase := setupTestDB(t)
	ctx := t.Context()
	hostRepo := db.NewHostRepository(dbase)
	repo := db.NewIdentityRepository(dbase)
	const addr = "127.0.0.1"
	h, err := hostRepo.CreateHost(ctx, db.CreateHostInput{IPAddress: addr, Status: db.HostStatusUp})
	require.NoError(t, err)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	cast, castCalls := receiverServer(t, media.Cast(), "cast.json", http.StatusOK)
	air, airCalls := receiverServer(t, media.AirPlay(), "airplay.bplist", http.StatusOK)
	engine, err := probe.New(probe.Limits{Concurrency: 1, AttemptsPerHost: 2,
		ProbeTimeout: time.Second, HostTimeout: 5 * time.Second}, repo, cast, air)
	require.NoError(t, err)
	host := probe.Host{
		ID: h.ID, Address: netip.MustParseAddr(addr), CanProbe: hostRepo.CanProbeHost,
		PortState: func(probe.Endpoint) probe.State { return probe.Open },
		Evidence: probe.Evidence{
			Ports:        []probe.Endpoint{{Protocol: "tcp", Port: 8008}, {Protocol: "tcp", Port: 8009}},
			ServiceNames: map[probe.Endpoint][]string{{Protocol: "tcp", Port: 7000}: {"AirTunes/1.2"}},
		},
	}
	ids := []uuid.UUID{h.ID}
	require.Equal(t, ids, engine.Run(ctx, []probe.Host{host}, nil))
	assert.EqualValues(t, 1, castCalls.Load())
	assert.EqualValues(t, 1, airCalls.Load())
	current, err := repo.CurrentPluginObservations(ctx, ids)
	require.NoError(t, err)
	require.Len(t, current[h.ID], 2)
	for _, o := range current[h.ID] {
		assert.Len(t, o.Facts, 4)
		for _, fact := range o.Facts {
			assert.NotContains(t, fact.Value, "example-private")
			assert.NotContains(t, fact.Value, "02:00:5e")
		}
	}
	list, err := hostRepo.ListHostIdentities(ctx, ids)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Example Listening Room", list[0].DeviceReportedName.Name)
	assert.Nil(t, list[0].MDNSName)
	currentHost, err := hostRepo.GetHost(ctx, h.ID)
	require.NoError(t, err)
	assert.Nil(t, currentHost.MACAddress)
	page, err := repo.ResolverInputs(ctx, ids, time.Now(), db.ResolverRules{Catalog: catalog, Devices: devices})
	require.NoError(t, err)
	got := page.Resolver(catalog.ProductInfo).Resolve(page.Hosts[h.ID], page.At).Identity
	require.Equal(t, new("wiim-pro-plus"), got.Hardware.ProductID)
	require.NotNil(t, got.Hardware.Evidence)
	assert.Equal(t, capability.AirPlayInfo, got.Hardware.Evidence.Source)
	assert.Equal(t, new("1.2.3456"), got.OS.Version)
	require.NotNil(t, got.OS.Evidence)
	assert.Equal(t, capability.AirPlayInfo, got.OS.Evidence.Source)
	assert.Nil(t, got.OS.Family)
	facts, err := hostRepo.ProbeEvidence(ctx, ids)
	require.NoError(t, err)
	host.Evidence.ReplyAge = facts[h.ID].ReplyAge
	assert.Empty(t, engine.Run(ctx, []probe.Host{host}, nil))
	assert.EqualValues(t, 1, castCalls.Load())
	assert.EqualValues(t, 1, airCalls.Load())
}

func TestAirPlayRefusalDoesNotSupplyEvidence(t *testing.T) {
	dbase := setupTestDB(t)
	ctx := t.Context()
	hostRepo := db.NewHostRepository(dbase)
	repo := db.NewIdentityRepository(dbase)
	const addr = "127.0.0.1"
	h, err := hostRepo.CreateHost(ctx, db.CreateHostInput{IPAddress: addr, Status: db.HostStatusUp})
	require.NoError(t, err)
	plugin, calls := receiverServer(t, media.AirPlay(), "", http.StatusNotFound)
	engine, err := probe.New(probe.Limits{Concurrency: 1, AttemptsPerHost: 1,
		ProbeTimeout: time.Second, HostTimeout: 2 * time.Second}, repo, plugin)
	require.NoError(t, err)
	var checks []string
	host := probe.Host{
		ID: h.ID, Address: netip.MustParseAddr(addr), CanProbe: hostRepo.CanProbeHost,
		PortState: func(probe.Endpoint) probe.State { return probe.Open },
		Evidence: probe.Evidence{
			ServiceNames: map[probe.Endpoint][]string{{Protocol: "tcp", Port: 7000}: {"AirTunes/1.2"}},
		},
		Report: func(outcome string) { checks = append(checks, outcome) },
	}
	assert.Empty(t, engine.Run(ctx, []probe.Host{host}, nil))
	assert.Equal(t, []string{"asked"}, checks)
	ids := []uuid.UUID{h.ID}
	current, err := repo.CurrentPluginObservations(ctx, ids)
	require.NoError(t, err)
	assert.Empty(t, current[h.ID])
	facts, err := hostRepo.ProbeEvidence(ctx, ids)
	require.NoError(t, err)
	assert.Contains(t, facts[h.ID].DeclinedAge, capability.AirPlayInfo)
	assert.Empty(t, facts[h.ID].ReplyAge)
	host.Evidence.DeclinedAge = facts[h.ID].DeclinedAge
	host.Evidence.IgnoreReplyWait = true
	host.Evidence.Services = []string{"_googlecast._tcp"}
	host.Evidence.State = probe.Open
	cast := media.Cast()
	assert.True(t, cast.Matches(host.Evidence), "the AirPlay refusal only defers AirPlay")
	assert.Empty(t, engine.Run(ctx, []probe.Host{host}, nil))
	assert.EqualValues(t, 1, calls.Load())
}

func TestAirPlayTimeoutAllowsNextRunToStoreReply(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	hostRepo := db.NewHostRepository(database)
	repo := db.NewIdentityRepository(database)
	const addr = "127.0.0.1"
	h, err := hostRepo.CreateHost(ctx, db.CreateHostInput{IPAddress: addr, Status: db.HostStatusUp})
	require.NoError(t, err)
	data, err := os.ReadFile("../enrichment/plugins/media/testdata/airplay.bplist")
	require.NoError(t, err)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()
	plugin := media.AirPlay()
	plugin.HTTP.Port = netip.MustParseAddrPort(server.Listener.Addr().String()).Port()
	engine, err := probe.New(probe.Limits{Concurrency: 1, AttemptsPerHost: 1,
		ProbeTimeout: 250 * time.Millisecond, HostTimeout: 2 * time.Second}, repo, plugin)
	require.NoError(t, err)
	host := probe.Host{
		ID: h.ID, Address: netip.MustParseAddr(addr), CanProbe: hostRepo.CanProbeHost,
		PortState: func(probe.Endpoint) probe.State { return probe.Open },
		Evidence:  probe.Evidence{Services: []string{"_airplay._tcp"}},
	}
	ids := []uuid.UUID{h.ID}
	require.Empty(t, engine.Run(ctx, []probe.Host{host}, nil))
	facts, err := hostRepo.ProbeEvidence(ctx, ids)
	require.NoError(t, err)
	assert.Empty(t, facts[h.ID].DeclinedAge)
	assert.Empty(t, facts[h.ID].ReplyAge)

	host.Evidence.DeclinedAge = facts[h.ID].DeclinedAge
	require.Equal(t, ids, engine.Run(ctx, []probe.Host{host}, nil))
	assert.EqualValues(t, 2, calls.Load())
	current, err := repo.CurrentPluginObservations(ctx, ids)
	require.NoError(t, err)
	require.Len(t, current[h.ID], 1)
	assert.Equal(t, capability.AirPlayInfo, current[h.ID][0].Source)
	assert.NotEmpty(t, current[h.ID][0].Facts)
}

func TestHueInformationFromStoredPageTitle(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	hostRepo := db.NewHostRepository(database)
	repo := db.NewIdentityRepository(database)
	const address = "127.0.0.1"
	h, err := hostRepo.CreateHost(ctx, db.CreateHostInput{IPAddress: address, Status: db.HostStatusUp})
	require.NoError(t, err)
	banners := db.NewBannerRepository(database)
	read, err := banners.BeginRead(ctx)
	require.NoError(t, err)
	saved, err := banners.UpsertPortBanner(ctx, address, &db.PortBanner{
		HostID: h.ID, Port: 80, Protocol: "tcp", Read: read, HTTPTitle: new("hue personal wireless lighting"),
	})
	require.NoError(t, err)
	require.True(t, saved)

	p, calls := receiverServer(t, media.Hue(), "hue.json", http.StatusOK)
	limits := probe.Limits{Concurrency: 1, AttemptsPerHost: 2, ProbeTimeout: time.Second, HostTimeout: 2 * time.Second}
	engine, err := probe.New(limits, repo, p)
	require.NoError(t, err)
	cfg := &ScanConfig{Targets: []string{address}, Probes: engine}
	local := Host{Address: address, Status: db.HostStatusUp,
		Ports: []Port{{Number: p.HTTP.Port, Protocol: "tcp", State: portStateOpen}}}
	run := func() []uuid.UUID { return runPluginEnrichment(ctx, database, cfg, []*db.Host{h}, []Host{local}) }
	ids := []uuid.UUID{h.ID}
	require.Equal(t, ids, run())
	current, err := repo.CurrentPluginObservations(ctx, ids)
	require.NoError(t, err)
	require.Len(t, current[h.ID], 1)
	require.Len(t, current[h.ID][0].Facts, 3)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	page, err := repo.ResolverInputs(ctx, ids, time.Now(), db.ResolverRules{Catalog: catalog, Devices: devices})
	require.NoError(t, err)
	got := page.Resolver(catalog.ProductInfo).Resolve(page.Hosts[h.ID], page.At).Identity
	require.Equal(t, new("signify-hue-bridge-v2"), got.Hardware.ProductID)
	require.NotNil(t, got.Hardware.Evidence)
	assert.Equal(t, capability.HueInfo, got.Hardware.Evidence.Source)
	assert.Equal(t, new("Firmware"), got.OS.Label)
	assert.Equal(t, new("1978827000"), got.OS.Version)
	assert.Nil(t, got.OS.ProductID)
	assert.Nil(t, got.OS.Family)
	assert.Empty(t, run())
	assert.EqualValues(t, 1, calls.Load())

	p, calls = receiverServer(t, media.Hue(), "", http.StatusNotFound)
	cfg.Probes, err = probe.New(limits, repo, p)
	require.NoError(t, err)
	local.Ports[0].Number = p.HTTP.Port
	cfg.smartRunPlugin, cfg.ScanID = p.ID, new(uuid.New())
	assert.Empty(t, run())
	facts, err := hostRepo.ProbeEvidence(ctx, ids)
	require.NoError(t, err)
	assert.Contains(t, facts[h.ID].DeclinedAge, p.ID)
	assert.Empty(t, run(), "even a Smart Scan leaves the endpoint quiet after a 404")
	assert.EqualValues(t, 1, calls.Load())
}
