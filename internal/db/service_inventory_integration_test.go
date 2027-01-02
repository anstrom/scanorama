//go:build integration

package db

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/lifecycle"
)

// serviceFixture seeds a scratch database for the service inventory tests.
type serviceFixture struct {
	t    *testing.T
	db   *DB
	netA uuid.UUID
	netB uuid.UUID
	// Scan jobs five days, two days and one hour old.
	jobOld, jobMid, jobNew uuid.UUID
}

// jobAge maps a fixture job to how long ago its results were recorded.
func (f *serviceFixture) jobAge(job uuid.UUID) string {
	switch job {
	case f.jobOld:
		return "5 days"
	case f.jobMid:
		return "2 days"
	default:
		return "1 hour"
	}
}

func (f *serviceFixture) host(ip, hostname string) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	_, err := f.db.ExecContext(context.Background(),
		`INSERT INTO hosts (id, ip_address, status, hostname) VALUES ($1, $2::inet, 'up', $3)`, id, ip, hostname)
	require.NoError(f.t, err)
	return id
}

// portScan records one port observation with nmap's service name, product
// and version (empty strings are stored as NULL).
func (f *serviceFixture) portScan(job, host uuid.UUID, port int, state, name, product, version string) {
	f.t.Helper()
	_, err := f.db.ExecContext(context.Background(), `
		INSERT INTO port_scans
			(job_id, host_id, port, protocol, state, service_name, service_product, service_version, scanned_at, origin)
		SELECT $1, id, $3, $4, $5, NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''), NOW() - $9::interval,
			ROW(ip_address, mac_address, NOW() - $9::interval, address_period(ip_address))::evidence_origin
		FROM hosts WHERE id = $2`,
		job, host, port, ProtocolTCP, state, name, product, version, f.jobAge(job))
	require.NoError(f.t, err)
}

func (f *serviceFixture) probed(host uuid.UUID, port int) {
	f.t.Helper()
	_, err := f.db.ExecContext(f.t.Context(),
		"UPDATE port_scans SET service_method = 'probed' WHERE host_id = $1 AND port = $2", host, port)
	require.NoError(f.t, err)
}

func (f *serviceFixture) banner(host uuid.UUID, port int, service, version, raw string) {
	f.t.Helper()
	_, err := f.db.ExecContext(context.Background(), `
		INSERT INTO port_banners (host_id, port, protocol, service, version, raw_banner, origin)
		SELECT id, $2, 'tcp', $3, NULLIF($4, ''), $5,
		       ROW(ip_address, mac_address, NOW(), address_period(ip_address))::evidence_origin
		FROM hosts WHERE id = $1`, host, port, service, version, raw)
	require.NoError(f.t, err)
}

