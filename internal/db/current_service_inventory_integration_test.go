//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCurrentServiceInventory checks that service and certificate reports
// cover only current hosts (#1484). A retired host and its successor share an
// address; the retired one keeps a stale "up" status, open ports, banners and
// an expiring certificate, none of which may reach the reports, while its
// certificate stays readable by its own ID.
func TestCurrentServiceInventory(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	// Let a successor share the retired host's address, only in this database.
	_, err := database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	network := insertDiscoveryTestNetwork(ctx, t, database, "current-services", currentAddrNetwork)
	retired, current := seedCurrentServiceInventory(ctx, t, database, network)

	t.Run("service groups", func(t *testing.T) {
		repo := NewServiceInventoryRepository(database)
		for _, scope := range []ServiceScope{{}, {NetworkID: &network}} {
			groups, total, err := repo.ListServices(ctx, &ServiceListFilters{ServiceScope: scope}, 0, 50)
			require.NoError(t, err)
			assert.Equal(t, int64(2), total)
			keys := make([]string, 0, len(groups))
			for _, g := range groups {
				keys = append(keys, groupKey(g))
			}
			assert.ElementsMatch(t, []string{"ssh|OpenSSH|9.6p1", "https|nginx|1.24.0"}, keys,
				"retired services and versions must not appear in current groups")
			ssh := findGroup(t, groups, "ssh|OpenSSH|9.6p1")
			assert.Equal(t, 1, ssh.ServiceHostCount)
			assert.Equal(t, 1, ssh.VersionCount)
		}
		_, total, err := repo.ListServices(ctx, &ServiceListFilters{Attention: ServiceSignalCleartext}, 0, 50)
		require.NoError(t, err)
		assert.Zero(t, total)
	})

	t.Run("service members", func(t *testing.T) {
		repo := NewServiceInventoryRepository(database)
		got, total, err := repo.ListServiceHosts(ctx, &ServiceHostFilters{Service: "ssh"}, 0, 50)
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, got, 1)
		assert.Equal(t, current, got[0].HostID)
		assert.Equal(t, currentAddrIP, got[0].IPAddress)
		assert.Equal(t, "9.6p1", got[0].Version)

		product, version := "OpenSSH", "7.4p1"
		for _, filters := range []*ServiceHostFilters{
			{Service: "telnet"},
			{Service: "ssh", Product: &product, Version: &version},
			{ServiceScope: ServiceScope{NetworkID: &network}, Service: "telnet"},
		} {
			got, total, err := repo.ListServiceHosts(ctx, filters, 0, 50)
			require.NoError(t, err)
			assert.Zero(t, total, "%+v", filters)
			assert.NotNil(t, got)
			assert.Empty(t, got)
		}
	})

	t.Run("service summary", func(t *testing.T) {
		repo := NewServiceInventoryRepository(database)
		for _, scope := range []ServiceScope{{}, {NetworkID: &network}} {
			s, err := repo.GetServiceSummary(ctx, scope)
			require.NoError(t, err)
			assert.Equal(t, 2, s.OpenPorts)
			assert.Equal(t, 1, s.Hosts)
			assert.Equal(t, 2, s.Services)
			assert.Equal(t, 0, s.Attention.Cleartext)
			assert.Equal(t, 0, s.Attention.VersionSpread)
			assert.NotNil(t, s.VersionSpread)
			assert.Empty(t, s.VersionSpread)
		}
	})

	t.Run("expiring certificates", func(t *testing.T) {
		repo := NewBannerRepository(database)
		certs, err := repo.ListExpiringCertificates(ctx, 30)
		require.NoError(t, err)
		require.Len(t, certs, 1)
		assert.Equal(t, current, certs[0].HostID)

		expiring, err := repo.ListExpiringCertificatesWithHosts(ctx, 30)
		require.NoError(t, err)
		require.Len(t, expiring, 1)
		assert.Equal(t, current.String(), expiring[0].HostID)
		assert.Equal(t, currentAddrIP, expiring[0].HostIP)
		assert.Equal(t, "new.example", expiring[0].SubjectCN)
	})

	t.Run("historical certificate", func(t *testing.T) {
		certs, err := NewBannerRepository(database).ListCertificates(ctx, retired)
		require.NoError(t, err)
		require.Len(t, certs, 1)
		assert.Equal(t, 443, certs[0].Port)
		require.NotNil(t, certs[0].SubjectCN)
		assert.Equal(t, "old.example", *certs[0].SubjectCN)
	})
}

// seedCurrentServiceInventory stores a retired host and its current successor
// at currentAddrIP, each with open ports, a banner and a certificate expiring
// within a week. It returns the retired and the current host IDs.
func seedCurrentServiceInventory(
	ctx context.Context, t *testing.T, database *DB, network uuid.UUID,
) (retired, current uuid.UUID) {
	t.Helper()
	f := &serviceFixture{
		t: t, db: database, netA: network,
		jobOld: inventoryJob(t, database, network),
		jobNew: inventoryJob(t, database, network),
	}
	banners := NewBannerRepository(database)
	cert := func(host uuid.UUID, port int, cn string, expires time.Duration) {
		t.Helper()
		notAfter := time.Now().UTC().Add(expires)
		require.NoError(t, banners.UpsertCertificate(ctx, &Certificate{
			HostID: host, Port: port, SubjectCN: &cn, NotAfter: &notAfter,
		}))
	}

	retired = seedRetiredHost(ctx, t, database)
	f.portScan(f.jobOld, retired, 22, "tcp", "open", "ssh", "", "")
	f.banner(retired, 22, "ssh", "OpenSSH_7.4p1", "SSH OpenSSH_7.4p1")
	f.portScan(f.jobOld, retired, 23, "tcp", "open", "telnet", "", "")
	f.portScan(f.jobOld, retired, 443, "tcp", "open", "https", "nginx", "1.18.0")
	// Together with the current version, two retired versions would reach
	// the three-version threshold for a false version spread warning.
	f.portScan(f.jobOld, retired, 8443, "tcp", "open", "https", "nginx", "1.20.0")
	cert(retired, 443, "old.example", 3*24*time.Hour)

	current = f.host(currentAddrIP, "current")
	f.portScan(f.jobNew, current, 22, "tcp", "open", "ssh", "", "")
	f.banner(current, 22, "ssh", "OpenSSH_9.6p1", "SSH OpenSSH_9.6p1")
	f.portScan(f.jobNew, current, 443, "tcp", "open", "https", "nginx", "1.24.0")
	cert(current, 443, "new.example", 5*24*time.Hour)
	return retired, current
}
