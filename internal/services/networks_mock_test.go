// Package services provides sqlmock-based unit tests for NetworkService DB methods.
// These tests exercise the SQL-dependent methods without requiring a live PostgreSQL
// instance by using github.com/DATA-DOG/go-sqlmock together with sqlx.
package services

import (
	"context"
	"database/sql"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// newMockService creates a NetworkService backed by a go-sqlmock database.
// The returned mock allows callers to set expectations; the cleanup function
// closes the underlying connection.
func newMockService(t *testing.T) (*NetworkService, sqlmock.Sqlmock, func()) {
	t.Helper()

	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err, "sqlmock.New should succeed")

	wrappedDB := &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	svc := NewNetworkService(wrappedDB)

	cleanup := func() {
		_ = sqlDB.Close()
	}

	return svc, mock, cleanup
}

// networkColumns is the ordered list of columns returned by network SELECT queries.
var networkColumns = []string{
	"id", "name", "cidr", "description", "discovery_method",
	"is_active", "scan_enabled", "last_discovery", "last_scan",
	"scan_interval_seconds", "scan_ports", "scan_type", "gateway_ip", "host_count", "active_host_count",
	"created_at", "updated_at", "created_by",
}

// =============================================================================
// DeleteNetwork
// =============================================================================

func TestNetworkService_DeleteNetwork_Success(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()
	reloader := &mockScheduleReloader{}
	svc.WithScheduler(reloader)

	mock.ExpectExec(`DELETE FROM networks WHERE id = \$1`).
		WithArgs(id).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := svc.DeleteNetwork(context.Background(), id)
	assert.NoError(t, err)
	assert.Equal(t, 1, reloader.calls)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_DeleteNetwork_NotFound(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()
	reloader := &mockScheduleReloader{}
	svc.WithScheduler(reloader)

	mock.ExpectExec(`DELETE FROM networks WHERE id = \$1`).
		WithArgs(id).
		WillReturnResult(sqlmock.NewResult(0, 0)) // zero rows affected → not found

	err := svc.DeleteNetwork(context.Background(), id)
	assert.Error(t, err, "should error when no row is deleted")
	assert.Contains(t, err.Error(), id.String())
	assert.Zero(t, reloader.calls)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_DeleteNetwork_DBError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()

	mock.ExpectExec(`DELETE FROM networks WHERE id = \$1`).
		WithArgs(id).
		WillReturnError(sql.ErrConnDone)

	err := svc.DeleteNetwork(context.Background(), id)
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// CreateNetwork — validation-only paths (no DB call needed)
// =============================================================================

func TestNetworkService_CreateNetwork_InvalidCIDR(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	_, err := svc.CreateNetwork(
		context.Background(),
		"net-1", "not-a-cidr", "desc", "ping", true, true, "",
	)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid CIDR")
	// No DB expectations should have been set or triggered.
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_CreateNetwork_InvalidMethod(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	_, err := svc.CreateNetwork(
		context.Background(),
		"net-1", "10.0.0.0/8", "desc", "invalid-method", true, true, "",
	)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid discovery method")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_CreateNetwork_ValidMethodsAccepted(t *testing.T) {
	// method is what the caller sends, stored what reaches the database.
	validMethods := map[string]string{
		"ping": "ping", "tcp": "tcp", "arp": "arp", "icmp": "icmp", "dns": "dns",
		"tcp_connect": "tcp", // alias (#1282)
	}

	for method, stored := range validMethods {
		t.Run(method, func(t *testing.T) {
			svc, mock, cleanup := newMockService(t)
			defer cleanup()

			id := uuid.New()
			now := time.Now().UTC()

			// Expect the INSERT … RETURNING query.
			expectNetworkCountTx(mock)
			mock.ExpectQuery(`INSERT INTO networks`).
				WithArgs(
					"net-1",
					"10.0.0.0/8",
					"desc",
					stored,
					true,
					true,
					"",
				).
				WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
					id, "net-1", "10.0.0.0/8", "desc", stored,
					true, true, nil, nil, 3600, "22,80", "connect", nil, 0, 0, now, now, nil,
				))

			// Expect the backfill UPDATE … RETURNING query that runs right
			// after the INSERT to populate host_count from existing hosts.
			mock.ExpectQuery(`UPDATE networks`).
				WithArgs("10.0.0.0/8", id).
				WillReturnRows(sqlmock.NewRows(
					[]string{"host_count", "active_host_count", "updated_at"},
				).AddRow(0, 0, now))
			mock.ExpectCommit()

			network, err := svc.CreateNetwork(
				context.Background(),
				"net-1", "10.0.0.0/8", "desc", method, true, true, "",
			)

			assert.NoError(t, err)
			assert.NotNil(t, network)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// #1281: the cidr column rejects host bits, so the service stores the network
// address instead of failing the insert.
func TestNetworkService_CreateNetwork_StoresNetworkAddress(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()
	now := time.Now().UTC()

	expectNetworkCountTx(mock)
	mock.ExpectQuery(`INSERT INTO networks`).
		WithArgs("lab", "10.123.0.0/24", "", "ping", true, true, "").
		WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
			id, "lab", "10.123.0.0/24", "", "ping",
			true, true, nil, nil, 3600, "22,80", "connect", nil, 0, 0, now, now, nil,
		))
	mock.ExpectQuery(`UPDATE networks`).
		WithArgs("10.123.0.0/24", id).
		WillReturnRows(sqlmock.NewRows(
			[]string{"host_count", "active_host_count", "updated_at"},
		).AddRow(0, 0, now))
	mock.ExpectCommit()

	_, err := svc.CreateNetwork(context.Background(), "lab", "10.123.0.5/24", "", "ping", true, true, "")

	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// UpdateNetwork — validation-only paths
// =============================================================================

func TestNetworkService_UpdateNetwork_InvalidCIDR(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	_, err := svc.UpdateNetwork(
		context.Background(),
		uuid.New(), "net-1", "bad-cidr", "desc", "ping", true, true, nil,
	)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid CIDR")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// #1281: CreateNetwork refuses a single host, so UpdateNetwork must too.
func TestNetworkService_UpdateNetwork_SingleHost(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	_, err := svc.UpdateNetwork(
		context.Background(),
		uuid.New(), "net-1", "10.0.0.5/32", "desc", "ping", true, true, nil,
	)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "single host")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_UpdateNetwork_InvalidMethod(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	_, err := svc.UpdateNetwork(
		context.Background(),
		uuid.New(), "net-1", "192.168.0.0/24", "desc", "nmap", true, true, nil,
	)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid discovery method")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// GetNetworkByID
// =============================================================================

func TestNetworkService_GetNetworkByID_NotFound(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()

	// sqlx.GetContext executes a SELECT and expects exactly one row.
	// Returning ErrNoRows causes GetContext to surface sql.ErrNoRows which the
	// service translates to a "not found" error.
	mock.ExpectQuery(`SELECT`).
		WithArgs(id).
		WillReturnError(sql.ErrNoRows)

	_, err := svc.GetNetworkByID(context.Background(), id)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), id.String())
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkByID_DBError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()

	mock.ExpectQuery(`SELECT`).
		WithArgs(id).
		WillReturnError(sql.ErrConnDone)

	_, err := svc.GetNetworkByID(context.Background(), id)
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkByID_Success(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()
	exID := uuid.New()
	now := time.Now().UTC()
	reason := "link-local"

	mock.ExpectQuery(`SELECT[\s\S]*FROM networks[\s\S]*WHERE id = \$1`).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
			id, "net-1", "10.0.0.0/8", "desc", "ping",
			true, true, nil, nil, 3600, "22,80", "connect", nil, 0, 0, now, now, nil,
		))
	mock.ExpectQuery(`SELECT`).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows(exclusionColumns).AddRow(
			exID, id, "10.1.0.0/16", &reason, true, now, now, nil,
		))

	result, err := svc.GetNetworkByID(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, id, result.Network.ID)
	assert.Equal(t, "net-1", result.Network.Name)
	require.Len(t, result.Exclusions, 1)
	assert.Equal(t, "10.1.0.0/16", result.Exclusions[0].ExcludedCIDR)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkByID_ExclusionFetchError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT[\s\S]*FROM networks`).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
			id, "net-1", "10.0.0.0/8", "desc", "ping",
			true, true, nil, nil, 3600, "22,80", "connect", nil, 0, 0, now, now, nil,
		))
	mock.ExpectQuery(`SELECT`).
		WithArgs(id).
		WillReturnError(sql.ErrConnDone)

	result, err := svc.GetNetworkByID(context.Background(), id)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "failed to get exclusions for network")
	assert.ErrorIs(t, err, sql.ErrConnDone)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// normalizeCIDR — comprehensive edge cases beyond what networks_test.go has
// =============================================================================

func TestNormalizeCIDR_AdditionalCases(t *testing.T) {
	svc := &NetworkService{}

	tests := []struct {
		name        string
		input       string
		wantOutput  string
		wantErr     bool
		errContains string
	}{
		{
			name:       "loopback IP becomes /32",
			input:      "127.0.0.1",
			wantOutput: "127.0.0.1/32",
		},
		{
			name:       "zero CIDR prefix",
			input:      "0.0.0.0/0",
			wantOutput: "0.0.0.0/0",
		},
		{
			name:       "host CIDR /32 remains unchanged",
			input:      "10.0.0.1/32",
			wantOutput: "10.0.0.1/32",
		},
		{
			name:       "IPv6 loopback becomes /128",
			input:      "::1",
			wantOutput: "::1/128",
		},
		{
			name:       "IPv6 CIDR /128 unchanged",
			input:      "::1/128",
			wantOutput: "::1/128",
		},
		{
			name:        "hostname is rejected",
			input:       "example.com",
			wantErr:     true,
			errContains: "invalid CIDR or IP address",
		},
		{
			name:       "CIDR with host bits set is still valid CIDR",
			input:      "192.168.1.5/24",
			wantOutput: "192.168.1.5/24", // Go's net.ParseCIDR accepts this
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := svc.normalizeCIDR(tt.input)
			if tt.wantErr {
				assert.Error(t, err)
				if tt.errContains != "" {
					assert.Contains(t, err.Error(), tt.errContains)
				}
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantOutput, got)
			}
		})
	}
}

// =============================================================================
// AddExclusion — normalizeCIDR validation path (no DB call on bad CIDR)
// =============================================================================

func TestNetworkService_AddExclusion_InvalidCIDR(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	netID := uuid.New()
	_, err := svc.AddExclusion(context.Background(), &netID, "not-valid", "reason")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid CIDR or IP address")
	// No DB call should have been made.
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_AddExclusion_ValidIPNoDBCallOnInsertError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	netID := uuid.New()

	mock.ExpectQuery(`INSERT INTO network_exclusions`).
		WillReturnError(sql.ErrConnDone)

	_, err := svc.AddExclusion(context.Background(), &netID, "192.168.1.0/24", "test reason")

	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// RemoveExclusion
// =============================================================================

func TestNetworkService_RemoveExclusion_Success(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	exclusionID := uuid.New()

	mock.ExpectExec(`DELETE FROM network_exclusions WHERE id = \$1`).
		WithArgs(exclusionID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := svc.RemoveExclusion(context.Background(), exclusionID)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_RemoveExclusion_NotFound(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	exclusionID := uuid.New()

	mock.ExpectExec(`DELETE FROM network_exclusions WHERE id = \$1`).
		WithArgs(exclusionID).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err := svc.RemoveExclusion(context.Background(), exclusionID)
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_RemoveExclusion_DBError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	exclusionID := uuid.New()

	mock.ExpectExec(`DELETE FROM network_exclusions WHERE id = \$1`).
		WithArgs(exclusionID).
		WillReturnError(sql.ErrConnDone)

	err := svc.RemoveExclusion(context.Background(), exclusionID)
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// GetGlobalExclusions
// =============================================================================

func TestNetworkService_GetGlobalExclusions_Empty(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(exclusionColumns))

	exclusions, err := svc.GetGlobalExclusions(context.Background())
	require.NoError(t, err)
	assert.Empty(t, exclusions)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetGlobalExclusions_WithRows(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	exID := uuid.New()
	now := time.Now().UTC()
	reason := "test range"

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(exclusionColumns).AddRow(
			exID, nil, "10.255.255.0/24", &reason, true, now, now, nil,
		))

	exclusions, err := svc.GetGlobalExclusions(context.Background())
	require.NoError(t, err)
	require.Len(t, exclusions, 1)
	assert.Equal(t, "10.255.255.0/24", exclusions[0].ExcludedCIDR)
	assert.Nil(t, exclusions[0].NetworkID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetGlobalExclusions_DBError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnError(sql.ErrConnDone)

	_, err := svc.GetGlobalExclusions(context.Background())
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// GetNetworkExclusions  (delegates to getNetworkExclusions with non-nil ID)
// =============================================================================

func TestNetworkService_GetNetworkExclusions_Success(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	netID := uuid.New()
	exID := uuid.New()
	now := time.Now().UTC()
	reason := "link-local"

	mock.ExpectQuery(`SELECT`).
		WithArgs(netID).
		WillReturnRows(sqlmock.NewRows(exclusionColumns).AddRow(
			exID, netID, "169.254.0.0/16", &reason, true, now, now, nil,
		))

	exclusions, err := svc.GetNetworkExclusions(context.Background(), netID)
	require.NoError(t, err)
	require.Len(t, exclusions, 1)
	assert.Equal(t, "169.254.0.0/16", exclusions[0].ExcludedCIDR)
	assert.Equal(t, netID, *exclusions[0].NetworkID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkExclusions_Empty(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	netID := uuid.New()

	mock.ExpectQuery(`SELECT`).
		WithArgs(netID).
		WillReturnRows(sqlmock.NewRows(exclusionColumns))
	mock.ExpectQuery(`SELECT EXISTS`).
		WithArgs(netID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	exclusions, err := svc.GetNetworkExclusions(context.Background(), netID)
	require.NoError(t, err)
	assert.Empty(t, exclusions)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkExclusions_DBError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	netID := uuid.New()

	mock.ExpectQuery(`SELECT`).
		WithArgs(netID).
		WillReturnError(sql.ErrConnDone)

	_, err := svc.GetNetworkExclusions(context.Background(), netID)
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// GetNetworkStats
// =============================================================================

var networkStatsColumns = []string{
	"total_networks", "active_networks", "scan_enabled_networks",
}

var hostCountColumns = []string{"total_hosts", "active_hosts"}

var exclusionStatsColumns = []string{
	"total_exclusions", "global_exclusions", "network_exclusions",
}

func TestNetworkService_GetNetworkStats_Success(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(networkStatsColumns).AddRow(5, 3, 2))

	mock.ExpectQuery(`SELECT COUNT\(\*\), COUNT\(\*\) FILTER`).
		WillReturnRows(sqlmock.NewRows(hostCountColumns).AddRow(1024, 512))

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(exclusionStatsColumns).AddRow(10, 4, 6))

	stats, err := svc.GetNetworkStats(context.Background())
	require.NoError(t, err)
	require.NotNil(t, stats)

	assert.Equal(t, NetworkCounts{Total: 5, Active: 3, ScanEnabled: 2}, stats.Networks)
	assert.Equal(t, NetworkHosts{Total: 1024, Active: 512}, stats.Hosts)
	assert.Equal(t, ExclusionCounts{Total: 10, Global: 4, Network: 6}, stats.Exclusions)

	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkStats_NetworkQueryError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnError(sql.ErrConnDone)

	_, err := svc.GetNetworkStats(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get network stats")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkStats_HostQueryError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(networkStatsColumns).AddRow(1, 1, 1))

	mock.ExpectQuery(`SELECT COUNT\(\*\), COUNT\(\*\) FILTER`).
		WillReturnError(sql.ErrConnDone)

	_, err := svc.GetNetworkStats(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get host counts")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkStats_ExclusionQueryError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(networkStatsColumns).AddRow(1, 1, 1))

	mock.ExpectQuery(`SELECT COUNT\(\*\), COUNT\(\*\) FILTER`).
		WillReturnRows(sqlmock.NewRows(hostCountColumns).AddRow(10, 5))

	mock.ExpectQuery(`SELECT`).
		WillReturnError(sql.ErrConnDone)

	_, err := svc.GetNetworkStats(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get exclusion stats")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GetNetworkStats_ZeroValues(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(networkStatsColumns).AddRow(0, 0, 0))

	mock.ExpectQuery(`SELECT COUNT\(\*\), COUNT\(\*\) FILTER`).
		WillReturnRows(sqlmock.NewRows(hostCountColumns).AddRow(0, 0))

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(exclusionStatsColumns).AddRow(0, 0, 0))

	stats, err := svc.GetNetworkStats(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 0, stats.Networks.Total)

	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// ListNetworks
// =============================================================================

func TestNetworkService_ListNetworks_All(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id1, id2 := uuid.New(), uuid.New()
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(networkColumns).
			AddRow(id1, "alpha", "10.0.0.0/8", nil, "ping", true, true, nil, nil, 3600, "22,80", "connect",
				nil, 0, 0, now, now, nil).
			AddRow(id2, "beta", "192.168.0.0/16", nil, "arp", false, false, nil, nil, 3600, "22,80",
				"connect", nil, 0, 0, now, now, nil),
		)

	networks, err := svc.ListNetworks(context.Background(), db.NetworkFilters{})
	require.NoError(t, err)
	require.Len(t, networks, 2)
	assert.Equal(t, "alpha", networks[0].Name)
	assert.Equal(t, "beta", networks[1].Name)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_ListNetworks_ActiveOnly(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id1 := uuid.New()
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(networkColumns).
			AddRow(id1, "alpha", "10.0.0.0/8", nil, "ping", true, true, nil, nil, 3600, "22,80", "connect",
				nil, 5, 3, now, now, nil),
		)

	networks, err := svc.ListNetworks(context.Background(), db.NetworkFilters{ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, networks, 1)
	assert.True(t, networks[0].IsActive)
	assert.Equal(t, 5, networks[0].HostCount)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_ListNetworks_Empty(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(networkColumns))

	networks, err := svc.ListNetworks(context.Background(), db.NetworkFilters{})
	require.NoError(t, err)
	assert.Empty(t, networks)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_ListNetworks_DBError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`SELECT`).
		WillReturnError(sql.ErrConnDone)

	_, err := svc.ListNetworks(context.Background(), db.NetworkFilters{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to list networks")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// UpdateNetwork — success and not-found / db-error cases
// =============================================================================

func expectNetworkUpdateTx(mock sqlmock.Sqlmock) {
	const readCIDR = `SELECT cidr::text FROM networks`
	const original = "198.51.100.0/24"
	mock.ExpectQuery(readCIDR).WillReturnRows(sqlmock.NewRows([]string{"cidr"}).AddRow(original))
	expectNetworkCountTx(mock)
	mock.ExpectQuery(readCIDR + `.*FOR NO KEY UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"cidr"}).AddRow(original))
}

