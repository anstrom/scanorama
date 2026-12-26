package services

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// TestNewNetworkService tests the creation of a new NetworkService.
func TestNewNetworkService(t *testing.T) {
	mockDB := &db.DB{}
	service := NewNetworkService(mockDB)

	assert.NotNil(t, service)
}

// TestNormalizeCIDR tests CIDR normalization logic.
func TestNormalizeCIDR(t *testing.T) {
	service := &NetworkService{}

	tests := []struct {
		name        string
		input       string
		expected    string
		expectError bool
	}{
		{
			name:        "valid CIDR",
			input:       "192.168.1.0/24",
			expected:    "192.168.1.0/24",
			expectError: false,
		},
		{
			name:        "single IPv4 address",
			input:       "192.168.1.1",
			expected:    "192.168.1.1/32",
			expectError: false,
		},
		{
			name:        "single IPv6 address",
			input:       "2001:db8::1",
			expected:    "2001:db8::1/128",
			expectError: false,
		},
		{
			name:        "valid IPv6 CIDR",
			input:       "2001:db8::/32",
			expected:    "2001:db8::/32",
			expectError: false,
		},
		{
			name:        "invalid CIDR",
			input:       "192.168.1.0/33",
			expected:    "",
			expectError: true,
		},
		{
			name:        "invalid IP",
			input:       "not-an-ip",
			expected:    "",
			expectError: true,
		},
		{
			name:        "empty string",
			input:       "",
			expected:    "",
			expectError: true,
		},
		{
			name:        "invalid format",
			input:       "192.168.1",
			expected:    "",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := service.normalizeCIDR(tt.input)
			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), "invalid CIDR or IP address")
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expected, result)
			}
		})
	}
}

// Integration tests require a real database connection.

func setupTestDB(t *testing.T) (database *db.DB, cleanup func()) {
	t.Helper()

	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	// Get database configuration
	dbConfig := &db.Config{
		Host:     getEnvOrDefault("TEST_DB_HOST", "localhost"),
		Port:     getEnvIntOrDefault("TEST_DB_PORT", 5433),
		Database: getEnvOrDefault("TEST_DB_NAME", "scanorama_test"),
		Username: getEnvOrDefault("TEST_DB_USER", "test_user"),
		Password: getEnvOrDefault("TEST_DB_PASSWORD", "test_password"),
		SSLMode:  "disable",
	}

	ctx := context.Background()
	var err error
	database, err = db.ConnectAndMigrate(ctx, dbConfig)
	if err != nil {
		t.Skipf("Failed to connect to test database and run migrations: %v", err)
	}

	cleanup = func() {
		database.Close()
	}

	return database, cleanup
}

func getEnvOrDefault(key, defaultValue string) string {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		return val
	}
	return defaultValue
}

func getEnvIntOrDefault(key string, defaultValue int) int {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		var i int
		if _, err := fmt.Sscanf(val, "%d", &i); err == nil {
			return i
		}
	}
	return defaultValue
}

func TestNetworkService_CreateGetUpdateDelete_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	// Remove any stale data from a previous run that may have left these
	// names/CIDRs behind (e.g. if the test failed before its own Delete step).
	// The CIDRs are used by no other test: packages share the database and run
	// in parallel, and internal/scanning deletes its own 10.0.0.0/24 network.
	_, _ = database.Exec(
		`DELETE FROM networks WHERE name IN ('Test Network', 'Updated Network')` +
			` OR cidr IN ('10.147.0.0/24', '10.147.1.0/24')`)

	// Test Create
	network, err := service.CreateNetwork(
		ctx,
		"Test Network",
		"10.147.0.0/24",
		"A test network",
		"ping",
		true,
		true,
		"", // gateway_ip
	)
	require.NoError(t, err)
	assert.NotNil(t, network)
	assert.Equal(t, "Test Network", network.Name)
	assert.Equal(t, "10.147.0.0/24", network.CIDR.String())
	assert.Equal(t, "A test network", *network.Description)
	assert.Equal(t, "ping", network.DiscoveryMethod)
	assert.True(t, network.IsActive)

	networkID := network.ID

	// Test GetNetworkByID
	retrieved, err := service.GetNetworkByID(ctx, networkID)
	require.NoError(t, err)
	assert.Equal(t, networkID, retrieved.Network.ID)
	assert.Equal(t, "Test Network", retrieved.Network.Name)

	// Test Update
	updated, err := service.UpdateNetwork(
		ctx,
		networkID,
		"Updated Network",
		"10.147.1.0/24",
		"Updated description",
		"tcp",
		false, // is_active
		false, // scan_enabled
		nil,   // gateway_ip: keep
	)
	require.NoError(t, err)
	assert.Equal(t, "Updated Network", updated.Name)
	assert.Equal(t, "10.147.1.0/24", updated.CIDR.String())
	assert.Equal(t, "Updated description", *updated.Description)
	assert.Equal(t, "tcp", updated.DiscoveryMethod)
	assert.False(t, updated.IsActive)
	assert.False(t, updated.ScanEnabled, "scan_enabled must be written, not left at its create value")

	stored, err := service.GetNetworkByID(ctx, networkID)
	require.NoError(t, err)
	assert.False(t, stored.Network.ScanEnabled, "scan_enabled must persist")

	// Test Delete
	err = service.DeleteNetwork(ctx, networkID)
	require.NoError(t, err)

	// Verify deletion
	_, err = service.GetNetworkByID(ctx, networkID)
	assert.Error(t, err)
}

