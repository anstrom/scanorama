//go:build integration

package db

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCurrentServiceSurvivesAnInconclusiveScan(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	at := time.Now().UTC().Truncate(time.Microsecond)
	repo := NewPortScanRepository(f.db)
	hosts := NewHostRepository(f.db)
	runs := NewSmartRunRepository(f.db)
	services := NewServiceInventoryRepository(f.db)

	for i, reply := range []string{"tcpwrapped", "unknown", "telnet"} {
		t.Run(reply, func(t *testing.T) {
			ip := []string{"192.0.2.21", "192.0.2.22", "192.0.2.23"}[i]
			host := f.host(ip)
			saved := func(when time.Time, state, name string, product, version *string) uuid.UUID {
				t.Helper()
				job := f.job("completed", 0, "")
				_, err := repo.CreateBatch(f.ctx, host, ip, f.read(when), []*PortScan{{
					JobID: job, Port: 23, Protocol: ProtocolTCP, State: state,
					ServiceName: &name, ServiceProduct: product, ServiceVersion: version,
				}})
				require.NoError(t, err)
				return job
			}
			product, version := "OpenSSH", "9.8"
			saved(at.Add(-time.Hour), "open", "ssh", &product, &version)
			latestJob := saved(at, "open", reply, nil, nil)
			got, err := hosts.GetHost(f.ctx, host)
			require.NoError(t, err)
			require.Len(t, got.Ports, 1)
			assert.Equal(t, "ssh", got.Ports[0].Service)
			assert.Equal(t, at, got.Ports[0].LastSeen.UTC())
			confirmed, err := runs.ConfirmedServices(f.ctx, host)
			require.NoError(t, err)
			require.Len(t, confirmed, 1)
			assert.Equal(t, got.Ports[0].Service, confirmed[0].Service)
			groups, _, err := services.ListServices(f.ctx, &ServiceListFilters{
				ServiceScope: ServiceScope{Port: 23}, Search: product,
			}, 0, 10)
			require.NoError(t, err)
			require.Len(t, groups, 1)
			assert.Equal(t, "ssh|OpenSSH|9.8", groupKey(&groups[0]))
			_, total, err := hosts.ListHosts(f.ctx, &HostFilters{
				Expr: &FilterExpr{Field: "service", Cmp: "contains", Value: "ssh"},
			}, 0, 10)
			require.NoError(t, err)
			assert.EqualValues(t, i+1, total)
			_, total, err = hosts.ListHosts(f.ctx, &HostFilters{
				Expr: &FilterExpr{Field: "service", Cmp: "is", Value: reply},
			}, 0, 10)
			require.NoError(t, err)
			assert.Zero(t, total)
			checkCurrentServiceReaders(t, f, host, at.Add(-time.Hour))
			var raw string
			require.NoError(t, f.db.GetContext(f.ctx, &raw,
				"SELECT service_name FROM port_scans WHERE job_id = $1", latestJob))
			assert.Equal(t, reply, raw)
		})
	}
}

func checkCurrentServiceReaders(t *testing.T, f *retentionFixture, host uuid.UUID, recognizedAt time.Time) {
	t.Helper()
	repo := NewHostRepository(f.db)
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	row := &Host{ID: host}
	require.NoError(t, v.AddressServices(ctx, []*Host{row}, true))
	require.Len(t, row.Ports, 1)
	assert.Equal(t, "ssh", row.Ports[0].Service)
	details, err := repo.HostCoverageDetails(ctx, []uuid.UUID{host})
	require.NoError(t, err)
	require.Len(t, details, 1)
	assert.Equal(t, 1, details[0].IdentifiedPorts)
	evidence, err := repo.HostEvidence(ctx, []uuid.UUID{host}, time.Now())
	require.NoError(t, err)
	require.Len(t, evidence[host].OpenPorts, 1)
	assert.Equal(t, "ssh", evidence[host].OpenPorts[0].Service)
	reports := f.input(host, defaultRules(t)).Reports
	require.Len(t, reports, 1)
	assert.Equal(t, recognizedAt, reports[0].ObservedAt.UTC())
}