func TestNetworkService_UpdateNetwork_Success(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()
	now := time.Now().UTC()

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(`UPDATE networks`).
		WithArgs(id, "net-updated", "10.0.0.0/8", "new desc", "tcp", true, true, false, "").
		WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
			id, "net-updated", "10.0.0.0/8", "new desc", "tcp",
			true, true, nil, nil, 3600, "22,80", "connect", nil, 0, 0, now, now, nil,
		))
	mock.ExpectCommit()

	network, err := svc.UpdateNetwork(
		context.Background(),
		id, "net-updated", "10.0.0.0/8", "new desc", "tcp", true, true, nil,
	)
	require.NoError(t, err)
	assert.Equal(t, "net-updated", network.Name)
	assert.Equal(t, id, network.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestNetworkService_UpdateNetwork_RecountsHostsForCIDR checks that the UPDATE
// recomputes host_count and active_host_count for the (possibly new) CIDR, and
// that the returned network carries the recomputed counts.
func TestNetworkService_UpdateNetwork_RecountsHostsForCIDR(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()
	now := time.Now().UTC()

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(`UPDATE networks\s+SET[\s\S]*`+
		`host_count = CASE .*? ELSE \(\s*SELECT COUNT\(\*\) FROM hosts `+
		`WHERE NOT ip_vacated AND ip_address <<= \$3::cidr\s*\) END,\s*`+
		`active_host_count = CASE .*? ELSE \(\s*SELECT COUNT\(\*\) FROM hosts\s+`+
		`WHERE NOT ip_vacated AND ip_address <<= \$3::cidr AND status = 'up'\s*\)`).
		WithArgs(id, "net", "10.0.1.0/24", "", "tcp", true, true, false, "").
		WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
			id, "net", "10.0.1.0/24", "", "tcp",
			true, true, nil, nil, 3600, "22,80", "connect", nil, 5, 2, now, now, nil,
		))
	mock.ExpectCommit()

	network, err := svc.UpdateNetwork(context.Background(), id, "net", "10.0.1.0/24", "", "tcp", true, true, nil)
	require.NoError(t, err)
	assert.Equal(t, 5, network.HostCount)
	assert.Equal(t, 2, network.ActiveHostCount)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestNetworkService_UpdateNetwork_WritesScanEnabled checks that scan_enabled
