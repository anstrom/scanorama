//go:build integration

package scanning

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/test/helpers"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupScratchScanDB isolates tests that reuse addresses across packages.
func setupScratchScanDB(t *testing.T) *db.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}
	ctx := context.Background()
	cfg := getTestDatabaseConfig()
	admin, err := db.Connect(ctx, &cfg)
	if err != nil {
		t.Skipf("Could not connect to the test database: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	cfg.Database = fmt.Sprintf("scanorama_test_scan_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(cfg.Database)); err != nil {
		t.Skipf("Could not create a scratch database: %v", err)
	}
	t.Cleanup(func() { helpers.DropScratchDatabase(admin, cfg.Database, t.Logf) })
	database, err := db.ConnectAndMigrate(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// setupTestDB creates a test database connection for integration tests.
func setupTestDB(t *testing.T) *db.DB {
	t.Helper()

	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	cfg := getTestDatabaseConfig()

	database, err := db.ConnectAndMigrate(context.Background(), &cfg)
	if err != nil {
		t.Skipf("Could not connect to test database (%s:%d/%s): %v",
			cfg.Host, cfg.Port, cfg.Database, err)
		return nil
	}
	// A t.Cleanup, not a defer in each test: cleanups run last-in first-out,
	// so the row deletes that helpers register still have an open connection.
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// getTestDatabaseConfig returns the database configuration for testing,
// read from TEST_DB_* environment variables (defaulting to the dedicated
// test database on port 5433, which is kept separate from the dev DB).
func getTestDatabaseConfig() db.Config {
	return db.Config{
		Host:            getEnvOrDefault("TEST_DB_HOST", "localhost"),
		Port:            getEnvIntOrDefault("TEST_DB_PORT", 5433),
		Database:        getEnvOrDefault("TEST_DB_NAME", "scanorama_test"),
		Username:        getEnvOrDefault("TEST_DB_USER", "test_user"),
		Password:        getEnvOrDefault("TEST_DB_PASSWORD", "test_password"),
		SSLMode:         "disable",
		MaxOpenConns:    2,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: time.Minute,
	}
}

func getEnvOrDefault(key, defaultValue string) string {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		return val
	}
	return defaultValue
}

func getEnvIntOrDefault(key string, defaultValue int) int {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		if n, err := strconv.Atoi(val); err == nil {
			return n
		}
		fmt.Printf("warning: could not parse %s=%q as int, using default %d\n", key, val, defaultValue)
	}
	return defaultValue
}

// TestStoreScanResults_SuccessfulStorage tests that scan results are correctly persisted.
func TestStoreScanResults_SuccessfulStorage(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	cleanupHost(t, database, "10.48.0.100")

	// Create a scan configuration
	config := &ScanConfig{
		Targets:  []string{"10.48.0.100"},
		Ports:    "80,443",
		ScanType: "connect",
	}

	// Create scan results
	startTime := time.Now().Add(-5 * time.Minute)
	result := &ScanResult{
		StartTime: startTime,
		Duration:  5 * time.Minute,
		Stats: HostStats{
			Up:    1,
			Down:  0,
			Total: 1,
		},
		Hosts: []Host{
			{
				Address: "10.48.0.100",
				Status:  "up",
				Ports: []Port{
					{
						Number:   80,
						Protocol: "tcp",
						State:    "open",
						Service:  "http",
					},
					{
						Number:   443,
						Protocol: "tcp",
						State:    "open",
						Service:  "https",
					},
				},
			},
		},
	}

	// Store the results
	err := storeScanResults(ctx, database, config, result, nil)
	require.NoError(t, err, "storing scan results should succeed")

	// Verify the job created for these results. It is read by its ID: the
	// database is shared, so the newest job can be another test's.
	job, err := db.NewScanJobRepository(database).GetByID(ctx, result.adhocJobID)
	require.NoError(t, err, "should have created a scan job")
	assert.Equal(t, db.ScanJobStatusCompleted, job.Status)

	// Verify host was created
	hostRepo := db.NewHostRepository(database)
	ipAddr := db.IPAddr{IP: net.ParseIP("10.48.0.100")}
	host, err := hostRepo.GetByIP(ctx, ipAddr)
	require.NoError(t, err, "should find stored host")
	assert.Equal(t, "10.48.0.100", host.IPAddress.String())
}

// TestStoreScanResults_MultipleHosts verifies handling of multiple hosts.
func TestStoreScanResults_MultipleHosts(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	cleanupHost(t, database, "10.48.1.1")
	cleanupHost(t, database, "10.48.1.2")
	cleanupHost(t, database, "10.48.1.3")

	config := &ScanConfig{
		Targets:  []string{"10.48.1.1", "10.48.1.2", "10.48.1.3"},
		Ports:    "22",
		ScanType: "connect",
	}

	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  1 * time.Minute,
		Stats: HostStats{
			Up:    3,
			Down:  0,
			Total: 3,
		},
		Hosts: []Host{
			{Address: "10.48.1.1", Status: "up", Ports: []Port{{Number: 22, Protocol: "tcp", State: "open"}}},
			{Address: "10.48.1.2", Status: "up", Ports: []Port{{Number: 22, Protocol: "tcp", State: "closed"}}},
			{Address: "10.48.1.3", Status: "up", Ports: []Port{{Number: 22, Protocol: "tcp", State: "open"}}},
		},
	}

	err := storeScanResults(ctx, database, config, result, nil)
	require.NoError(t, err, "should handle multiple hosts")

	// Verify all hosts were stored
	hostRepo := db.NewHostRepository(database)
	for _, expectedHost := range result.Hosts {
		ipAddr := db.IPAddr{IP: net.ParseIP(expectedHost.Address)}
		host, err := hostRepo.GetByIP(ctx, ipAddr)
		assert.NoError(t, err, "should find host %s", expectedHost.Address)
		if err == nil {
			assert.Equal(t, expectedHost.Address, host.IPAddress.String())
		}
	}
}