func TestNetworkService_CreateNetwork_ValidationErrors_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	tests := []struct {
		name          string
		networkName   string
		cidr          string
		method        string
		errorContains string
	}{
		{
			name:          "invalid CIDR",
			networkName:   "Invalid CIDR",
			cidr:          "not-a-cidr",
			method:        "ping",
			errorContains: "invalid CIDR",
		},
		{
			name:          "invalid discovery method",
			networkName:   "Invalid Method",
			cidr:          "192.168.1.0/24",
			method:        "invalid-method",
			errorContains: "invalid discovery method",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := service.CreateNetwork(ctx, tt.networkName, tt.cidr, "Test", tt.method, true, true, "")
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tt.errorContains)
		})
	}
}

// deleteStaleNetwork removes a network an interrupted earlier run left
// behind, whose name or CIDR would otherwise break the unique constraints.
func deleteStaleNetwork(t *testing.T, database *db.DB, name, cidr string) {
	t.Helper()
	_, err := database.Exec(`DELETE FROM networks WHERE name = $1 OR cidr = $2::cidr`, name, cidr)
	require.NoError(t, err)
}

func TestNetworkService_ListNetworks_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	// Create test networks
	deleteStaleNetwork(t, database, "Active Network", "10.1.0.0/24")
	activeNetwork, err := service.CreateNetwork(ctx, "Active Network", "10.1.0.0/24", "Test", "ping", true, true, "")
	require.NoError(t, err)
	defer service.DeleteNetwork(ctx, activeNetwork.ID)

	deleteStaleNetwork(t, database, "Inactive Network", "10.2.0.0/24")
	inactiveNetwork, err := service.CreateNetwork(ctx, "Inactive Network", "10.2.0.0/24", "Test", "ping",
		false, false, "")
	require.NoError(t, err)
	defer service.DeleteNetwork(ctx, inactiveNetwork.ID)

	// Test listing all networks
	allNetworks, err := service.ListNetworks(ctx, db.NetworkFilters{})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(allNetworks), 2)

	// Test listing active networks only
	activeNetworks, err := service.ListNetworks(ctx, db.NetworkFilters{ActiveOnly: true})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(activeNetworks), 1)

	// Verify active network is in the list
	foundActive := false
	for _, n := range activeNetworks {
		if n.ID == activeNetwork.ID {
			foundActive = true
			break
		}
	}
	assert.True(t, foundActive)
}

func TestNetworkService_AddRemoveExclusion_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	// Create a test network
	deleteStaleNetwork(t, database, "Exclusion Test", "10.4.0.0/24")
	network, err := service.CreateNetwork(ctx, "Exclusion Test", "10.4.0.0/24", "Test", "ping", true, true, "")
	require.NoError(t, err)
	defer service.DeleteNetwork(ctx, network.ID)

	// Test adding an exclusion
	exclusion, err := service.AddExclusion(ctx, &network.ID, "10.4.0.100", "Test exclusion")
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, exclusion.ID)

	// Get exclusions to verify
	exclusions, err := service.getNetworkExclusions(ctx, &network.ID)
	require.NoError(t, err)
	assert.Len(t, exclusions, 1)
	assert.Equal(t, "10.4.0.100/32", exclusions[0].ExcludedCIDR)
	if exclusions[0].Reason != nil {
		assert.Equal(t, "Test exclusion", *exclusions[0].Reason)
	}

	// Test removing the exclusion
	err = service.RemoveExclusion(ctx, exclusion.ID)
	require.NoError(t, err)

	// Verify removal
	exclusions, err = service.getNetworkExclusions(ctx, &network.ID)
	require.NoError(t, err)
	assert.Len(t, exclusions, 0)
}

