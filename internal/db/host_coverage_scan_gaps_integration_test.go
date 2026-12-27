//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHostCoverage_ScanAndServiceGaps checks the port-scan and service counts
// against hosts with each kind of history, and against their filters.
func TestHostCoverage_ScanAndServiceGaps(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	repo := NewHostRepository(f.db)

	scanned := func(ip string, age time.Duration) uuid.UUID {
		id := f.host(ip)
		require.NoError(t, repo.RecordPortScan(f.ctx, id, time.Now().Add(-age), 100))
		return id
	}
	day := 24 * time.Hour
	job := f.job("completed", 2, "earlier")
	later := f.job("completed", 1, "later")
	port := func(job, host uuid.UUID, number int, protocol, state, product string) {
		f.exec(`
			INSERT INTO port_scans (job_id, host_id, port, protocol, state, service_name, service_product, scanned_at)
			SELECT id, $2, $3, $4, $5, 'from-table', NULLIF($6, ''), started_at FROM scan_jobs WHERE id = $1`,
			job, host, number, protocol, state, product)
	}
	banner := func(host uuid.UUID, number int, guessed bool) {
		f.exec(`INSERT INTO port_banners (host_id, port, service, service_guessed) VALUES ($1, $2, 'http', $3)`,
			host, number, guessed)
	}

	f.host("198.18.57.1") // never port-scanned
	scanned("198.18.57.2", 10*day)

	product := scanned("198.18.57.3", 0)
	port(job, product, 22, "tcp", "open", "OpenSSH")

	guessed := scanned("198.18.57.4", 0)
	port(job, guessed, 80, "tcp", "open", "")
	banner(guessed, 80, true)

	bannered := scanned("198.18.57.5", 0)
	port(job, bannered, 80, "tcp", "open", "")
	banner(bannered, 80, false)

	snmp := scanned("198.18.57.6", 0)
	port(job, snmp, 161, "udp", "open", "")
	f.exec(`INSERT INTO host_snmp_data (host_id) VALUES ($1)`, snmp)

	closedSince := scanned("198.18.57.7", 0)
	port(job, closedSince, 80, "tcp", "open", "")
	port(later, closedSince, 80, "tcp", "closed", "")

	retained := scanned("198.18.57.8", 0)
	f.exec(`INSERT INTO retained_port_states (host_id, port, protocol, id, state, scanned_at)
		VALUES ($1, 8080, 'tcp', gen_random_uuid(), 'open', NOW())`, retained)

	partly := scanned("198.18.57.9", 0)
	port(job, partly, 22, "tcp", "open", "OpenSSH")
	port(job, partly, 9000, "tcp", "open", "")

	c, err := repo.HostCoverage(f.ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 9, c.Total)

	for _, tt := range []struct {
		name        string
		expr        FilterExpr
		count, want int
	}{
		{"never scanned", FilterExpr{Field: "missing", Cmp: "is", Value: "ports"}, c.MissingPorts, 1},
		{"ever scanned", FilterExpr{Field: "missing", Cmp: "is_not", Value: "ports"}, c.Total - c.MissingPorts, 8},
		{"unidentified", FilterExpr{Field: "missing", Cmp: "is", Value: "services"}, c.MissingServices, 3},
		{"not in 7 days", FilterExpr{Field: "port_scan_age_days", Cmp: "gt", Value: "7"}, c.NotPortScannedRecently, 2},
		{"in 7 days", FilterExpr{Field: "port_scan_age_days", Cmp: "lt", Value: "7"}, c.Total - c.NotPortScannedRecently, 7},
		{"not in 30 days", FilterExpr{Field: "port_scan_age_days", Cmp: "gt", Value: "30"}, 1, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.count)
			_, total, err := repo.ListHosts(f.ctx, &HostFilters{Expr: &tt.expr}, 0, 1)
			require.NoError(t, err)
			assert.EqualValues(t, tt.want, total)
		})
	}
	assert.Equal(t, 6, c.WithOpenPorts)
}

// TestListHosts_SortByScoreAndLastPortScan checks both orders against the
// database, with a host never port-scanned at the old end.
func TestListHosts_SortByScoreAndLastPortScan(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	repo := NewHostRepository(f.db)

	never, old, fresh := f.host("198.18.58.1"), f.host("198.18.58.2"), f.host("198.18.58.3")
	require.NoError(t, repo.RecordPortScan(f.ctx, old, time.Now().Add(-48*time.Hour), 10))
	require.NoError(t, repo.RecordPortScan(f.ctx, fresh, time.Now(), 1000))
	for id, score := range map[uuid.UUID]int{never: 50, old: 90, fresh: 10} {
		f.exec(`UPDATE hosts SET knowledge_score = $2 WHERE id = $1`, id, score)
	}

	for _, tt := range []struct {
		sortBy, order string
		want          []uuid.UUID
	}{
		{"last_port_scan", "asc", []uuid.UUID{never, old, fresh}},
		{"last_port_scan", "desc", []uuid.UUID{fresh, old, never}},
		{"knowledge_score", "asc", []uuid.UUID{fresh, never, old}},
		{"knowledge_score", "desc", []uuid.UUID{old, never, fresh}},
	} {
		hosts, _, err := repo.ListHosts(f.ctx, &HostFilters{SortBy: tt.sortBy, SortOrder: tt.order}, 0, 10)
		require.NoError(t, err)
		got := make([]uuid.UUID, len(hosts))
		for i, h := range hosts {
			got[i] = h.ID
		}
		assert.Equal(t, tt.want, got, "%s %s", tt.sortBy, tt.order)
	}

	host, err := repo.GetHost(f.ctx, fresh)
	require.NoError(t, err)
	require.NotNil(t, host.LastPortScanPorts)
	assert.Equal(t, 1000, *host.LastPortScanPorts)
	assert.NotNil(t, host.LastPortScanAt)
}

func TestHostCoverageDetails_CountsPortsAndCertificates(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	repo := NewHostRepository(f.db)
	host, bare, other := f.host("198.18.59.1"), f.host("198.18.59.2"), f.host("198.18.59.3")
	job := f.job("completed", 1, "scan")
	for _, p := range []struct {
		host          uuid.UUID
		number        int
		name, product string
		state         string
	}{
		{host, 22, "ssh", "OpenSSH", "open"},
		{host, 80, "http", "", "open"}, // only a name
		{host, 81, "unknown", "", "open"},
		{host, 82, "", "", "open"},
		{host, 443, "https", "nginx", "closed"},
		{other, 22, "ssh", "OpenSSH", "open"},
	} {
		f.exec(`
			INSERT INTO port_scans (job_id, host_id, port, state, service_name, service_product, scanned_at)
			SELECT id, $2, $3, $4, $5, NULLIF($6, ''), started_at FROM scan_jobs WHERE id = $1`,
			job, p.host, p.number, p.state, p.name, p.product)
	}
	f.exec(`INSERT INTO certificates (host_id, port) VALUES ($1, 443), ($1, 8443)`, host)

	got, err := repo.HostCoverageDetails(f.ctx, []uuid.UUID{host, bare, uuid.New()})
	require.NoError(t, err)
	assert.ElementsMatch(t, []HostCoverageDetail{
		{HostID: host, OpenPorts: 4, IdentifiedPorts: 1, GuessedPorts: 1, Certificates: 2},
		{HostID: bare},
	}, got)
}