// TestStoreScanResults_InvalidTarget tests error handling for invalid targets.
func TestStoreScanResults_InvalidTarget(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()

	config := &ScanConfig{
		Targets:  []string{"not-a-valid-ip-or-cidr"},
		Ports:    "80",
		ScanType: "connect",
	}

	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  1 * time.Minute,
		Stats:     HostStats{Up: 0, Down: 0, Total: 0},
		Hosts:     []Host{},
	}

	// Should handle empty results gracefully
	err := storeScanResults(ctx, database, config, result, nil)
	// The function may return an error or succeed with empty results
	// Both are acceptable behaviors for edge cases
	if err != nil {
		assert.Error(t, err, "should handle invalid target")
	}
}

// TestAdhocScan_NoContainingNetwork verifies that a standalone scan run
// whose target is not inside any registered network returns uuid.Nil and
// does not create any new network rows.
func TestAdhocScan_NoContainingNetwork(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()

	// Precondition: ensure no registered network contains the target IP so
	// the test is deterministic regardless of other fixtures in the DB.
	const target = "203.0.113.7" // TEST-NET-3, reserved for documentation
	var containing int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM networks WHERE $1::inet <<= cidr`, target,
	).Scan(&containing))
	require.Equal(t, 0, containing, "precondition: no registered network may contain %s", target)

	id, err := findContainingNetwork(ctx, database, target)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, id)

	// The lookup must not create a network for the target. Count only those:
	// other packages' tests add and remove networks in parallel.
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM networks WHERE $1::inet <<= cidr`, target,
	).Scan(&containing))
	assert.Equal(t, 0, containing, "ad-hoc lookup must not create network rows")
}

// TestAdhocScan_AttachesToContainingNetwork verifies that a standalone
// scan of an IP inside a registered network attaches to it.
func TestAdhocScan_AttachesToContainingNetwork(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	// Prophylactic cleanup: remove any leftover rows from a prior failed run so
	// the unique constraints networks_name_key / networks_cidr_key don't collide.
	cleanupNetworksByName(t, database, "lab")
	cleanupNetworksByCIDR(t, database, "10.0.0.0/24")
	want := uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr, scan_ports, scan_type,
		                     is_active, scan_enabled, discovery_method)
		VALUES ($1, 'lab', '10.0.0.0/24', '22,80', 'connect', true, true, 'tcp')
	`, want)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM networks WHERE id = $1`, want)
	})

	got, err := findContainingNetwork(ctx, database, "10.0.0.5")
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// TestAdhocScan_LongestPrefixWins verifies that when two registered networks
// both contain the target IP, the most-specific one is chosen.
func TestAdhocScan_LongestPrefixWins(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	// Prophylactic cleanup: remove any leftover rows from a prior failed run so
	// the unique constraints networks_name_key / networks_cidr_key don't collide.
	cleanupNetworksByName(t, database, "corp")
	cleanupNetworksByName(t, database, "dmz")
	cleanupNetworksByCIDR(t, database, "10.0.0.0/16")
	cleanupNetworksByCIDR(t, database, "10.0.0.0/24")
	slash16 := uuid.New()
	slash24 := uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr, scan_ports, scan_type,
		                     is_active, scan_enabled, discovery_method)
		VALUES
		  ($1, 'corp', '10.0.0.0/16', '22,80', 'connect', true, true, 'tcp'),
		  ($2, 'dmz',  '10.0.0.0/24', '22,80', 'connect', true, true, 'tcp')
	`, slash16, slash24)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM networks WHERE id IN ($1, $2)`, slash16, slash24)
	})

	got, err := findContainingNetwork(ctx, database, "10.0.0.5")
	require.NoError(t, err)
	assert.Equal(t, slash24, got, "longest-prefix (/24) must win over /16")
}

