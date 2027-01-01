//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestNmapServiceDetailsSurviveRetention(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.86"
	id := p.host(ip)
	p.exec("UPDATE hosts SET device_type='server', device_type_source='manual' WHERE id=$1", id)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-48 * time.Hour)
	const version = "90.4.1"
	requireHeld(t)(NewPortScanRepository(p.db).CreateBatch(p.ctx, id, ip, p.read(at), []*PortScan{{
		JobID: p.job("completed", 48, ""), Port: 23, Protocol: ProtocolTCP, State: PortStateOpen,
		ServiceName: new("http"), ServiceMethod: "probed", ServiceProduct: new("nginx"),
		ServiceOS: "Ubuntu Linux", ServiceCPEs: []string{"cpe:/a:igor_sysoev:nginx:" + version},
	}}))
	storeCurrentService(t, p.retentionFixture, id, ip, time.Now(), PortStateOpen, "unknown", "table")
	check := func() {
		t.Helper()
		got := p.resolve(id).Identity
		require.Equal(t, new("Ubuntu"), got.OS.Label)
		require.NotNil(t, got.OS.Evidence)
		assert.Equal(t, sourceNmapService, got.OS.Evidence.Source)
		assert.Equal(t, at, got.OS.Evidence.ObservedAt)
		require.Len(t, got.Software, 1)
		assert.Equal(t, new(version), got.Software[0].Version)
		assert.Equal(t, at, got.Software[0].Evidence.ObservedAt)
	}
	check()
	purged, _, err := p.repo.PurgeHost(p.ctx, id, RetentionLimits{MaxAgeDays: 1})
	require.NoError(t, err)
	require.Equal(t, 1, purged)
	check()

	storeCurrentService(t, p.retentionFixture, id, ip, time.Now(), PortStateClosed, "", "")
	assert.Nil(t, p.resolve(id).Identity.OS.Label)
}

func TestNmapServiceCPEReportsDistributionRelease(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.88"
	id := p.host(ip)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute)
	requireHeld(t)(NewPortScanRepository(p.db).CreateBatch(p.ctx, id, ip, p.read(at), []*PortScan{{
		JobID: p.job("completed", 0, ""), Port: 25, Protocol: ProtocolTCP, State: PortStateOpen,
		ServiceName: new("smtp"), ServiceMethod: "probed",
		ServiceCPEs: []string{"cpe:/o:debian:debian_linux:15", "cpe:/o:linux:linux_kernel:90.1"},
	}}))
	os := p.resolve(id).Identity.OS
	require.Equal(t, new("Debian"), os.Label)
	assert.Equal(t, new("15"), os.Version)
	require.NotNil(t, os.Evidence)
	assert.Equal(t, sourceNmapService, os.Evidence.Source)
	assert.Equal(t, at, os.Evidence.ObservedAt)

	requireHeld(t)(NewPortScanRepository(p.db).CreateBatch(p.ctx, id, ip, p.read(at.Add(time.Second)), []*PortScan{{
		JobID: p.job("completed", 0, ""), Port: 25, Protocol: ProtocolTCP, State: PortStateOpen,
		ServiceName: new("smtp"), ServiceMethod: "probed", ServiceOS: "Debian 16",
		ServiceCPEs: []string{"cpe:/o:debian:debian_linux"},
	}}))
	assert.Equal(t, new("16"), p.resolve(id).Identity.OS.Version)
}

func TestNmapServiceOSCountsOneSSHStatement(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.87"
	id := p.host(ip)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute)
	storeSSHPackage(p, id, ip, at, debianSSHGreeting)
	requireHeld(t)(NewPortScanRepository(p.db).CreateBatch(p.ctx, id, ip, p.read(at.Add(time.Second)), []*PortScan{{
		JobID: p.job("completed", 0, ""), Port: 22, Protocol: ProtocolTCP, State: PortStateOpen,
		ServiceName: new("ssh"), ServiceMethod: "probed", ServiceProduct: new("OpenSSH"), ServiceVersion: new("90.1p2"),
		ServiceOS:   "Debian GNU/Linux",
		ServiceCPEs: []string{"cpe:/o:debian:debian_linux:15", "cpe:/a:openbsd:openssh:88"},
	}}))
	rules := defaultRules(t)
	page, err := NewIdentityRepository(p.db).ResolverInputs(p.ctx, []uuid.UUID{id}, time.Now(), rules)
	require.NoError(t, err)
	reports := page.Hosts[id].Reports
	var listeners []identity.Report
	for _, report := range reports {
		if report.Kind == productcatalog.OS && report.ListenerOS {
			listeners = append(listeners, report)
		}
		if report.Kind == productcatalog.Software {
			assert.NotEqual(t, "88", report.Release.Version)
		}
	}
	require.Len(t, listeners, 1)
	assert.Equal(t, "ssh-banner", listeners[0].Source)
	assert.Equal(t, "15", listeners[0].Release.Version)
}