func TestCurrentServiceReplacementAndClosure(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	const ip = "192.0.2.30"
	host := f.host(ip)
	// A legacy NULL protocol and a named TCP scan refer to the same listener.
	f.exec(`INSERT INTO port_scans
		(job_id,host_id,port,state,service_name,service_product,service_version,scanned_at,origin)
		SELECT $1,id,23,'open','ssh','OpenSSH','9.8',$2,
			ROW(ip_address,mac_address,$2::timestamptz,address_period(ip_address))::evidence_origin
		FROM hosts WHERE id=$3`, f.job("completed", 3, ""), at.Add(-2*time.Hour), host)
	storeCurrentService(t, f, host, ip, at, PortStateOpen, "telnet", "table")

	hosts := NewHostRepository(f.db)
	got, err := hosts.GetHost(f.ctx, host)
	require.NoError(t, err)
	require.Len(t, got.Ports, 1)
	assert.Equal(t, "ssh", got.Ports[0].Service)
	assert.Equal(t, at, got.Ports[0].LastSeen.UTC())
	reports := f.input(host, defaultRules(t)).Reports
	require.Len(t, reports, 1)
	assert.Equal(t, at.Add(-2*time.Hour), reports[0].ObservedAt.UTC())

	storeCurrentService(t, f, host, ip, at.Add(time.Minute), PortStateOpen, "smtp", "probed")
	got, err = hosts.GetHost(f.ctx, host)
	require.NoError(t, err)
	require.Len(t, got.Ports, 1)
	assert.Equal(t, "smtp", got.Ports[0].Service)
	assert.Empty(t, f.input(host, defaultRules(t)).Reports)
	groups, _, err := NewServiceInventoryRepository(f.db).ListServices(f.ctx,
		&ServiceListFilters{ServiceScope: ServiceScope{Port: 23}}, 0, 10)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, "smtp||", groupKey(&groups[0]))

	storeCurrentService(t, f, host, ip, at.Add(2*time.Minute), "closed", "", "")
	storeCurrentService(t, f, host, ip, at.Add(3*time.Minute), PortStateOpen, "telnet", "table")
	got, err = hosts.GetHost(f.ctx, host)
	require.NoError(t, err)
	require.Len(t, got.Ports, 1)
	assert.Equal(t, PortStateOpen, got.Ports[0].State)
	assert.Empty(t, got.Ports[0].Service)
	confirmed, err := NewSmartRunRepository(f.db).ConfirmedServices(f.ctx, host)
	require.NoError(t, err)
	assert.Empty(t, confirmed)
	groups, _, err = NewServiceInventoryRepository(f.db).ListServices(f.ctx,
		&ServiceListFilters{ServiceScope: ServiceScope{Port: 23}}, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, groups)
}

func storeCurrentService(t *testing.T, f *retentionFixture, host uuid.UUID, ip string,
	at time.Time, state, service, method string,
) {
	t.Helper()
	_, err := NewPortScanRepository(f.db).CreateBatch(f.ctx, host, ip, f.read(at), []*PortScan{{
		JobID: f.job("completed", int(time.Since(at).Hours()), ""), Port: 23, Protocol: ProtocolTCP, State: state,
		ServiceName: &service, ServiceMethod: method,
	}})
	require.NoError(t, err)
}

func TestCurrentServiceRetentionAndAddressOwnership(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	const ip = "192.0.2.31"
	host := f.host(ip)
	storeCurrentService(t, f, host, ip, at.Add(-48*time.Hour), PortStateOpen, "ssh", "probed")
	storeCurrentService(t, f, host, ip, at, PortStateOpen, "unknown", "table")
	purged, _, err := f.repo.PurgeHost(f.ctx, host, RetentionLimits{MaxAgeDays: 1})
	require.NoError(t, err)
	require.Equal(t, 1, purged)
	confirmed, err := NewSmartRunRepository(f.db).ConfirmedServices(f.ctx, host)
	require.NoError(t, err)
	require.Len(t, confirmed, 1)
	assert.Equal(t, "ssh", confirmed[0].Service)
	assert.Equal(t, at.Add(-48*time.Hour), confirmed[0].LastSeen.UTC())

	f.reclaim(host)
	storeCurrentService(t, f, host, ip, time.Now(), PortStateOpen, "unknown", "table")
	confirmed, err = NewSmartRunRepository(f.db).ConfirmedServices(f.ctx, host)
	require.NoError(t, err)
	assert.Empty(t, confirmed)
}