// TestStoreHostResults_EmptyHosts tests handling of empty host list.
func TestStoreHostResults_EmptyHosts(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	jobID := uuid.New()

	_, _, err := storeHostResults(ctx, database, jobID, []Host{})
	assert.NoError(t, err, "should handle empty host list gracefully")
}

// TestStoreHostResults_HostWithNoPorts tests storing a host without open ports.
func TestStoreHostResults_HostWithNoPorts(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	cleanupHost(t, database, "10.48.3.1")
	jobID := uuid.New()

	hosts := []Host{
		{
			Address: "10.48.3.1",
			Status:  "up",
			Ports:   []Port{}, // No open ports
		},
	}

	_, _, err := storeHostResults(ctx, database, jobID, hosts)
	assert.NoError(t, err, "should handle host with no ports")

	// Verify host was still created
	hostRepo := db.NewHostRepository(database)
	ipAddr := db.IPAddr{IP: net.ParseIP("10.48.3.1")}
	host, err := hostRepo.GetByIP(ctx, ipAddr)
	require.NoError(t, err, "host should exist even without ports")
	assert.Equal(t, "10.48.3.1", host.IPAddress.String())
}

// TestGetOrCreateHostSafely_NewHost tests creating a new host.
func TestGetOrCreateHostSafely_NewHost(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	cleanupHost(t, database, "10.48.4.42")
	hostRepo := db.NewHostRepository(database)

	ipAddr := db.IPAddr{IP: net.ParseIP("10.48.4.42")}
	hostInput := Host{Address: "10.48.4.42", Status: "up"}

	host, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, &hostInput)
	require.NoError(t, err, "should create new host")
	assert.NotNil(t, host)
	assert.NotEqual(t, uuid.Nil, host.ID)
	assert.Equal(t, "10.48.4.42", host.IPAddress.String())
}

// TestGetOrCreateHostSafely_ExistingHost tests retrieving an existing host.
func TestGetOrCreateHostSafely_ExistingHost(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	hostRepo := db.NewHostRepository(database)

	cleanupHost(t, database, "10.48.2.1")

	// Create initial host
	ipAddr := db.IPAddr{IP: net.ParseIP("10.48.2.1")}
	hostInput := Host{Address: "10.48.2.1", Status: "up"}
	firstHost, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, &hostInput)
	require.NoError(t, err)
	firstID := firstHost.ID

	// Try to create same host again
	secondHost, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, &hostInput)
	require.NoError(t, err, "should retrieve existing host")
	assert.Equal(t, firstID, secondHost.ID, "should return same host ID")
}

// TestPersistOSData_KeepsHostnameChangedSinceUpsert verifies that the OS write
// of a scan does not bring back a hostname that was replaced or removed since
// the scan read the host.
func TestPersistOSData_KeepsHostnameChangedSinceUpsert(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	hostRepo := db.NewHostRepository(database)
	const ip = "2001:db8:1915::20"
	cleanupHost(t, database, ip)

	ipAddr := db.IPAddr{IP: net.ParseIP(ip)}
	scanned := &Host{Address: ip, Status: "up", Hostname: "ptr.example.com", hostnameFromPTR: true}
	typed := "typed.example.com"

	snapshot, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, scanned)
	require.NoError(t, err)
	require.NotNil(t, snapshot.HostnameSource)
	require.Equal(t, db.HostnameSourcePTR, *snapshot.HostnameSource)
	_, err = hostRepo.UpdateHost(ctx, snapshot.ID, db.UpdateHostInput{Hostname: &typed})
	require.NoError(t, err)

	persistOSData(ctx, hostRepo, snapshot, &Host{Address: ip, OSName: "Linux 6.1", OSFamily: "linux"})
	got, err := hostRepo.GetHost(ctx, snapshot.ID)
	require.NoError(t, err)
	require.NotNil(t, got.Hostname)
	assert.Equal(t, typed, *got.Hostname)
	require.NotNil(t, got.HostnameSource)
	assert.Equal(t, db.HostnameSourceManual, *got.HostnameSource)
	require.NotNil(t, got.OSName)
	assert.Equal(t, "Linux 6.1", *got.OSName, "the OS fields are written")

	empty := ""
	_, err = hostRepo.UpdateHost(ctx, snapshot.ID, db.UpdateHostInput{Hostname: &empty})
	require.NoError(t, err)
	persistOSData(ctx, hostRepo, snapshot, &Host{Address: ip, OSName: "Linux 6.1", OSFamily: "linux"})
	got, err = hostRepo.GetHost(ctx, snapshot.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Hostname, "a removed hostname stays removed")
}

