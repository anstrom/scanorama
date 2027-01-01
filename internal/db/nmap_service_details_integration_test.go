//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