// newServiceFixture builds four hosts on two networks:
//
//	h1 10.91.0.1  22 ssh OpenSSH_9.6p1 (open twice); 80 http open, then closed
//	h2 10.91.0.2  22 ssh OpenSSH_7.4p1; 23 telnet first open an hour ago
//	h3 10.92.0.3  22 ssh OpenSSH_10.2p1; 443 https nginx 1.24.0 (nmap); 5432 postgresql
//	h4 10.92.0.4  22 ssh dropbear_2020.81; 80 http nginx/1.24.0, closed first, then open
func newServiceFixture(t *testing.T) (*serviceFixture, [4]uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	database := newDiscoveryScratchDB(t)
	f := &serviceFixture{t: t, db: database}
	f.netA = insertDiscoveryTestNetwork(ctx, t, database, "services-a", "10.91.0.0/24")
	f.netB = insertDiscoveryTestNetwork(ctx, t, database, "services-b", "10.92.0.0/24")
	for _, job := range []*uuid.UUID{&f.jobOld, &f.jobMid, &f.jobNew} {
		*job = uuid.New()
		_, err := database.ExecContext(ctx, `
			INSERT INTO scan_jobs (id, network_id, status, started_at, completed_at)
			VALUES ($1, $2, 'completed', NOW(), NOW())`, *job, f.netA)
		require.NoError(t, err)
	}

	h1 := f.host("10.91.0.1", "alpha")
	f.portScan(f.jobOld, h1, 22, "open", "ssh", "", "")
	f.portScan(f.jobNew, h1, 22, "open", "ssh", "", "")
	f.banner(h1, 22, "ssh", "OpenSSH_9.6p1", "SSH OpenSSH_9.6p1")
	f.portScan(f.jobOld, h1, 80, "open", "http", "", "")
	f.portScan(f.jobNew, h1, 80, "closed", "http", "", "")
	f.banner(h1, 80, "http", "nginx/1.18.0", "HTTP 200 http")

	h2 := f.host("10.91.0.2", "")
	f.portScan(f.jobOld, h2, 22, "open", "ssh", "", "")
	f.banner(h2, 22, "ssh", "OpenSSH_7.4p1", "SSH OpenSSH_7.4p1")
	f.portScan(f.jobNew, h2, 23, "open", "telnet", "", "")
	f.probed(h2, 23)

	h3 := f.host("10.92.0.3", "gamma")
	f.portScan(f.jobMid, h3, 22, "open", "ssh", "", "")
	f.banner(h3, 22, "ssh", "OpenSSH_10.2p1", "SSH OpenSSH_10.2p1")
	f.portScan(f.jobMid, h3, 443, "open", "https", "nginx", "1.24.0")
	f.banner(h3, 443, "https", "nginx/1.24.0 (Ubuntu)", "HTTP 200 https")
	f.portScan(f.jobMid, h3, 5432, "open", "postgresql", "", "")
	f.probed(h3, 5432)

	h4 := f.host("10.92.0.4", "delta")
	f.portScan(f.jobOld, h4, 22, "open", "ssh", "", "")
	f.banner(h4, 22, "ssh", "dropbear_2020.81", "SSH dropbear_2020.81")
	f.portScan(f.jobOld, h4, 80, "closed", "http", "", "")
	f.portScan(f.jobMid, h4, 80, "open", "http", "", "")
	f.banner(h4, 80, "http", "nginx/1.24.0 (Ubuntu)", "HTTP 200 http")

	return f, [4]uuid.UUID{h1, h2, h3, h4}
}

// groupKey names a service group in assertions.
func groupKey(g *ServiceGroup) string {
	return g.Service + "|" + g.Product + "|" + g.Version
}

func findGroup(t *testing.T, groups []ServiceGroup, key string) ServiceGroup {
	t.Helper()
	for i := range groups {
		if groupKey(&groups[i]) == key {
			return groups[i]
		}
	}
	require.Failf(t, "group not found", "%s in %v", key, groups)
	return ServiceGroup{}
}

// TestServiceInventoryDB_ListServices_LatestState proves the latest-state rule:
// a port that was open and closed later is not counted, a port that was
// closed and opened later is, and repeated observations count once.
func TestServiceInventoryDB_ListServices_LatestState(t *testing.T) {
	f, _ := newServiceFixture(t)
	repo := NewServiceInventoryRepository(f.db)
	ctx := context.Background()

	groups, total, err := repo.ListServices(ctx, &ServiceListFilters{}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(8), total)

	keys := make([]string, 0, len(groups))
	for i := range groups {
		keys = append(keys, groupKey(&groups[i]))
	}
	assert.ElementsMatch(t, []string{
		"ssh|OpenSSH|9.6p1", "ssh|OpenSSH|7.4p1", "ssh|OpenSSH|10.2p1", "ssh|dropbear|2020.81",
		"http|nginx|1.24.0", "https|nginx|1.24.0", "telnet||", "postgresql||",
	}, keys)

	// h1's port 80 closed in the latest scan: only h4 runs http now, and the
	// stale nginx/1.18.0 banner of the closed port is not listed.
	http := findGroup(t, groups, "http|nginx|1.24.0")
	assert.Equal(t, 1, http.HostCount)
	assert.Equal(t, 1, http.ServiceHostCount)
	assert.Equal(t, []string{"80/tcp"}, http.Ports)
	assert.Equal(t, "web", http.Category)

	// h1's port 22 was seen open twice and still counts once.
	ssh := findGroup(t, groups, "ssh|OpenSSH|9.6p1")
	assert.Equal(t, 1, ssh.HostCount)
	assert.Equal(t, 1, ssh.PortCount)
	assert.Equal(t, 4, ssh.ServiceHostCount)
	assert.Equal(t, 3, ssh.VersionCount)
	require.NotNil(t, ssh.FirstSeen)
	require.NotNil(t, ssh.LastSeen)
	assert.True(t, ssh.FirstSeen.Before(*ssh.LastSeen), "first seen is the first open observation")

	// The scan wins over the later, compatible banner.
	https := findGroup(t, groups, "https|nginx|1.24.0")
	assert.Equal(t, []string{"443/tcp"}, https.Ports)
	require.NotNil(t, https.LastSeen)
	assert.Equal(t, *https.FirstSeen, *https.LastSeen, "the group uses the actual scan time")
}