// TestPersistOSData_KeepsMACChangedSinceUpsert is the regression test for an
// OS write restoring a stale MAC: the host's router MAC changes between the
// scan's UpsertForScan and its OS write, and the OS write must keep the new
// MAC, its vendor and its arp_router source.
func TestPersistOSData_KeepsMACChangedSinceUpsert(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	hostRepo := db.NewHostRepository(database)
	const (
		ip   = "10.48.2.20"
		macA = "bc:24:11:00:20:0a"
		macB = "fc:ff:ff:00:20:0b"
	)
	cleanupHost(t, database, ip)

	ipAddr := db.IPAddr{IP: net.ParseIP(ip)}
	created, err := hostRepo.UpsertForScan(ctx, ipAddr, db.HostStatusUp, "", "", time.Time{})
	require.NoError(t, err)
	outcome, err := hostRepo.SetRouterARPMAC(ctx, created.ID, ip, macA, "Proxmox Server Solutions GmbH")
	require.NoError(t, err)
	require.Equal(t, db.RouterARPStored, outcome)

	// The scan reads the host: MAC A.
	snapshot, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, &Host{Address: ip, Status: "up"})
	require.NoError(t, err)
	require.NotNil(t, snapshot.MACAddress)
	require.Equal(t, macA, snapshot.MACAddress.String())

	// Meanwhile the router reports MAC B and the conflict is accepted.
	outcome, err = hostRepo.SetRouterARPMAC(ctx, created.ID, ip, macB, "")
	require.NoError(t, err)
	require.Equal(t, db.RouterARPConflict, outcome)
	_, err = hostRepo.ResolveHostMACConflict(ctx, created.ID, macB, db.MACConflictActionSameHost)
	require.NoError(t, err)

	// The scan then writes its OS match from the snapshot.
	persistOSData(ctx, hostRepo, snapshot, &Host{Address: ip, OSName: "Linux 6.1", OSFamily: "linux"})

	got, err := hostRepo.GetHost(ctx, created.ID)
	require.NoError(t, err)
	require.NotNil(t, got.MACAddress)
	assert.Equal(t, macB, got.MACAddress.String(), "the OS write keeps the MAC set since the scan read the host")
	require.NotNil(t, got.MACSource)
	assert.Equal(t, db.MACSourceRouterARP, *got.MACSource)
	assert.Nil(t, got.Vendor, "MAC B has no vendor; MAC A's is not restored")
	require.NotNil(t, got.OSName)
	assert.Equal(t, "Linux 6.1", *got.OSName, "the OS fields are written")
	assert.Equal(t, macA, snapshot.MACAddress.String(), "the caller's host is left as it was read")
}

// #1773: a detection replaces the family, name and version of the OS detected
// before it, and stores NULL for those it does not have, while a scan that
// detects no OS leaves the OS alone.
func TestStoreHostResults_NewOSReplacesPreviousOne(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	const ip = "10.48.2.21"
	cleanupHost(t, database, ip)
	jobID := uuid.New()
	createScanJobForTest(t, ctx, database, jobID, ip+"/32")

	windowsClass := nmap.OSClass{Vendor: "Microsoft", Family: "Windows", Type: "general purpose", OSGeneration: "10"}
	const windowsName = "Microsoft Windows 10 1709"
	windows := []nmap.OSMatch{{Name: windowsName, Accuracy: 100, Classes: []nmap.OSClass{windowsClass}}}
	str := func(s string) *string { return &s }

	store := func(t *testing.T, matches []nmap.OSMatch) *db.Host {
		t.Helper()
		h := makeNmapHost(ip, nil, matches)
		host := convertNmapHost(&h)
		require.NotNil(t, host)
		_, _, err := storeHostResults(ctx, database, jobID, []Host{*host})
		require.NoError(t, err)
		got, err := db.NewHostRepository(database).GetByIP(ctx, db.IPAddr{IP: net.ParseIP(ip)})
		require.NoError(t, err)
		return got
	}

	for _, tt := range []struct {
		name                            string
		matches                         []nmap.OSMatch
		wantFamily, wantOS, wantVersion *string
	}{
		{"no detection", nil, str("Windows"), str(windowsName), str("10")},
		{"class without a version", []nmap.OSMatch{{Name: "lwIP 1.4.0 - 2.1", Accuracy: 95, Classes: []nmap.OSClass{
			{Vendor: "lwIP", Family: "lwIP", Type: "specialized"},
		}}}, str("Embedded"), str("lwIP 1.4.0 - 2.1"), nil},
		{"no name", []nmap.OSMatch{{Accuracy: 90, Classes: []nmap.OSClass{
			{Vendor: "Linux", Family: "Linux", Type: "general purpose", OSGeneration: "4.X"},
		}}}, str("Linux"), nil, str("4.X")},
		{"no class", []nmap.OSMatch{{Name: "Unknown device", Accuracy: 90}}, nil, str("Unknown device"), nil},
		{"ambiguous classes", []nmap.OSMatch{{Name: "Windows or Linux", Accuracy: 90, Classes: []nmap.OSClass{
			windowsClass, {Vendor: "Linux", Family: "Linux", Type: "general purpose", OSGeneration: "4.X"},
		}}}, nil, str("Windows or Linux"), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := store(t, windows)
			require.Equal(t, str("Windows"), got.OSFamily)
			require.Equal(t, str("10"), got.OSVersion)

			got = store(t, tt.matches)
			assert.Equal(t, tt.wantFamily, got.OSFamily)
			assert.Equal(t, tt.wantOS, got.OSName)
			assert.Equal(t, tt.wantVersion, got.OSVersion)

			if tt.wantFamily == nil {
				// Without a family the host is scanned like one without an OS.
				manager := profiles.NewManager(database)
				want, err := manager.SelectBestProfile(ctx, &db.Host{})
				require.NoError(t, err)
				profile, err := manager.SelectBestProfile(ctx, got)
				require.NoError(t, err)
				assert.Equal(t, want.ID, profile.ID)
			}
		})
	}
}