// is written by the UPDATE, separately from is_active.
func TestNetworkService_UpdateNetwork_WritesScanEnabled(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()
	now := time.Now().UTC()

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(`UPDATE networks\s+SET[\s\S]*is_active = \$6,\s*scan_enabled = \$7,`).
		WithArgs(id, "net", "10.0.1.0/24", "", "tcp", true, false, false, "").
		WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
			id, "net", "10.0.1.0/24", "", "tcp",
			true, false, nil, nil, 3600, "22,80", "connect", nil, 0, 0, now, now, nil,
		))
	mock.ExpectCommit()

	network, err := svc.UpdateNetwork(context.Background(), id, "net", "10.0.1.0/24", "", "tcp", true, false, nil)
	require.NoError(t, err)
	assert.True(t, network.IsActive)
	assert.False(t, network.ScanEnabled)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_UpdateNetwork_NotFound(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(`UPDATE networks`).
		WithArgs(id, "net-1", "10.0.0.0/8", "desc", "ping", true, true, false, "").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()

	_, err := svc.UpdateNetwork(
		context.Background(),
		id, "net-1", "10.0.0.0/8", "desc", "ping", true, true, nil,
	)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), id.String())
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestNetworkService_UpdateNetwork_DuplicateIsConflict checks that hitting the
// unique name or cidr constraint is reported as a conflict, not a raw DB error.
func TestNetworkService_UpdateNetwork_DuplicateIsConflict(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(`UPDATE networks`).
		WithArgs(id, "net-1", "10.0.0.0/8", "desc", "ping", true, true, false, "").
		WillReturnError(&pq.Error{Code: pqerror.UniqueViolation, Constraint: "networks_cidr_key"})
	mock.ExpectRollback()

	_, err := svc.UpdateNetwork(
		context.Background(),
		id, "net-1", "10.0.0.0/8", "desc", "ping", true, true, nil,
	)
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), "unique violation must map to a conflict, got %v", err)
	assert.NotContains(t, err.Error(), "networks_cidr_key", "constraint name must not leak to clients")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_UpdateNetwork_DBError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	id := uuid.New()

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(`UPDATE networks`).
		WithArgs(id, "net-1", "10.0.0.0/8", "desc", "ping", true, true, false, "").
		WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()

	_, err := svc.UpdateNetwork(
		context.Background(),
		id, "net-1", "10.0.0.0/8", "desc", "ping", true, true, nil,
	)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "update network")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// =============================================================================