func TestNmapServiceOSKeepsTheReleaseOfAnotherPort(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.90"
	id := p.host(ip)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	store := func(at time.Time, system string) {
		t.Helper()
		requireHeld(t)(NewPortScanRepository(p.db).CreateBatch(p.ctx, id, ip, p.read(at), []*PortScan{{
			JobID: p.job("completed", 0, ""), Port: 80, Protocol: ProtocolTCP, State: PortStateOpen,
			ServiceName: new("http"), ServiceMethod: "probed", ServiceProduct: new("nginx"), ServiceOS: system,
		}}))
	}
	storeSSHPackage(p, id, ip, at, debianSSHGreeting)
	release := p.resolve(id).Identity.OS.Version
	require.NotNil(t, release)

	store(at.Add(time.Second), "Debian")
	os := p.resolve(id).Identity.OS
	require.Equal(t, release, os.Version, "a later statement without a release says less, not something else")
	require.Equal(t, "ssh-banner", os.Evidence.Source)

	store(at.Add(2*time.Second), "Debian 16")
	require.Equal(t, new("16"), p.resolve(id).Identity.OS.Version, "a later release still wins")
}

func TestWrongNmapProductsAreReadAsServiceOnly(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.89"
	id := p.host(ip)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-48 * time.Hour)
	const emc = "EMC Navisphere CIM Object Manager httpd"
	const tomtom = "TomTom httpd"
	job := p.job("completed", 48, "")
	requireHeld(t)(NewPortScanRepository(p.db).CreateBatch(p.ctx, id, ip, p.read(at), []*PortScan{
		{JobID: job, Port: 80, Protocol: ProtocolTCP, State: PortStateOpen, ServiceName: new("http"),
			ServiceMethod: "probed", ServiceProduct: new(emc), ServiceVersion: new("1.0"),
			ServiceOS: "Ubuntu Linux", ServiceCPEs: []string{"cpe:/o:debian:debian_linux:15"}},
		{JobID: job, Port: 81, Protocol: ProtocolTCP, State: PortStateOpen, ServiceName: new("http"),
			ServiceMethod: "probed", ServiceProduct: new(tomtom), ServiceVersion: new("2.0")},
		{JobID: job, Port: 82, Protocol: ProtocolTCP, State: PortStateOpen, ServiceName: new("http"),
			ServiceMethod: "probed", ServiceProduct: new(tomtom + " extended"), ServiceVersion: new("3.0")},
	}))
	check := func() {
		t.Helper()
		groups, _, err := NewServiceInventoryRepository(p.db).ListServices(p.ctx, &ServiceListFilters{}, 0, 10)
		require.NoError(t, err)
		keys := make([]string, 0, len(groups))
		for i := range groups {
			keys = append(keys, groupKey(&groups[i]))
		}
		assert.ElementsMatch(t, []string{"http||", "http|TomTom httpd extended|3.0"}, keys)
		h := p.input(id, defaultRules(t))
		assert.Empty(t, h.Reports)

		hosts := NewHostRepository(p.db)
		host, err := hosts.GetHost(p.ctx, id)
		require.NoError(t, err)
		require.Len(t, host.Ports, 3)
		assert.Equal(t, "http", host.Ports[0].Service)
		facts, err := hosts.ProbeEvidence(p.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		assert.Empty(t, facts[id].ServiceNames[probe.Endpoint{Protocol: ProtocolTCP, Port: 80}])
		assert.Empty(t, facts[id].ServiceNames[probe.Endpoint{Protocol: ProtocolTCP, Port: 81}])
		assert.Equal(t, []string{tomtom + " extended"},
			facts[id].ServiceNames[probe.Endpoint{Protocol: ProtocolTCP, Port: 82}])
	}
	check()
	history, err := NewIdentityRepository(p.db).Host(p.ctx, id, nil)
	require.NoError(t, err)
	require.Len(t, history.History, 3)
	for _, observation := range history.History {
		if observation.Subject.Port != 82 {
			assert.Empty(t, observation.Evidence)
		}
	}
	banner := plainBanner(id, 80, "http")
	banner.Version, banner.Read = new("nginx/1.27"), p.read(at.Add(time.Minute))
	requireHeld(t)(NewBannerRepository(p.db).UpsertPortBanner(p.ctx, ip, banner))
	groups, _, err := NewServiceInventoryRepository(p.db).ListServices(p.ctx, &ServiceListFilters{
		ServiceScope: ServiceScope{Port: 80},
	}, 0, 10)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, "http|nginx|1.27", groupKey(&groups[0]))
	p.exec("DELETE FROM port_banners WHERE host_id=$1", id)
	purged, _, err := p.repo.PurgeHost(p.ctx, id, RetentionLimits{MaxAgeDays: 1})
	require.NoError(t, err)
	require.Equal(t, 1, purged)
	check()
}