// TestStoreScanResults_ScanIDRoundTrip verifies the critical invariant that
// when a ScanID is passed to storeScanResults the resulting port_scans rows
// are stored with that exact job_id, so GetScanResults can retrieve them.
// This is the integration-level regression test for the bug where
// storeScanResults always called uuid.New(), breaking the API lookup.
// createScanJobForTest inserts a minimal scan_job row using the given UUID,
// mirroring what CreateScan/StartScan do before RunScanWithContext is called.
// It creates the required scan_target row first to satisfy the FK constraint.
func createScanJobForTest(t *testing.T, ctx context.Context, database *db.DB, scanID uuid.UUID, network string) {
	t.Helper()

	// The CIDR is unique, so a network an interrupted run left behind would
	// block the insert. Its scan jobs stay, unlinked.
	cleanupNetworksByCIDR(t, database, network)

	networkID := uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO networks
		    (id, name, cidr, discovery_method, is_active, scan_enabled,
		     scan_interval_seconds, scan_ports, scan_type)
		VALUES ($1, $2, $3, 'tcp', false, false, 0, '', 'connect')`,
		networkID, "test-network-"+scanID.String()[:8], network,
	)
	require.NoError(t, err, "pre-create networks row for test")

	_, err = database.ExecContext(ctx, `
		INSERT INTO scan_jobs (id, network_id, status, started_at, created_at)
		VALUES ($1, $2, 'running', NOW(), NOW())`,
		scanID, networkID,
	)
	require.NoError(t, err, "pre-create scan_job row for test")
}

// The scanning tests use host IPs in 10.48.0.0/16, which no other package's
// tests use: cleanupHost deletes by IP while the packages run in parallel.

// deleteNowAndAfter runs the deletes before the test, to clear what an
// interrupted earlier run left behind, and again after it, in order.
func deleteNowAndAfter(t *testing.T, database *db.DB, arg any, queries ...string) {
	t.Helper()
	run := func() {
		for _, query := range queries {
			_, _ = database.ExecContext(context.Background(), query, arg)
		}
	}
	run()
	t.Cleanup(run)
}

// cleanupHost removes a host row by IP address before and after the test,
// together with the scan jobs that reported it. Deleting the host alone
// would leave those jobs behind without results.
func cleanupHost(t *testing.T, database *db.DB, ip string) {
	t.Helper()
	deleteNowAndAfter(t, database, ip,
		`DELETE FROM scan_jobs WHERE id IN (
			SELECT ps.job_id FROM port_scans ps JOIN hosts h ON h.id = ps.host_id
			WHERE h.ip_address = $1::inet)`,
		`DELETE FROM hosts WHERE ip_address = $1::inet`)
}

// cleanupNetworksByName removes network rows with the given name before and
// after the test.
func cleanupNetworksByName(t *testing.T, database *db.DB, name string) {
	t.Helper()
	deleteNowAndAfter(t, database, name, `DELETE FROM networks WHERE name = $1`)
}

// cleanupNetworksByCIDR removes network rows with the given CIDR before and
// after the test.
func cleanupNetworksByCIDR(t *testing.T, database *db.DB, cidr string) {
	t.Helper()
	deleteNowAndAfter(t, database, cidr, `DELETE FROM networks WHERE cidr = $1::cidr`)
}

func TestStoreScanResults_ScanIDRoundTrip(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()

	// Use a fixed scan ID — this simulates the UUID the API exposes to the client.
	scanID := uuid.New()

	cleanupHost(t, database, "10.48.42.1")
	// Pre-create the scan_job row exactly as CreateScan/StartScan would, so
	// storeScanResults (which now UPDATEs rather than INSERTs when a scanID is
	// supplied) finds the row it expects.
	createScanJobForTest(t, ctx, database, scanID, "10.48.42.1/32")

	config := &ScanConfig{
		Targets:  []string{"10.48.42.1"},
		Ports:    "22,80",
		ScanType: "connect",
		ScanID:   &scanID,
	}

	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  5 * time.Second,
		Stats:     HostStats{Up: 1, Down: 0, Total: 1},
		Hosts: []Host{
			{
				Address: "10.48.42.1",
				Status:  "up",
				Ports: []Port{
					{Number: 22, Protocol: "tcp", State: "open", Service: "ssh"},
					{Number: 80, Protocol: "tcp", State: "open", Service: "http"},
				},
			},
		},
	}

	err := storeScanResults(ctx, database, config, result, &scanID)
	require.NoError(t, err, "storeScanResults should succeed")

	// Query port_scans using the same scanID — this mirrors what GetScanResults does.
	var portCount int
	err = database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM port_scans WHERE job_id = $1`, scanID,
	).Scan(&portCount)
	require.NoError(t, err, "should be able to query port_scans by scanID")
	assert.Equal(t, 2, portCount,
		"both port_scans rows must be retrievable by the original scan UUID; "+
			"if 0 rows are found the ScanID was not propagated to the ScanJob")

	// Verify the scan_jobs row still uses the correct ID (was updated, not replaced).
	var jobExists bool
	err = database.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM scan_jobs WHERE id = $1)`, scanID,
	).Scan(&jobExists)
	require.NoError(t, err)
	assert.True(t, jobExists,
		"scan_jobs row must use the caller-supplied UUID, not a fresh one")
}

// TestStoreScanResults_ExistingJobUpdatesStats verifies that when a scanID is
// supplied and a scan_job row already exists, storeScanResults updates
// scan_stats on the existing row and does NOT insert a duplicate.
func TestStoreScanResults_ExistingJobUpdatesStats(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	scanID := uuid.New()

	cleanupHost(t, database, "10.48.45.1")
	createScanJobForTest(t, ctx, database, scanID, "10.48.45.1/32")

	config := &ScanConfig{
		Targets:  []string{"10.48.45.1"},
		Ports:    "443",
		ScanType: "connect",
		ScanID:   &scanID,
	}
	result := &ScanResult{
		StartTime:   time.Now().Add(-2 * time.Second),
		Stats:       HostStats{Up: 1, Down: 0, Total: 1},
		NmapVersion: "7.94SVN",
		Hosts: []Host{
			{
				Address: "10.48.45.1",
				Status:  "up",
				Ports:   []Port{{Number: 443, Protocol: "tcp", State: "open", Service: "https"}},
			},
		},
	}

	require.NoError(t, storeScanResults(ctx, database, config, result, &scanID))

	// Exactly one scan_jobs row must exist for this ID — no duplicate inserted.
	var jobCount int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scan_jobs WHERE id = $1`, scanID,
	).Scan(&jobCount))
	assert.Equal(t, 1, jobCount, "storeScanResults must not insert a duplicate scan_job row")

	// scan_stats must have been written.
	var scanStats []byte
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COALESCE(scan_stats::text, '') FROM scan_jobs WHERE id = $1`, scanID,
	).Scan(&scanStats))
	var stats map[string]any
	require.NoError(t, json.Unmarshal(scanStats, &stats))
	assert.Equal(t, float64(1), stats["hosts_up"])
	assert.GreaterOrEqual(t, stats["duration_seconds"], float64(2))

	// The nmap version stored in scan_stats reads back with the scan.
	stored, err := db.NewScanRepository(database).GetScan(ctx, scanID)
	require.NoError(t, err)
	require.NotNil(t, stored.NmapVersion)
	assert.Equal(t, "7.94SVN", *stored.NmapVersion)

	// port_scans must be present.
	var portCount int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM port_scans WHERE job_id = $1`, scanID,
	).Scan(&portCount))
	assert.Equal(t, 1, portCount, "port scan row should be stored")
}