// GenerateTargetsForNetwork
// =============================================================================

// exclusionColumns is the ordered list of columns returned by exclusion SELECT queries.
var exclusionColumns = []string{
	"id", "network_id", "excluded_cidr", "reason", "enabled",
	"created_at", "updated_at", "created_by",
}

// =============================================================================
// ApplicableExclusions
// =============================================================================

func TestNetworkService_ApplicableExclusions(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`FROM network_exclusions e`).
		WithArgs(pq.Array([]string{"10.0.1.5/32"}), false).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("10.0.1.0/28"))

	got, err := svc.ApplicableExclusions(context.Background(), []string{"10.0.1.5"})
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.1.0/28"}, got.Strings())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_ApplicableExclusions_DBError(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectQuery(`FROM network_exclusions e`).WillReturnError(sql.ErrConnDone)

	_, err := svc.ApplicableExclusions(context.Background(), []string{"10.0.1.5"})
	require.ErrorIs(t, err, sql.ErrConnDone)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkService_GatewayIP(t *testing.T) {
	t.Run("create stores the gateway", func(t *testing.T) {
		svc, mock, cleanup := newMockService(t)
		defer cleanup()
		id := uuid.New()
		now := time.Now().UTC()

		expectNetworkCountTx(mock)
		mock.ExpectQuery(`INSERT INTO networks`).
			WithArgs("lab", "192.168.0.0/24", "", "ping", true, true, "10.0.0.1").
			WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
				id, "lab", "192.168.0.0/24", "", "ping",
				true, true, nil, nil, 3600, "22,80", "connect", "10.0.0.1", 0, 0, now, now, nil,
			))
		mock.ExpectQuery(`UPDATE networks`).
			WillReturnRows(sqlmock.NewRows([]string{"host_count", "active_host_count", "updated_at"}).
				AddRow(0, 0, now))
		mock.ExpectCommit()

		network, err := svc.CreateNetwork(context.Background(), "lab", "192.168.0.0/24", "", "ping",
			true, true, "10.0.0.1")

		require.NoError(t, err)
		require.NotNil(t, network.GatewayIP)
		assert.Equal(t, "10.0.0.1", network.GatewayIP.String())
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update replaces the gateway", func(t *testing.T) {
		svc, mock, cleanup := newMockService(t)
		defer cleanup()
		id := uuid.New()
		now := time.Now().UTC()
		gateway := "10.0.0.2"

		expectNetworkUpdateTx(mock)
		mock.ExpectQuery(`UPDATE networks`).
			WithArgs(id, "lab", "192.168.0.0/24", "", "ping", true, true, true, "10.0.0.2").
			WillReturnRows(sqlmock.NewRows(networkColumns).AddRow(
				id, "lab", "192.168.0.0/24", "", "ping",
				true, true, nil, nil, 3600, "22,80", "connect", "10.0.0.2", 0, 0, now, now, nil,
			))
		mock.ExpectCommit()

		network, err := svc.UpdateNetwork(context.Background(), id, "lab", "192.168.0.0/24", "", "ping",
			true, true, &gateway)

		require.NoError(t, err)
		require.NotNil(t, network.GatewayIP)
		assert.Equal(t, "10.0.0.2", network.GatewayIP.String())
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects a gateway that is not an IP address", func(t *testing.T) {
		svc, mock, cleanup := newMockService(t)
		defer cleanup()
		bad := "router"

		_, err := svc.CreateNetwork(context.Background(), "lab", "192.168.0.0/24", "", "ping", true, true, bad)
		require.Error(t, err)
		_, err = svc.UpdateNetwork(context.Background(), uuid.New(), "lab", "192.168.0.0/24", "", "ping",
			true, true, &bad)
		require.Error(t, err)
		assert.NoError(t, mock.ExpectationsWereMet(), "nothing is written")
	})
}
