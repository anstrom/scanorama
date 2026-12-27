//go:build integration

package discovery

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func connectIntegrationDB(t *testing.T) *db.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	port := 5433
	if v, err := strconv.Atoi(os.Getenv("TEST_DB_PORT")); err == nil {
		port = v
	}
	envOr := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}
	cfg := &db.Config{
		Host:            envOr("TEST_DB_HOST", "localhost"),
		Port:            port,
		Database:        envOr("TEST_DB_NAME", "scanorama_test"),
		Username:        envOr("TEST_DB_USER", "test_user"),
		Password:        envOr("TEST_DB_PASSWORD", "test_password"),
		SSLMode:         "disable",
		MaxOpenConns:    2,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: time.Minute,
	}
	database, err := db.ConnectAndMigrate(context.Background(), cfg)
	if err != nil {
		t.Skipf("skipping — could not connect to test database: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// A discovery started through the API (job row, then ScanNetwork) marks the
// known host it did not find as gone and its diff lists it (#1375).
func TestScanNetwork_APIRunMarksMissingHostGone_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()

	// A /29 in the benchmarking range nobody else's test uses.
	cidr := fmt.Sprintf("198.18.%d.%d/29", rand.IntN(256), rand.IntN(32)*8) //nolint:gosec // test data
	ipnet := mustParseCIDR(cidr)
	base := ipnet.IP.To4()
	present := fmt.Sprintf("%d.%d.%d.%d", base[0], base[1], base[2], base[3]+1)
	missing := fmt.Sprintf("%d.%d.%d.%d", base[0], base[1], base[2], base[3]+2)

	repo := db.NewDiscoveryRepository(database)
	for _, ip := range []string{present, missing} {
		require.NoError(t, repo.InsertDiscoveredHost(ctx,
			&db.DiscoveredHost{IPAddress: ip, Status: db.HostStatusUp, Method: methodPing}))
	}
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM hosts WHERE ip_address <<= $1::cidr`, cidr)
	})

	job, err := repo.CreateDiscoveryJob(ctx, db.CreateDiscoveryJobInput{
		Networks: []string{cidr}, Method: methodPing,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM discovery_jobs WHERE id = $1`, job.ID)
	})

	require.NoError(t, repo.StartDiscoveryJob(ctx, job.ID))
	oneHostUpNmap(t, present)
	engine := NewEngine(database)
	engine.rawSockets = rawSockets(true)
	found, err := engine.ScanNetwork(ctx, &Config{Network: cidr, Method: methodPing}, job.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, found.HostsFound)

	var status string
	var timeouts int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT status, timeout_count FROM hosts WHERE ip_address = $1`, missing).Scan(&status, &timeouts))
	assert.Equal(t, db.HostStatusGone, status)
	assert.Equal(t, 1, timeouts)
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT status FROM hosts WHERE ip_address = $1`, present).Scan(&status))
	assert.Equal(t, db.HostStatusUp, status)

	diff, err := repo.GetDiscoveryDiff(ctx, job.ID)
	require.NoError(t, err)
	require.Len(t, diff.GoneHosts, 1)
	assert.Equal(t, missing, diff.GoneHosts[0].IPAddress)
	assert.Empty(t, diff.NewHosts)
	assert.Equal(t, 1, diff.UnchangedCount)
}

// When the only host of a network stops answering, it goes gone after
// silentSweepsBeforeGone silent sweeps in a row. A scan that sees the host in
// between starts the count over (#1768).
func TestScanNetwork_SilentNetworkGoesGone_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	ip := fmt.Sprintf("198.18.%d.%d", rand.IntN(256), 1+rand.IntN(254)) //nolint:gosec // test data
	cidr := ip + "/32"
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1`, ip)
	require.NoError(t, err)
	repo := db.NewDiscoveryRepository(database)
	require.NoError(t, repo.InsertDiscoveredHost(ctx,
		&db.DiscoveredHost{IPAddress: ip, Status: db.HostStatusUp, Method: methodPing}))
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1`, ip)
	})

	silentNmap(t, 1, "")
	engine := NewEngine(database)
	engine.rawSockets = rawSockets(true)
	// silentRun runs one silent sweep, and returns how many hosts its diff
	// lists as gone.
	silentRun := func() int {
		t.Helper()
		job, err := repo.CreateDiscoveryJob(ctx, db.CreateDiscoveryJobInput{Networks: []string{cidr}, Method: methodPing})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM discovery_jobs WHERE id = $1`, job.ID)
		})
		require.NoError(t, repo.StartDiscoveryJob(ctx, job.ID))
		_, err = engine.ScanNetwork(ctx, &Config{Network: cidr, Method: methodPing}, job.ID)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx,
			`UPDATE discovery_jobs SET status = 'completed', completed_at = NOW() WHERE id = $1`, job.ID)
		require.NoError(t, err)
		diff, err := repo.GetDiscoveryDiff(ctx, job.ID)
		require.NoError(t, err)
		return len(diff.GoneHosts)
	}
	requireHost := func(wantStatus string, wantMisses int) {
		t.Helper()
		var status string
		var misses int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT status, timeout_count FROM hosts WHERE ip_address = $1`, ip).Scan(&status, &misses))
		require.Equal(t, wantStatus, status)
		require.Equal(t, wantMisses, misses)
	}

	for miss := 1; miss < silentSweepsBeforeGone; miss++ {
		assert.Zero(t, silentRun(), "a host that is still up is not listed as gone")
		requireHost(db.HostStatusUp, miss)
	}

	// Only an answer after the last miss restarts the count. Use the same
	// clock as the sweep so the order does not depend on clock skew.
	answer := func() {
		t.Helper()
		var at time.Time
		require.NoError(t, database.GetContext(ctx, &at, "SELECT NOW()"))
		_, err := db.NewHostRepository(database).UpsertForScan(
			ctx, db.IPAddr{IP: net.ParseIP(ip)}, db.HostStatusUp, "", "", at)
		require.NoError(t, err)
	}
	answer()
	requireHost(db.HostStatusUp, 0)
	for miss := 1; miss < silentSweepsBeforeGone; miss++ {
		assert.Zero(t, silentRun())
		requireHost(db.HostStatusUp, miss)
	}
	assert.Equal(t, 1, silentRun())
	requireHost(db.HostStatusGone, silentSweepsBeforeGone)

	// A host back up after a scan is not gone again after one silent sweep.
	answer()
	assert.Zero(t, silentRun())
	requireHost(db.HostStatusUp, 1)
}