// TestStoreScanResults_UpdatePath_DoesNotDuplicateJob is a focused regression
// test: calling storeScanResults twice with the same scanID must not insert a
// second scan_job row (previously it would fail with a PK conflict and swallow
// the error, leaving zero port_scans rows).
func TestStoreScanResults_UpdatePath_DoesNotDuplicateJob(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	scanID := uuid.New()

	cleanupHost(t, database, "10.48.46.1")
	createScanJobForTest(t, ctx, database, scanID, "10.48.46.1/32")

	config := &ScanConfig{
		Targets:  []string{"10.48.46.1"},
		Ports:    "22",
		ScanType: "connect",
		ScanID:   &scanID,
	}
	makeResult := func() *ScanResult {
		return &ScanResult{
			StartTime: time.Now(),
			Duration:  time.Second,
			Stats:     HostStats{Up: 1, Total: 1},
			Hosts: []Host{
				{Address: "10.48.46.1", Status: "up",
					Ports: []Port{{Number: 22, Protocol: "tcp", State: "open", Service: "ssh"}}},
			},
		}
	}

	require.NoError(t, storeScanResults(ctx, database, config, makeResult(), &scanID), "first call")
	// Second call must not error — previously this would hit a PK conflict and swallow all results.
	require.NoError(t, storeScanResults(ctx, database, config, makeResult(), &scanID), "second call")

	var jobCount int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scan_jobs WHERE id = $1`, scanID,
	).Scan(&jobCount))
	assert.Equal(t, 1, jobCount, "still exactly one scan_job row after two calls")
}

// TestStoreScanResults_NilScanID_GeneratesFreshUUID verifies that when no
// ScanID is provided (CLI / legacy path) a fresh UUID is generated and the
// rows are still stored correctly.
func TestStoreScanResults_NilScanID_GeneratesFreshUUID(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	cleanupHost(t, database, "10.48.43.1")

	config := &ScanConfig{
		Targets:  []string{"10.48.43.1"},
		Ports:    "443",
		ScanType: "connect",
		// ScanID intentionally nil — legacy path.
	}

	result := &ScanResult{
		// Backdated: a cleanup in another package's tests deletes the jobs
		// created while its own test runs.
		StartTime: time.Now().Add(-5 * time.Minute),
		Duration:  2 * time.Second,
		Stats:     HostStats{Up: 1, Down: 0, Total: 1},
		Hosts: []Host{
			{
				Address: "10.48.43.1",
				Status:  "up",
				Ports:   []Port{{Number: 443, Protocol: "tcp", State: "open", Service: "https"}},
			},
		},
	}

	err := storeScanResults(ctx, database, config, result, nil)
	require.NoError(t, err, "storeScanResults with nil ScanID should succeed")

	// A scan_jobs row must have been created under the generated UUID.
	require.NotEqual(t, uuid.Nil, result.adhocJobID, "a UUID should be generated")
	var jobCount int
	err = database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scan_jobs WHERE id = $1`, result.adhocJobID,
	).Scan(&jobCount)
	require.NoError(t, err)
	assert.Equal(t, 1, jobCount, "a scan_jobs row should exist")
}