func TestServiceInventoryDB_ListServices_Signals(t *testing.T) {
	f, _ := newServiceFixture(t)
	repo := NewServiceInventoryRepository(f.db)
	ctx := context.Background()

	groups, _, err := repo.ListServices(ctx, &ServiceListFilters{}, 0, 50)
	require.NoError(t, err)

	assert.Equal(t, []string{ServiceSignalCleartext, ServiceSignalSingleHost, ServiceSignalNew},
		findGroup(t, groups, "telnet||").Signals)
	assert.Equal(t, []string{ServiceSignalDatabase, ServiceSignalSingleHost},
		findGroup(t, groups, "postgresql||").Signals,
		"a port open since the host's first scan is not new")
	assert.Equal(t, []string{ServiceSignalSingleHost, ServiceSignalNew},
		findGroup(t, groups, "http|nginx|1.24.0").Signals)
	assert.Equal(t, []string{ServiceSignalVersionSpread}, findGroup(t, groups, "ssh|OpenSSH|7.4p1").Signals)
	assert.Empty(t, findGroup(t, groups, "ssh|dropbear|2020.81").Signals)

	for attention, want := range map[string]int64{
		ServiceSignalCleartext:     1,
		ServiceSignalDatabase:      1,
		ServiceSignalSingleHost:    4,
		ServiceSignalNew:           2,
		ServiceSignalVersionSpread: 3,
	} {
		_, total, err := repo.ListServices(ctx, &ServiceListFilters{Attention: attention}, 0, 50)
		require.NoError(t, err)
		assert.Equal(t, want, total, attention)
	}

	// A one-day window still holds telnet (an hour old) but not http (two days).
	_, total, err := repo.ListServices(ctx, &ServiceListFilters{
		ServiceScope: ServiceScope{NewDays: 1}, Attention: ServiceSignalNew,
	}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
}

func TestServiceInventoryDB_ListServices_FiltersAndOrder(t *testing.T) {
	f, _ := newServiceFixture(t)
	repo := NewServiceInventoryRepository(f.db)
	ctx := context.Background()

	count := func(filters ServiceListFilters) int64 {
		t.Helper()
		_, total, err := repo.ListServices(ctx, &filters, 0, 50)
		require.NoError(t, err)
		return total
	}
	assert.Equal(t, int64(3), count(ServiceListFilters{ServiceScope: ServiceScope{NetworkID: &f.netA}}))
	assert.Equal(t, int64(4), count(ServiceListFilters{ServiceScope: ServiceScope{Port: 22}}))
	assert.Equal(t, int64(0), count(ServiceListFilters{ServiceScope: ServiceScope{Port: 22, Protocol: "udp"}}))
	assert.Equal(t, int64(4), count(ServiceListFilters{Service: "SSH"}))
	assert.Equal(t, int64(3), count(ServiceListFilters{Product: "openssh"}))
	assert.Equal(t, int64(2), count(ServiceListFilters{Version: "1.24"}))
	assert.Equal(t, int64(2), count(ServiceListFilters{Search: "nginx"}))
	assert.Equal(t, int64(0), count(ServiceListFilters{Search: "%"}), "wildcards match literally")
	unknown := uuid.New()
	assert.Equal(t, int64(0), count(ServiceListFilters{ServiceScope: ServiceScope{NetworkID: &unknown}}))

	// Inside network A telnet and both ssh versions are the whole inventory.
	groups, _, err := repo.ListServices(ctx, &ServiceListFilters{
		ServiceScope: ServiceScope{NetworkID: &f.netA}, SortBy: "version", SortOrder: "desc",
	}, 0, 50)
	require.NoError(t, err)
	require.Len(t, groups, 3)
	assert.Equal(t, "ssh|OpenSSH|9.6p1", groupKey(&groups[0]))
	assert.Equal(t, 2, groups[0].ServiceHostCount, "counts are computed inside the scope")

	// Paging keeps the total and returns the requested slice.
	page, total, err := repo.ListServices(ctx, &ServiceListFilters{SortBy: "service"}, 6, 5)
	require.NoError(t, err)
	assert.Equal(t, int64(8), total)
	require.Len(t, page, 2)
	assert.Equal(t, "ssh", page[0].Service)
	assert.Equal(t, "telnet", page[1].Service)
}

func TestServiceInventoryDB_ListServiceHosts(t *testing.T) {
	f, hosts := newServiceFixture(t)
	repo := NewServiceInventoryRepository(f.db)
	ctx := context.Background()

	// http: h1's port 80 is closed now, so only h4 is listed.
	got, total, err := repo.ListServiceHosts(ctx, &ServiceHostFilters{Service: "http"}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, got, 1)
	assert.Equal(t, hosts[3], got[0].HostID)
	assert.Equal(t, "10.92.0.4", got[0].IPAddress)
	assert.Equal(t, "delta", got[0].Hostname)
	assert.Equal(t, "up", got[0].Status)
	assert.Equal(t, 80, got[0].Port)
	assert.Equal(t, "tcp", got[0].Protocol)
	assert.Equal(t, "nginx", got[0].Product)
	assert.Equal(t, "1.24.0", got[0].Version)
	assert.Equal(t, "HTTP 200 http", got[0].Banner)
	require.NotNil(t, got[0].FirstSeen)

	// All ssh hosts, ordered by address.
	got, total, err = repo.ListServiceHosts(ctx, &ServiceHostFilters{Service: "ssh"}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(4), total)
	require.Len(t, got, 4)
	assert.Equal(t, hosts[0], got[0].HostID)
	assert.Equal(t, hosts[3], got[3].HostID)

	// One product and version.
	product, version := "OpenSSH", "7.4p1"
	got, _, err = repo.ListServiceHosts(ctx,
		&ServiceHostFilters{Service: "ssh", Product: &product, Version: &version}, 0, 50)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, hosts[1], got[0].HostID)
	assert.Empty(t, got[0].Hostname)

	// An empty product selects the rows without one.
	empty := ""
	_, total, err = repo.ListServiceHosts(ctx, &ServiceHostFilters{Service: "ssh", Product: &empty}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	_, total, err = repo.ListServiceHosts(ctx, &ServiceHostFilters{Service: "telnet", Product: &empty}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)

	// Scope and paging.
	_, total, err = repo.ListServiceHosts(ctx,
		&ServiceHostFilters{ServiceScope: ServiceScope{NetworkID: &f.netB}, Service: "ssh"}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	got, total, err = repo.ListServiceHosts(ctx, &ServiceHostFilters{Service: "ssh"}, 3, 2)
	require.NoError(t, err)
	assert.Equal(t, int64(4), total)
	require.Len(t, got, 1)
}

func TestServiceInventoryDB_GetServiceSummary(t *testing.T) {
	f, _ := newServiceFixture(t)
	repo := NewServiceInventoryRepository(f.db)
	ctx := context.Background()

	s, err := repo.GetServiceSummary(ctx, ServiceListFilters{})
	require.NoError(t, err)
	assert.Equal(t, 8, s.OpenPorts, "the closed port 80 on h1 is not counted")
	assert.Equal(t, 4, s.Hosts)
	assert.Equal(t, 5, s.Services)
	assert.Equal(t, 4, s.Products)
	assert.Equal(t, ServiceAttentionCounts{
		All: 8, Cleartext: 1, Database: 1, SingleHost: 4, New: 2, VersionSpread: 3,
	}, s.Attention)

	require.Len(t, s.VersionSpread, 1)
	spread := s.VersionSpread[0]
	assert.Equal(t, "ssh", spread.Service)
	assert.Equal(t, "OpenSSH", spread.Product)
	assert.Equal(t, 3, spread.HostCount)
	assert.Equal(t, []ServiceVersionCount{
		{Version: "7.4p1", HostCount: 1}, {Version: "9.6p1", HostCount: 1}, {Version: "10.2p1", HostCount: 1},
	}, spread.Versions, "versions are ordered oldest first")

	// Text filters narrow the counted groups without changing their signals.
	filters := ServiceListFilters{Service: "ssh", Product: "Open", Version: "9.6", Search: "ssh"}
	s, err = repo.GetServiceSummary(ctx, filters)
	require.NoError(t, err)
	assert.Equal(t, 8, s.OpenPorts)
	assert.Equal(t, 0, s.Attention.Cleartext)
	assert.Equal(t, 1, s.Attention.VersionSpread)
	filters.Attention = ServiceSignalVersionSpread
	_, total, err := repo.ListServices(ctx, &filters, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(s.Attention.VersionSpread), total)

	// Network A holds two OpenSSH versions: enough for the label and the list.
	s, err = repo.GetServiceSummary(ctx, ServiceListFilters{ServiceScope: ServiceScope{NetworkID: &f.netA}})
	require.NoError(t, err)
	assert.Equal(t, 2, s.Attention.VersionSpread)
	require.Len(t, s.VersionSpread, 1)
	assert.Len(t, s.VersionSpread[0].Versions, 2)

	// Network B holds one OpenSSH version: no spread, and no telnet.
	s, err = repo.GetServiceSummary(ctx, ServiceListFilters{ServiceScope: ServiceScope{NetworkID: &f.netB}})
	require.NoError(t, err)
	assert.Equal(t, 5, s.OpenPorts)
	assert.Equal(t, 2, s.Hosts)
	assert.Equal(t, 0, s.Attention.Cleartext)
	assert.Empty(t, s.VersionSpread)
	assert.NotNil(t, s.VersionSpread)
}

// TestServiceInventoryDB_BannerDerivation checks how product and version are
// read out of banner version strings when nmap detected neither.
func TestServiceInventoryDB_BannerDerivation(t *testing.T) {
	ctx := context.Background()
	database := newDiscoveryScratchDB(t)
	f := &serviceFixture{t: t, db: database}
	f.netA = insertDiscoveryTestNetwork(ctx, t, database, "services-banners", "10.93.0.0/24")
	f.jobOld = uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO scan_jobs (id, network_id, status, started_at, completed_at)
		VALUES ($1, $2, 'completed', NOW(), NOW())`, f.jobOld, f.netA)
	require.NoError(t, err)

	cases := []struct {
		port                     int
		name                     string // nmap service name
		bannerService            string
		bannerVersion            string
		guessed                  bool
		wantProduct, wantVersion string
	}{
		{21, "ftp", "ftp", "220 ProFTPD 1.3.5 Server (Debian)", false, "ProFTPD", "1.3.5"},
		{2121, "ftp", "ftp", "220 (vsFTPd 3.0.3)", false, "vsFTPd", "3.0.3"},
		{2122, "ftp", "ftp", "220-FileZilla Server 1.8.0", false, "FileZilla Server", "1.8.0"},
		{2123, "ftp", "ftp", "220 Welcome to FTP service.", false, "", ""},
		{3306, "mysql", "MySQL", "8.0.33", false, "MySQL", "8.0.33"},
		{3307, "mysql", "mysql", "8.0.33", true, "", "8.0.33"},
		{22, "ssh", "ssh", "OpenSSH_for_Windows_8.1", false, "OpenSSH_for_Windows", "8.1"},
		{80, "http", "http", "Apache/2.4.41 (Ubuntu) OpenSSL/1.1.1", false, "Apache", "2.4.41"},
		{81, "http", "http", "envoy", false, "envoy", ""},
		{82, "http", "http", "", false, "", ""},
	}
	host := f.host("10.93.0.1", "banners")
	for _, c := range cases {
		f.portScan(f.jobOld, host, c.port, "open", c.name, "", "")
		_, err := database.ExecContext(ctx, `
			INSERT INTO port_banners (host_id, port, protocol, service, version, service_guessed, origin)
			SELECT id, $2, 'tcp', $3, NULLIF($4, ''), $5,
			       ROW(ip_address, mac_address, NOW(), address_period(ip_address))::evidence_origin
			FROM hosts WHERE id = $1`,
			host, c.port, c.bannerService, c.bannerVersion, c.guessed)
		require.NoError(t, err)
	}

	repo := NewServiceInventoryRepository(database)
	for _, c := range cases {
		got, _, err := repo.ListServiceHosts(ctx,
			&ServiceHostFilters{ServiceScope: ServiceScope{Port: c.port}, Service: c.name}, 0, 10)
		require.NoError(t, err)
		if c.guessed {
			assert.Empty(t, got, "a guessed banner supplies neither a name nor a version")
			continue
		}
		require.Len(t, got, 1, c.bannerVersion)
		assert.Equal(t, c.wantProduct, got[0].Product, "product of %q", c.bannerVersion)
		assert.Equal(t, c.wantVersion, got[0].Version, "version of %q", c.bannerVersion)
	}
}

// TestServiceInventoryDB_EmptyDatabase checks the zero state: empty, non-nil
// lists and zero totals.
func TestServiceInventoryDB_EmptyDatabase(t *testing.T) {
	ctx := context.Background()
	database := newDiscoveryScratchDB(t)
	repo := NewServiceInventoryRepository(database)

	groups, total, err := repo.ListServices(ctx, &ServiceListFilters{}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.NotNil(t, groups)
	assert.Empty(t, groups)

	hosts, total, err := repo.ListServiceHosts(ctx, &ServiceHostFilters{Service: "ssh"}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.NotNil(t, hosts)

	s, err := repo.GetServiceSummary(ctx, ServiceListFilters{})
	require.NoError(t, err)
	assert.Equal(t, 0, s.OpenPorts)
	assert.NotNil(t, s.VersionSpread)
}

// A recognized service takes the category of its own catalog entries, never
// the one of the port it happens to run on.
func TestServiceInventoryDB_ListServices_CategoryFollowsTheService(t *testing.T) {
	f, hosts := newServiceFixture(t)
	repo := NewServiceInventoryRepository(f.db)
	ctx := context.Background()
	_, err := f.db.ExecContext(ctx, `
		INSERT INTO port_definitions (port, protocol, service, category) VALUES
			(60001, 'tcp', 'split', 'web'), (60002, 'tcp', 'split', 'camera'), (60003, 'tcp', 'split', 'camera')
		ON CONFLICT (port, protocol) DO UPDATE SET service = EXCLUDED.service, category = EXCLUDED.category`)
	require.NoError(t, err)

	for _, c := range []struct {
		name, service, product string
		port                   int
		category               string
	}{
		{"HTTPS on a database port", "https", "", 2383, "web"},
		{"HTTP on a camera port", "http", "", 37777, "web"},
		{"a database on another port", "postgresql", "", 9999, "database"},
		{"a database nmap names differently", "ms-sql-s", "", 14330, "database"},
		{"a database that answers over HTTP", "http", "Elasticsearch REST API", 9200, "database"},
		{"a service the catalog does not know", "made-up", "", 5432, ""},
		{"a service with several categories, on a listed port", "split", "", 60001, "web"},
		{"a service with several categories, on another port", "split", "", 60009, "camera"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.db.ExecContext(ctx, "DELETE FROM port_scans")
			require.NoError(t, err)
			f.portScan(f.jobNew, hosts[0], c.port, "open", c.service, c.product, "")
			f.probed(hosts[0], c.port)
			filters := ServiceListFilters{ServiceScope: ServiceScope{Port: c.port}}
			groups, _, err := repo.ListServices(ctx, &filters, 0, 50)
			require.NoError(t, err)
			require.Len(t, groups, 1)
			assert.Equal(t, c.category, groups[0].Category)
			assert.Equal(t, c.category == "database", slices.Contains(groups[0].Signals, ServiceSignalDatabase))
		})
	}
}

// An old banner cannot name a reopened port in the service inventory.
func TestServiceInventoryLeavesOutEndedBanners(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.19"
	id := f.host(ip)
	banners, inventory := NewBannerRepository(f.db), NewServiceInventoryRepository(f.db)
	services := func() []string {
		t.Helper()
		groups, total, err := inventory.ListServices(f.ctx, &ServiceListFilters{}, 0, 10)
		require.NoError(t, err)
		if total == 0 {
			return nil
		}
		require.Len(t, groups, 1)
		return []string{groups[0].Service, groups[0].Product, groups[0].Version}
	}
	hostBanner := func(service string) string {
		t.Helper()
		hosts, total, err := inventory.ListServiceHosts(f.ctx, &ServiceHostFilters{Service: service}, 0, 10)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		return hosts[0].Banner
	}
	now := time.Now()
	raw := "SSH-2.0-OpenSSH_9.6p1"
	grab := func(at time.Time) {
		t.Helper()
		b := plainBanner(id, 22, "ssh")
		b.RawBanner, b.Version, b.Read = &raw, strPtr("OpenSSH_9.6p1"), f.read(at)
		requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, b))
	}
	f.listener(id, 22, "open", now.Add(-4*time.Hour))
	grab(now.Add(-3 * time.Hour))
	assert.Equal(t, []string{"ssh", "OpenSSH", "9.6p1"}, services())
	assert.Equal(t, raw, hostBanner("ssh"))

	f.listener(id, 22, "closed", now.Add(-2*time.Hour))
	f.listener(id, 22, "open", now.Add(-time.Hour))
	assert.Empty(t, services())
	stored, err := banners.ListPortBanners(f.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, raw, *stored[0].RawBanner, "stays available for inspection")

	grab(now.Add(-time.Minute))
	assert.Equal(t, []string{"ssh", "OpenSSH", "9.6p1"}, services())
}

func TestServiceInventoryDB_CombinedScanProduct(t *testing.T) {
	f, hosts := newServiceFixture(t)
	f.portScan(f.jobNew, hosts[2], 80, "open", "http", "nginx/1.26.3", "")
	f.portScan(f.jobNew, hosts[3], 8080, "open", "http", "nginx", "1.26.3")
	f.banner(hosts[2], 80, "http", "nginx/1.26.3", "HTTP 200")
	repo := NewServiceInventoryRepository(f.db)
	v, err := NewIdentityRepository(f.db).BeginInventory(context.Background())
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(context.Background())

	filters := ServiceListFilters{Service: "http", Product: "nginx", Version: "1.26", SortBy: "version"}
	groups, total, err := repo.ListServices(ctx, &filters, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, groups, 1)
	report, _, err := repo.ListReport(ctx, ReportFilters{Kind: ReportWeb, Search: "1.26.3"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, report, 1)
	assert.Equal(t, "NGINX", report[0].Name)
	assert.Equal(t, report[0].Name, groups[0].Product)
	assert.Contains(t, report[0].Versions, groups[0].Version)
	assert.Equal(t, 2, groups[0].HostCount)
	assert.Equal(t, 2, groups[0].PortCount)

	product, version := groups[0].Product, groups[0].Version
	_, total, err = repo.ListServiceHosts(ctx,
		&ServiceHostFilters{Service: "http", Product: &product, Version: &version}, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)

	filters.SkipTotal = true
	export, _, err := repo.ListServices(ctx, &filters, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, groups, export)
}

func TestServiceInventoryDB_ScanProductTokens(t *testing.T) {
	f, hosts := newServiceFixture(t)
	id := hosts[0]
	cases := []struct {
		scan, version, product, release string
	}{
		{"HTTP/2 Gateway", "", "HTTP/2 Gateway", ""},
		{"HTTP/2", "", "HTTP/2", ""},
		{"SSH/2.0", "", "SSH/2.0", ""},
		{"TLS/1.3", "", "TLS/1.3", ""},
		{"SMB/3.1.1", "", "SMB/3.1.1", ""},
		{"Acme 3D Print Server", "", "Acme 3D Print Server", ""},
		{"OpenSSH 3D Gateway", "", "OpenSSH 3D Gateway", ""},
		{"nginx/1.26.3/alt", "", "nginx/1.26.3/alt", ""},
		{"nginx/v1.26.3-rc1", "", "NGINX", "1.26.3-rc1"},
		{"OpenSSH/9.6p1", "", "OpenSSH", "9.6p1"},
	}
	const first = 8000
	for i, tc := range cases {
		f.portScan(f.jobNew, id, first+i, "open", "http", tc.scan, tc.version)
	}
	base := context.Background()
	reader := NewIdentityRepository(f.db)
	v, err := reader.BeginInventory(base)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(base)
	repo := NewServiceInventoryRepository(f.db)
	got, _, err := repo.ListServiceHosts(ctx, &ServiceHostFilters{Service: "http"}, 0, 50)
	require.NoError(t, err)
	require.Len(t, got, len(cases)+1)
	for i, tc := range cases {
		assert.Equal(t, tc.product, got[i].Product, tc.scan)
		assert.Equal(t, tc.release, got[i].Version, tc.scan)
	}
	assertScanProductIdentity(t, ctx, reader, v.at, id)
}

func assertScanProductIdentity(
	t *testing.T, ctx context.Context, reader *IdentityRepository, at time.Time, id uuid.UUID,
) {
	t.Helper()
	rules := defaultRules(t)
	page, err := reader.ResolverInputs(ctx, []uuid.UUID{id}, at, rules)
	require.NoError(t, err)
	resolver := page.Resolver(rules.Catalog.ProductInfo)
	var releases []string
	resolver.Assess = func(in lifecycle.Input) lifecycle.Result {
		if in.Product == "nginx" || in.Product == "openssh" {
			releases = append(releases, in.Version)
		}
		return lifecycle.Result{}
	}
	res := resolver.Resolve(page.Hosts[id], page.At)
	byPort := make(map[int]string)
	for i := range res.Identity.Software {
		a := &res.Identity.Software[i]
		if a.Version != nil {
			byPort[a.Scope.Port] = *a.Version
		}
		if a.Scope.Port >= 8000 && a.Scope.Port <= 8007 {
			t.Errorf("unexpected software answer for port %d", a.Scope.Port)
		}
	}
	assert.Equal(t, "1.26.3-rc1", byPort[8008])
	assert.Equal(t, "9.6p1", byPort[8009])
	assert.Contains(t, releases, "1.26.3-rc1")
	assert.NotContains(t, releases, "3D")
	assert.NotContains(t, releases, "1.26.3/alt")
}

func TestServiceInventoryDB_SearchPortAndVersion(t *testing.T) {
	f, _ := newServiceFixture(t)
	host := f.host("192.0.2.25", "sample")
	f.portScan(f.jobMid, host, 8443, "open", "https", "Other", "2")
	f.portScan(f.jobMid, host, 9443, "open", "https", "Sample", "1.443")
	f.portScan(f.jobMid, host, 10443, "open", "https", "Sample", "2.0")
	repo := NewServiceInventoryRepository(f.db)
	filters := &ServiceListFilters{Search: "443"}
	groups, total, err := repo.ListServices(t.Context(), filters, 0, 25)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, groups, 2)
	assert.NotEmpty(t, findGroup(t, groups, "https|nginx|1.24.0").Ports)
	assert.Contains(t, findGroup(t, groups, "https|Sample|1.443").Signals, ServiceSignalVersionSpread)
	summary, err := repo.GetServiceSummary(t.Context(), *filters)
	require.NoError(t, err)
	require.Equal(t, 1, summary.VersionSpreadTotal)
	require.Len(t, summary.VersionSpread, 1)
	assert.Equal(t, "Sample", summary.VersionSpread[0].Product)
	assert.Equal(t, []ServiceVersionCount{{Version: "1.443", HostCount: 1}, {Version: "2.0", HostCount: 1}},
		summary.VersionSpread[0].Versions)
}
