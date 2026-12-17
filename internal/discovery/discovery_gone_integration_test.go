//go:build integration

package discovery

import (
	"context"
	"fmt"
	"math/rand/v2"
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