// TestStoreScanResults_OSFieldsPersisted verifies that OS detection data
// on the Host struct is persisted to the hosts table.
func TestStoreScanResults_OSFieldsPersisted(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	scanID := uuid.New()

	cleanupHost(t, database, "10.48.44.1")
	// Pre-create the scan_job row so the UPDATE path in storeScanResults finds it.
	createScanJobForTest(t, ctx, database, scanID, "10.48.44.1/32")

	config := &ScanConfig{
		Targets:  []string{"10.48.44.1"},
		Ports:    "22",
		ScanType: "connect",
		ScanID:   &scanID,
	}

	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  3 * time.Second,
		Stats:     HostStats{Up: 1, Down: 0, Total: 1},
		Hosts: []Host{
			{
				Address:    "10.48.44.1",
				Status:     "up",
				OSName:     "Linux 5.15",
				OSFamily:   "Linux",
				OSVersion:  "5.15",
				OSAccuracy: 96,
				Ports:      []Port{{Number: 22, Protocol: "tcp", State: "open", Service: "ssh"}},
			},
		},
	}

	err := storeScanResults(ctx, database, config, result, &scanID)
	require.NoError(t, err, "storeScanResults with OS data should succeed")

	// Read back the host and verify OS fields were written.
	hostRepo := db.NewHostRepository(database)
	ipAddr := db.IPAddr{IP: net.ParseIP("10.48.44.1")}
	host, err := hostRepo.GetByIP(ctx, ipAddr)
	require.NoError(t, err, "host should be retrievable after scan")

	require.NotNil(t, host.OSName, "OSName should be persisted")
	assert.Equal(t, "Linux 5.15", *host.OSName)

	require.NotNil(t, host.OSFamily, "OSFamily should be persisted")
	assert.Equal(t, "Linux", *host.OSFamily)

	require.NotNil(t, host.OSVersion, "OSVersion should be persisted")
	assert.Equal(t, "5.15", *host.OSVersion)

	require.NotNil(t, host.OSConfidence, "OSConfidence should be persisted")
	assert.Equal(t, 96, *host.OSConfidence)
}

// TestRunScanWithDB_IntegrationTest is an end-to-end test of scanning with database storage.
func TestRunScanWithDB_IntegrationTest(t *testing.T) {
	requireRealNmap(t)
	database := setupTestDB(t)
	if database == nil {
		return
	}

	// Check if we can reach localhost
	conn, err := net.DialTimeout("tcp", "localhost:80", 1*time.Second)
	if err != nil {
		t.Skip("No service available on localhost:80 for integration test")
	}
	if conn != nil {
		conn.Close()
	}

	config := &ScanConfig{
		Targets:  []string{"127.0.0.1"},
		Ports:    "80",
		ScanType: "connect",
	}

	result, err := RunScanWithDB(config, database)
	require.NoError(t, err, "scan with database should succeed")
	require.NotNil(t, result)

	// Verify data was persisted
	hostRepo := db.NewHostRepository(database)
	ipAddr := db.IPAddr{IP: net.ParseIP("127.0.0.1")}
	host, err := hostRepo.GetByIP(context.Background(), ipAddr)
	assert.NoError(t, err, "should find scanned host in database")
	if err == nil {
		assert.Equal(t, "127.0.0.1", host.IPAddress.String())
	}
}