func TestCurrentServiceReportKeepsFieldsFromOneReply(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.32"
	host := f.host(ip)
	at := time.Now().UTC().Add(-time.Hour)
	storeCurrentService(t, f, host, ip, at.Add(-time.Hour), PortStateOpen, "http", "table")
	f.grabProduct(host, ip, at, PortBanner{Port: 23,
		HTTPResponseHeaders: JSONB(`{"Server":"nginx/1.20"}`)})
	storeCurrentService(t, f, host, ip, at.Add(time.Minute), PortStateOpen, "smtp", "probed")

	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	groups, _, err := NewServiceInventoryRepository(f.db).ListServices(
		v.Context(f.ctx), &ServiceListFilters{ServiceScope: ServiceScope{Port: 23}}, 0, 10)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, "smtp||", groupKey(&groups[0]))
}

func TestCurrentServicePrefersTheReplyWithProductDetails(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	for _, tc := range []struct {
		name, bannerService, bannerVersion, trailingService, wantGroup string
		scanName, scanProduct, scanVersion, trailingVersion            string
		bannerWins, compatibleBanner                                   bool
	}{
		{name: "plain http", bannerService: "http", wantGroup: "http|NGINX|1.24.0"},
		{name: "plain https", bannerService: "https", wantGroup: "https|NGINX|1.24.0"},
		{name: "another product", bannerService: "http", bannerVersion: "Apache httpd/2.4.58",
			trailingService: "http", wantGroup: "http|Apache HTTP Server|2.4.58", bannerWins: true},
		{name: "newer version", bannerService: "http", bannerVersion: "nginx/1.26.3",
			trailingService: "http", wantGroup: "http|NGINX|1.26.3", bannerWins: true},
		{name: "scan version without a product", bannerService: "http", trailingService: "http",
			trailingVersion: "2.0", wantGroup: "http|NGINX|1.24.0"},
		{name: "older version", bannerService: "http", bannerVersion: "nginx/1.18.0",
			wantGroup: "http|NGINX|1.18.0", bannerWins: true},
		{name: "distribution suffix", scanName: "ssh", scanProduct: "OpenSSH", scanVersion: "9.9p1",
			bannerService: "ssh", bannerVersion: "OpenSSH_9.9p1 Ubuntu 3ubuntu3.2", wantGroup: "ssh|OpenSSH|9.9p1",
			compatibleBanner: true},
		{name: "scan has the distribution suffix", scanName: "ssh", scanProduct: "OpenSSH",
			scanVersion: "9.9p1 Ubuntu 3ubuntu3.2", bannerService: "ssh", bannerVersion: "OpenSSH_9.9p1",
			wantGroup: "ssh|OpenSSH|9.9p1 Ubuntu 3ubuntu3.2", compatibleBanner: true},
		{name: "bare version with distribution suffix", scanName: "ssh", scanProduct: "OpenSSH", scanVersion: "9.9p1",
			bannerService: "ssh", bannerVersion: "9.9p1 Ubuntu 3ubuntu3.2", wantGroup: "ssh|OpenSSH|9.9p1"},
		{name: "ssh replaced by smtp", scanName: "ssh", scanProduct: "OpenSSH", scanVersion: "9.9p1",
			bannerService: "smtp", bannerVersion: "Postfix 3.9", trailingService: "smtp",
			wantGroup: "smtp|Postfix|3.9", bannerWins: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := *f
			fixture.t = t
			const ip = "192.0.2.40"
			host := fixture.host(ip)
			t.Cleanup(func() { fixture.exec("DELETE FROM hosts WHERE id=$1", host) })
			scanName, scanProduct, scanVersion := tc.scanName, tc.scanProduct, tc.scanVersion
			if scanName == "" {
				scanName, scanProduct, scanVersion = "http", "nginx", "1.24.0"
			}
			fixture.exec(`INSERT INTO port_scans
				(job_id,host_id,port,protocol,state,service_name,service_method,service_tls,service_product,
				 service_version,scanned_at,origin)
				SELECT $1,id,23,'tcp','open',$4,'probed',false,$5,$6,$2,
					ROW(ip_address,mac_address,$2::timestamptz,address_period(ip_address))::evidence_origin
				FROM hosts WHERE id=$3`, fixture.job("completed", 2, ""), at, host, scanName, scanProduct, scanVersion)

			bannerAt := at.Add(time.Minute)
			banner := plainBanner(host, 23, tc.bannerService)
			banner.Version, banner.Read = strPtr(tc.bannerVersion), fixture.read(bannerAt)
			requireHeld(t)(NewBannerRepository(fixture.db).UpsertPortBanner(fixture.ctx, ip, banner))
			if tc.trailingService != "" {
				storeCurrentService(t, &fixture, host, ip, bannerAt.Add(time.Minute),
					PortStateOpen, tc.trailingService, "probed")
				if tc.trailingVersion != "" {
					fixture.exec(`UPDATE port_scans SET service_version=$2
						WHERE host_id=$1 AND service_product IS NULL`, host, tc.trailingVersion)
				}
			}

			wantAt := at
			if tc.bannerWins {
				wantAt = bannerAt
			}
			assertCurrentServiceProduct(t, &fixture, host, tc.wantGroup, wantAt, tc.bannerWins, tc.compatibleBanner)
		})
	}
}