func TestNetworkService_GlobalExclusions_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	// Add a global exclusion
	exclusion, err := service.AddExclusion(ctx, nil, "192.168.99.99", "Global test exclusion")
	require.NoError(t, err)
	defer service.RemoveExclusion(ctx, exclusion.ID)

	// Get global exclusions
	exclusions, err := service.GetGlobalExclusions(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(exclusions), 1)

	// Verify our exclusion is in the list
	found := false
	for _, e := range exclusions {
		if e.ID == exclusion.ID {
			found = true
			assert.Equal(t, "192.168.99.99/32", e.ExcludedCIDR)
			if e.Reason != nil {
				assert.Equal(t, "Global test exclusion", *e.Reason)
			}
			break
		}
	}
	assert.True(t, found)
}

func TestNetworkService_GetNetworkStats_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	// Get network stats
	stats, err := service.GetNetworkStats(ctx)
	require.NoError(t, err)
	assert.NotNil(t, stats)
	// Each pair of counters comes from one statement, so it is consistent even
	// while other packages' tests write to the shared database.
	assert.GreaterOrEqual(t, stats.Networks.Total, stats.Networks.Active)
	assert.GreaterOrEqual(t, stats.Hosts.Total, stats.Hosts.Active)
	assert.Equal(t, stats.Exclusions.Total, stats.Exclusions.Global+stats.Exclusions.Network)
}

func TestNetworkService_GetNetworkByID_NotFound_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	_, err := service.GetNetworkByID(ctx, uuid.New())
	assert.Error(t, err)
}

func TestNetworkService_DeleteNetwork_NotFound_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	err := service.DeleteNetwork(ctx, uuid.New())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestNetworkService_RemoveExclusion_NotFound_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	err := service.RemoveExclusion(ctx, uuid.New())
	assert.Error(t, err)
}

func TestNetworkService_UpdateNetwork_NotFound_Integration(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()

	service := NewNetworkService(database)
	ctx := context.Background()

	_, err := service.UpdateNetwork(ctx, uuid.New(), "Test", "10.0.0.0/24", "Test", "ping", true, true, nil)
	assert.Error(t, err)
}