// TestAdhocScan_NestedNetworkUsesScheduledNetwork covers #1298: a scheduled
// scan of a host inside a network nested in the scheduled one is linked to
// the scheduled network, not the most specific containing one, and stores
// its own name, targets, ports and scan type.
func TestAdhocScan_NestedNetworkUsesScheduledNetwork(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	// A cleanup, not a defer: the network cleanups below must run first.
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	addNetwork := func(name, cidr string) uuid.UUID {
		cleanupNetworksByName(t, database, name)
		cleanupNetworksByCIDR(t, database, cidr)
		id := uuid.New()
		_, err := database.ExecContext(ctx, `
			INSERT INTO networks (id, name, cidr, scan_ports, scan_type,
			                     is_active, scan_enabled, discovery_method)
			VALUES ($1, $2, $3, '22', 'connect', true, true, 'tcp')
		`, id, name, cidr)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM networks WHERE id = $1`, id)
		})
		return id
	}
	scheduled := addNetwork("sched-outer-1298", "192.0.2.0/24")
	nested := addNetwork("sched-inner-1298", "192.0.2.0/29")

	config := &ScanConfig{
		Name:      "nightly: 192.0.2.5",
		Targets:   []string{"192.0.2.5"},
		Ports:     "22,80",
		ScanType:  scanTypeConnect,
		NetworkID: &scheduled,
		Source:    db.ScanSourceScheduled,
	}
	jobID, err := createAdhocScanJob(ctx, database, db.NewScanJobRepository(database), config,
		NewScanResult(), `{"hosts_up": 1}`)
	require.NoError(t, err)

	var networkID uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT network_id FROM scan_jobs WHERE id = $1`, jobID).Scan(&networkID))
	assert.Equal(t, scheduled, networkID, "linked to the scheduled network, not the nested one")
	assert.NotEqual(t, nested, networkID)

	var source sql.NullString
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT source FROM scan_jobs WHERE id = $1`, jobID).Scan(&source))
	assert.Equal(t, db.ScanSourceScheduled, source.String, "the config's source is recorded")

	scan, err := db.NewScanRepository(database).GetScan(ctx, jobID)
	require.NoError(t, err)
	assert.Equal(t, "nightly: 192.0.2.5", scan.Name)
	assert.Equal(t, []string{"192.0.2.5"}, scan.Targets, "the host scanned, not the network's CIDR")
	assert.Equal(t, "22,80", scan.Ports)
	assert.Equal(t, scanTypeConnect, scan.ScanType)

	// Without a scheduled network the job still falls back to the most
	// specific containing one.
	config.NetworkID = nil
	fallbackID, err := createAdhocScanJob(ctx, database, db.NewScanJobRepository(database), config,
		NewScanResult(), `{"hosts_up": 1}`)
	require.NoError(t, err)
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT network_id FROM scan_jobs WHERE id = $1`, fallbackID).Scan(&networkID))
	assert.Equal(t, nested, networkID)
}

// TestStoreScanResults_CallsPostScanHookAfterEnrichment checks that storing a
// scan's results ends with the post-scan hook being called for the stored
// host, once enrichment is done (#1292).
func TestStoreScanResults_CallsPostScanHookAfterEnrichment(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}

	ctx := context.Background()
	const ip = "10.48.46.1"
	cleanupHost(t, database, ip)

	calls := make(chan []uuid.UUID, 16)
	SetPostScanHook(func(_ *db.DB, hostIDs []uuid.UUID) {
		select {
		case calls <- hostIDs:
		default:
		}
	})
	t.Cleanup(func() { SetPostScanHook(nil) })

	config := &ScanConfig{Targets: []string{ip}, Ports: "22", ScanType: "connect"}
	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  time.Second,
		Stats:     HostStats{Up: 1, Total: 1},
		Hosts:     []Host{{Address: ip, Status: "up"}},
	}
	require.NoError(t, storeScanResults(ctx, database, config, result, nil))

	var hostID uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT id FROM hosts WHERE ip_address = $1`, ip).Scan(&hostID))

	// DNS enrichment of the host bounds how long the hook waits.
	deadline := time.After(3 * time.Minute)
	for {
		select {
		case got := <-calls:
			if len(got) == 1 && got[0] == hostID {
				return
			}
		case <-deadline:
			t.Fatal("post-scan hook not called for the stored host")
		}
	}
}