func assertCurrentServiceProduct(
	t *testing.T, f *retentionFixture, host uuid.UUID, group string, at time.Time, bannerWins, compatibleBanner bool,
) {
	t.Helper()
	name, details, _ := strings.Cut(group, "|")
	product, version, _ := strings.Cut(details, "|")
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	serviceRepo := NewServiceInventoryRepository(f.db)

	groups, _, err := serviceRepo.ListServices(ctx, &ServiceListFilters{ServiceScope: ServiceScope{Port: 23}}, 0, 10)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, group, groupKey(&groups[0]))
	require.NotNil(t, groups[0].LastSeen)
	assert.Equal(t, at, groups[0].LastSeen.UTC())

	got, err := NewHostRepository(f.db).GetHost(ctx, host)
	require.NoError(t, err)
	require.Len(t, got.Ports, 1)
	assert.Equal(t, name, got.Ports[0].Service)
	identities, err := v.Identities(ctx, []uuid.UUID{host})
	require.NoError(t, err)
	reports := f.input(host, defaultRules(t)).Reports
	if name == "smtp" {
		// Postfix has no bundled product entry and the earlier OpenSSH report no longer applies.
		assert.Empty(t, identities[host].Software)
		assert.Empty(t, reports)
		return
	}
	require.Len(t, identities[host].Software, 1)
	answer := identities[host].Software[0]
	require.NotNil(t, answer.Shown)
	require.NotNil(t, answer.Evidence)
	assert.Equal(t, product, answer.Shown.Label)
	if compatibleBanner {
		// A compatible product-bearing banner remains independent support evidence.
		require.Len(t, reports, 2)
		assert.Contains(t, []string{reports[0].Source, reports[1].Source}, SourceBannerGrab)
		assert.Contains(t, []time.Time{reports[0].ObservedAt, reports[1].ObservedAt}, at)
		return
	}
	assert.Equal(t, at, answer.Evidence.ObservedAt.UTC())

	source := SourcePortScan
	if bannerWins {
		source = SourceBannerGrab
	}
	require.Len(t, reports, 1)
	assert.Equal(t, source, reports[0].Source)
	assert.Equal(t, at, reports[0].ObservedAt.UTC())
	kind := ReportWeb
	if name == "ssh" {
		kind = ReportSSH
	}
	groupsByProduct, _, err := serviceRepo.ListReport(ctx, ReportFilters{Kind: kind}, 0, 10)
	require.NoError(t, err)
	require.Len(t, groupsByProduct, 1)
	assert.Equal(t, product, groupsByProduct[0].Name)
	assert.Equal(t, []string{version}, groupsByProduct[0].Versions)
}