// TestCreateNetwork_BackfillsHostCount verifies that when a network is
// registered after hosts already exist inside its CIDR, host_count and
// active_host_count reflect those existing hosts (not 0).
func TestCreateNetwork_BackfillsHostCount(t *testing.T) {
	database, cleanup := setupTestDB(t)
	// t.Cleanup, not defer: cleanups run after deferred calls and need the open connection.
	t.Cleanup(cleanup)

	ctx := context.Background()

	// Use a CIDR that's unlikely to overlap with other fixtures.
	const (
		cidr        = "172.30.77.0/24"
		networkName = "backfill-test"
	)

	const outOfRangeHost = "172.31.0.1"

	// Ensure clean slate — covers both in-range hosts and the out-of-range
	// sentinel, plus any leftover network rows from a prior failed run.
	_, _ = database.ExecContext(ctx,
		`DELETE FROM networks WHERE name = $1 OR cidr::text = $2`, networkName, cidr)
	_, _ = database.ExecContext(ctx,
		`DELETE FROM hosts WHERE ip_address <<= $1::inet OR ip_address = $2::inet`,
		cidr, outOfRangeHost)

	// Seed four hosts inside the CIDR; three up, one down.
	_, err := database.ExecContext(ctx, `
		INSERT INTO hosts (ip_address, status)
		VALUES ('172.30.77.1', 'up'),
		       ('172.30.77.2', 'up'),
		       ('172.30.77.3', 'up'),
		       ('172.30.77.4', 'down')
	`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM hosts WHERE ip_address <<= $1::inet`, cidr)
	})

	// One host outside the range — must not be counted.
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (ip_address, status) VALUES ($1::inet, 'up')`, outOfRangeHost)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM hosts WHERE ip_address = $1::inet`, outOfRangeHost)
	})

	svc := NewNetworkService(database)
	network, err := svc.CreateNetwork(ctx, networkName, cidr, "", "tcp", true, true, "")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM networks WHERE id = $1`, network.ID)
	})

	// Assert the in-memory struct reflects backfill.
	assert.Equal(t, 4, network.HostCount, "CreateNetwork return value must include backfilled host_count")
	assert.Equal(t, 3, network.ActiveHostCount, "CreateNetwork return value must include backfilled active_host_count")

	// Re-read to confirm persistence.
	var hostCount, activeCount int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT host_count, active_host_count FROM networks WHERE id = $1`, network.ID,
	).Scan(&hostCount, &activeCount))

	assert.Equal(t, 4, hostCount, "all four in-range hosts counted")
	assert.Equal(t, 3, activeCount, "only three up hosts counted as active")
}

// TestUpdateNetwork_RecountsHostsForNewCIDR verifies that moving a network to
// a different CIDR replaces host_count and active_host_count with the counts
// for the new range, both in the return value and in the stored row.
func TestUpdateNetwork_RecountsHostsForNewCIDR(t *testing.T) {
	database, cleanup := setupTestDB(t)
	// t.Cleanup, not defer: cleanups run after deferred calls and need the open connection.
	t.Cleanup(cleanup)

	ctx := context.Background()

	const (
		oldCIDR     = "172.30.78.0/24"
		newCIDR     = "172.30.79.0/24"
		networkName = "recount-on-update-test"
	)

	// Clean slate: leftover networks or hosts from a prior failed run.
	_, _ = database.ExecContext(ctx,
		`DELETE FROM networks WHERE name = $1 OR cidr::text IN ($2, $3)`, networkName, oldCIDR, newCIDR)
	_, _ = database.ExecContext(ctx,
		`DELETE FROM hosts WHERE ip_address <<= $1::inet OR ip_address <<= $2::inet`, oldCIDR, newCIDR)

	// Old range: two hosts, both up. New range: three hosts, one up.
	_, err := database.ExecContext(ctx, `
		INSERT INTO hosts (ip_address, status)
		VALUES ('172.30.78.1', 'up'),
		       ('172.30.78.2', 'up'),
		       ('172.30.79.1', 'up'),
		       ('172.30.79.2', 'down'),
		       ('172.30.79.3', 'down')
	`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM hosts WHERE ip_address <<= $1::inet OR ip_address <<= $2::inet`, oldCIDR, newCIDR)
	})

	svc := NewNetworkService(database)
	network, err := svc.CreateNetwork(ctx, networkName, oldCIDR, "", "tcp", true, true, "")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM networks WHERE id = $1`, network.ID)
	})
	require.Equal(t, 2, network.HostCount, "precondition: old range counted on create")

	updated, err := svc.UpdateNetwork(ctx, network.ID, networkName, newCIDR, "", "tcp", true, true, nil)
	require.NoError(t, err)

	assert.Equal(t, 3, updated.HostCount, "UpdateNetwork return value must count the new range")
	assert.Equal(t, 1, updated.ActiveHostCount, "UpdateNetwork return value must count the new range's up hosts")

	var hostCount, activeCount int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT host_count, active_host_count FROM networks WHERE id = $1`, network.ID,
	).Scan(&hostCount, &activeCount))
	assert.Equal(t, 3, hostCount, "stored host_count must count the new range")
	assert.Equal(t, 1, activeCount, "stored active_host_count must count the new range's up hosts")
}

// TestUpdateNetwork_DuplicateCIDRIsConflict verifies that moving a network
// onto a CIDR another network already uses is reported as a conflict.
func TestUpdateNetwork_DuplicateCIDRIsConflict(t *testing.T) {
	database, cleanup := setupTestDB(t)
	// t.Cleanup, not defer: cleanups run after deferred calls and need the open connection.
	t.Cleanup(cleanup)

	ctx := context.Background()

	const (
		cidrA = "172.30.80.0/24"
		cidrB = "172.30.81.0/24"
	)

	_, _ = database.ExecContext(ctx,
		`DELETE FROM networks WHERE name LIKE 'dup-cidr-test-%' OR cidr::text IN ($1, $2)`, cidrA, cidrB)

	svc := NewNetworkService(database)
	a, err := svc.CreateNetwork(ctx, "dup-cidr-test-a", cidrA, "", "tcp", true, true, "")
	require.NoError(t, err)
	b, err := svc.CreateNetwork(ctx, "dup-cidr-test-b", cidrB, "", "tcp", true, true, "")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM networks WHERE id IN ($1, $2)`, a.ID, b.ID)
	})

	_, err = svc.UpdateNetwork(ctx, b.ID, "dup-cidr-test-b", cidrA, "", "tcp", true, true, nil)
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), "duplicate cidr must be a conflict, got %v", err)
}
