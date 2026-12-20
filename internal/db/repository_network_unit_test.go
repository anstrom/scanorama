package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// The statements the repository must send, pinned in full.
const wantGetNetworkSQL = `
	SELECT id, name, cidr, description, discovery_method, is_active, scan_enabled, last_discovery,
	last_scan, scan_interval_seconds, scan_ports, scan_type, host_count, active_host_count,
	created_at, updated_at, created_by FROM networks WHERE id
	= $1`

const wantGlobalExclusionsSQL = `
	SELECT id, network_id, excluded_cidr::text, reason, enabled, created_at, updated_at, created_by FROM
	network_exclusions WHERE network_id IS NULL AND enabled = true ORDER BY excluded_cidr`

const wantNetworkExclusionsSQL = `
	SELECT id, network_id, excluded_cidr::text, reason, enabled, created_at, updated_at, created_by FROM
	network_exclusions WHERE network_id = $1 AND enabled = true ORDER BY excluded_cidr`

const wantApplicableExclusionsSQL = `
	SELECT DISTINCT e.excluded_cidr::text FROM network_exclusions e LEFT JOIN networks n ON n.id =
	e.network_id WHERE e.enabled = true AND ($2 OR e.network_id IS NULL OR n.cidr && ANY($1::cidr[]))`

const wantInsertExclusionSQL = `
	INSERT INTO network_exclusions ( network_id, excluded_cidr, reason, enabled ) VALUES ( $1, $2, $3,
	true ) RETURNING id, network_id, excluded_cidr::text, reason, enabled, created_at, updated_at,
	created_by`

const wantDeleteExclusionSQL = `
	DELETE FROM network_exclusions WHERE id = $1`

const wantNetworkStatsSQL = `
	SELECT COUNT(*) as total_networks, COUNT(*) FILTER (WHERE is_active = true) as active_networks,
	COUNT(*) FILTER (WHERE scan_enabled = true) as scan_enabled_networks FROM networks`

const wantHostCountsSQL = `
	SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 'up') FROM hosts WHERE retired_at IS NULL`

const wantExclusionStatsSQL = `
	SELECT COUNT(*) as total_exclusions, COUNT(*) FILTER (WHERE network_id IS NULL) as
	global_exclusions, COUNT(*) FILTER (WHERE network_id IS NOT NULL) as network_exclusions FROM
	network_exclusions WHERE enabled = true`

const wantNetworkLockSQL = "SELECT 1 FROM networks WHERE id = $1 AND cidr = $2::cidr FOR NO KEY UPDATE"
const wantHostLockSQL = "LOCK TABLE hosts IN SHARE MODE"

const wantInsertNetworkSQL = `
	INSERT INTO networks ( name, cidr, description, discovery_method, is_active, scan_enabled,
	host_count, active_host_count )
	SELECT $1, $2::cidr, $3, $4, $5, $6, counts.total, counts.active
	FROM (SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 'up') FROM hosts WHERE retired_at IS NULL
	AND ip_address <<= $2::cidr) AS counts(total, active)
	RETURNING id, name, cidr, description, discovery_method, is_active,
	scan_enabled, last_discovery, last_scan, scan_interval_seconds, scan_ports, scan_type, host_count,
	active_host_count, created_at, updated_at, created_by`

const wantUpdateNetworkSQL = `
	UPDATE networks SET name = $2, cidr = $3, description = $4, discovery_method = $5, is_active = $6,
	scan_enabled = $7, (host_count, active_host_count) = (SELECT COUNT(*),
	COUNT(*) FILTER (WHERE status = 'up') FROM hosts WHERE retired_at IS NULL AND ip_address <<= $3::cidr),
	updated_at = NOW() WHERE id = $1 RETURNING id, name, cidr, description, discovery_method, is_active,
	scan_enabled, last_discovery, last_scan, scan_interval_seconds, scan_ports, scan_type, host_count,
	active_host_count, created_at, updated_at,
	created_by`

const wantDeleteNetworkSQL = `
	DELETE FROM networks WHERE id = $1`

const wantListNetworksSQL = `
	SELECT id, name, cidr, description, discovery_method, is_active, scan_enabled, last_discovery,
	last_scan, scan_interval_seconds, scan_ports, scan_type, host_count, active_host_count,
	created_at, updated_at, created_by FROM networks`

const wantSearchNetworksSQL = `
	SELECT id, name, cidr, description, discovery_method, is_active, scan_enabled, last_discovery,
	last_scan, scan_interval_seconds, scan_ports, scan_type, host_count, active_host_count,
	created_at, updated_at, created_by FROM networks WHERE
	name ILIKE $1 OR cidr::text ILIKE $1 ORDER BY name LIMIT $2`

var (
	networkCols = []string{
		"id", "name", "cidr", "description", "discovery_method", "is_active", "scan_enabled",
		"last_discovery", "last_scan", "scan_interval_seconds", "scan_ports", "scan_type", "host_count",
		"active_host_count",
		"created_at", "updated_at", "created_by",
	}
	exclusionCols = []string{
		"id", "network_id", "excluded_cidr", "reason", "enabled", "created_at", "updated_at", "created_by",
	}
	errNetworkRepo = errors.New("connection reset")
)

func networkRepoRow(id uuid.UUID, name, cidr string) []driver.Value {
	now := time.Now()
	return []driver.Value{id.String(), name, cidr, nil, "ping", true, true, nil, nil, 3600, "22,80",
		"connect", 4, 3, now, now, nil}
}

func exclusionRow(id uuid.UUID, networkID *uuid.UUID, cidr string) []driver.Value {
	now := time.Now()
	var owner driver.Value
	if networkID != nil {
		owner = networkID.String()
	}
	return []driver.Value{id.String(), owner, cidr, nil, true, now, now, nil}
}

func TestNetworkRepository_GetNetwork(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	id := uuid.New()

	mock.ExpectQuery(exactSQL(wantGetNetworkSQL)).WithArgs(id).
		WillReturnRows(sqlmock.NewRows(networkCols).AddRow(networkRepoRow(id, "office", "10.0.0.0/24")...))
	got, err := repo.GetNetwork(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, id, got.ID)
	assert.Equal(t, "office", got.Name)
	assert.Equal(t, 4, got.HostCount)
	assert.Equal(t, 3, got.ActiveHostCount)

	mock.ExpectQuery(exactSQL(wantGetNetworkSQL)).WillReturnError(sql.ErrNoRows)
	_, err = repo.GetNetwork(context.Background(), id)
	assert.True(t, apierrors.IsNotFound(err), "a missing network is a not-found error, got %v", err)

	mock.ExpectQuery(exactSQL(wantGetNetworkSQL)).WillReturnError(errNetworkRepo)
	_, err = repo.GetNetwork(context.Background(), id)
	require.ErrorIs(t, err, errNetworkRepo)
	assert.False(t, apierrors.IsNotFound(err))

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_ListExclusions(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	networkID := uuid.New()

	mock.ExpectQuery(exactSQL(wantGlobalExclusionsSQL)).
		WillReturnRows(sqlmock.NewRows(exclusionCols).AddRow(exclusionRow(uuid.New(), nil, "10.0.0.1/32")...))
	global, err := repo.ListExclusions(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, global, 1)
	assert.Nil(t, global[0].NetworkID)
	assert.Equal(t, "10.0.0.1/32", global[0].ExcludedCIDR)

	mock.ExpectQuery(exactSQL(wantNetworkExclusionsSQL)).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows(exclusionCols).AddRow(exclusionRow(uuid.New(), &networkID,
			"10.0.0.9/32")...))
	scoped, err := repo.ListExclusions(context.Background(), &networkID)
	require.NoError(t, err)
	require.Len(t, scoped, 1)
	require.NotNil(t, scoped[0].NetworkID)
	assert.Equal(t, networkID, *scoped[0].NetworkID)

	mock.ExpectQuery(exactSQL(wantGlobalExclusionsSQL)).WillReturnError(errNetworkRepo)
	_, err = repo.ListExclusions(context.Background(), nil)
	require.ErrorIs(t, err, errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_ApplicableExclusions(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)

	// Hostnames are dropped and CIDRs lose their host bits before the cast.
	mock.ExpectQuery(exactSQL(wantApplicableExclusionsSQL)).
		WithArgs(pq.Array([]string{"10.0.1.0/24", "10.0.9.9/32"}), false).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).
			AddRow("10.0.1.250/32").AddRow("10.0.1.128/28"))
	got, err := repo.ApplicableExclusions(context.Background(), []string{"10.0.1.7/24", "10.0.9.9"})
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.1.250/32", "10.0.1.128/28"}, got.Strings())

	// A hostname may resolve into any network, so every exclusion applies.
	mock.ExpectQuery(exactSQL(wantApplicableExclusionsSQL)).
		WithArgs(pq.Array([]string{"10.0.9.9/32"}), true).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("10.0.1.250/32"))
	_, err = repo.ApplicableExclusions(context.Background(), []string{"10.0.9.9", "host.example"})
	require.NoError(t, err)

	mock.ExpectQuery(exactSQL(wantApplicableExclusionsSQL)).WillReturnError(errNetworkRepo)
	_, err = repo.ApplicableExclusions(context.Background(), []string{"10.0.1.0/24"})
	require.ErrorIs(t, err, errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_InsertExclusion(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	networkID, id := uuid.New(), uuid.New()

	mock.ExpectQuery(exactSQL(wantInsertExclusionSQL)).WithArgs(&networkID, "10.0.0.9/32", "printer").
		WillReturnRows(sqlmock.NewRows(exclusionCols).AddRow(exclusionRow(id, &networkID, "10.0.0.9/32")...))
	got, err := repo.InsertExclusion(context.Background(), &networkID, "10.0.0.9/32", "printer")
	require.NoError(t, err)
	assert.Equal(t, id, got.ID)
	assert.True(t, got.Enabled)

	mock.ExpectQuery(exactSQL(wantInsertExclusionSQL)).WillReturnError(errNetworkRepo)
	_, err = repo.InsertExclusion(context.Background(), nil, "10.0.0.9/32", "")
	require.ErrorIs(t, err, errNetworkRepo)

	// #1281: an unparseable cidr is a validation error, not a 500.
	mock.ExpectQuery(exactSQL(wantInsertExclusionSQL)).
		WillReturnError(&pq.Error{Code: "22P02", Message: `invalid cidr value: "10.0.0.9/24"`})
	_, err = repo.InsertExclusion(context.Background(), nil, "10.0.0.9/24", "")
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "got %v", err)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_DeleteExclusion(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	id := uuid.New()

	mock.ExpectExec(exactSQL(wantDeleteExclusionSQL)).WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.DeleteExclusion(context.Background(), id))

	mock.ExpectExec(exactSQL(wantDeleteExclusionSQL)).WillReturnResult(sqlmock.NewResult(0, 0))
	err := repo.DeleteExclusion(context.Background(), id)
	assert.True(t, apierrors.IsNotFound(err), "an unknown ID is a not-found error, got %v", err)

	mock.ExpectExec(exactSQL(wantDeleteExclusionSQL)).WillReturnError(errNetworkRepo)
	require.ErrorIs(t, repo.DeleteExclusion(context.Background(), id), errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_Stats(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(exactSQL(wantNetworkStatsSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"total_networks", "active_networks", "scan_enabled_networks"}).
			AddRow(5, 4, 3))
	mock.ExpectQuery(exactSQL(wantHostCountsSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count", "count"}).AddRow(40, 31))
	mock.ExpectQuery(exactSQL(wantExclusionStatsSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"total_exclusions", "global_exclusions", "network_exclusions"}).
			AddRow(7, 2, 5))

	got, err := NewNetworkRepository(database).Stats(context.Background())

	require.NoError(t, err)
	assert.Equal(t, &NetworkStats{
		TotalNetworks: 5, ActiveNetworks: 4, ScanEnabledNetworks: 3,
		TotalHosts: 40, ActiveHosts: 31,
		TotalExclusions: 7, GlobalExclusions: 2, NetworkExclusions: 5,
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Each of the three queries behind Stats can fail on its own.
func TestNetworkRepository_Stats_Errors(t *testing.T) {
	for failAt := range 3 {
		database, mock := newMockDB(t)
		steps := []func() *sqlmock.ExpectedQuery{
			func() *sqlmock.ExpectedQuery { return mock.ExpectQuery(exactSQL(wantNetworkStatsSQL)) },
			func() *sqlmock.ExpectedQuery { return mock.ExpectQuery(exactSQL(wantHostCountsSQL)) },
			func() *sqlmock.ExpectedQuery { return mock.ExpectQuery(exactSQL(wantExclusionStatsSQL)) },
		}
		rows := []*sqlmock.Rows{
			sqlmock.NewRows([]string{"total_networks", "active_networks",
				"scan_enabled_networks"}).AddRow(1, 1, 1),
			sqlmock.NewRows([]string{"count", "count"}).AddRow(1, 1),
		}
		for i := range failAt {
			steps[i]().WillReturnRows(rows[i])
		}
		steps[failAt]().WillReturnError(errNetworkRepo)

		got, err := NewNetworkRepository(database).Stats(context.Background())

		require.ErrorIs(t, err, errNetworkRepo, "query %d", failAt)
		assert.Nil(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func expectNewRange(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec(exactSQL(wantHostLockSQL)).WillReturnResult(sqlmock.NewResult(0, 0))
}

func expectExistingRange(mock sqlmock.Sqlmock, id uuid.UUID) {
	mock.ExpectBegin()
	mock.ExpectQuery(exactSQL(wantNetworkLockSQL)).WithArgs(id, "10.1.0.0/16").
		WillReturnRows(sqlmock.NewRows([]string{"matched"}).AddRow(1))
}

func TestNetworkRepository_InsertNetwork(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	id := uuid.New()
	expectNewRange(mock)

	mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).
		WithArgs("office", "10.0.0.0/24", "main site", "arp", true, false).
		WillReturnRows(sqlmock.NewRows(networkCols).AddRow(networkRepoRow(id, "office", "10.0.0.0/24")...))
	mock.ExpectCommit()

	got, err := repo.InsertNetwork(context.Background(), "office", "10.0.0.0/24", "main site", "arp", true, false)

	require.NoError(t, err)
	assert.Equal(t, id, got.ID)
	assert.Equal(t, 4, got.HostCount)
	assert.Equal(t, 3, got.ActiveHostCount)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_InsertNetwork_Errors(t *testing.T) {
	ctx := context.Background()

	t.Run("insert", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNewRange(mock)
		mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).WillReturnError(errNetworkRepo)
		mock.ExpectRollback()

		_, err := NewNetworkRepository(database).InsertNetwork(ctx, "office", "10.0.0.0/24", "", "ping",
			true, true)

		require.ErrorIs(t, err, errNetworkRepo)
		assert.Contains(t, err.Error(), "insert network")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// The API turns this into 409; a raw driver error would surface as 500.
	t.Run("duplicate name or CIDR", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNewRange(mock)
		mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).WillReturnError(&pq.Error{Code: "23505"})
		mock.ExpectRollback()

		_, err := NewNetworkRepository(database).InsertNetwork(ctx, "office", "10.0.0.0/24", "", "ping",
			true, true)

		assert.True(t, apierrors.IsConflict(err), "a duplicate is a conflict, got %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// #1281: a value the column can't parse is the client's fault, so the API
	// answers 400 without the driver text.
	t.Run("unparseable value", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNewRange(mock)
		mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).
			WillReturnError(&pq.Error{Code: "22P02", Message: `invalid cidr value: "10.0.0.5/24"`})
		mock.ExpectRollback()

		_, err := NewNetworkRepository(database).InsertNetwork(ctx, "office", "10.0.0.5/24", "", "ping",
			true, true)

		assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "got %v", err)
		assert.NotContains(t, err.Error(), "invalid cidr value")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestNetworkWriteTransactionErrors(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	for _, stage := range []string{"begin", "row lock", "table lock", "commit"} {
		t.Run(stage, func(t *testing.T) {
			database, mock := newMockDB(t)
			switch stage {
			case "begin":
				mock.ExpectBegin().WillReturnError(errNetworkRepo)
			case "row lock":
				mock.ExpectBegin()
				mock.ExpectQuery(exactSQL(wantNetworkLockSQL)).WillReturnError(errNetworkRepo)
				mock.ExpectRollback()
			case "table lock":
				mock.ExpectBegin()
				mock.ExpectQuery(exactSQL(wantNetworkLockSQL)).
					WillReturnRows(sqlmock.NewRows([]string{"matched"}))
				mock.ExpectExec(exactSQL(wantHostLockSQL)).WillReturnError(errNetworkRepo)
				mock.ExpectRollback()
			case "commit":
				expectExistingRange(mock, id)
				mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).
					WillReturnRows(sqlmock.NewRows(networkCols).AddRow(networkRepoRow(id, "lab", "10.1.0.0/16")...))
				mock.ExpectCommit().WillReturnError(errNetworkRepo)
			}
			got, err := NewNetworkRepository(database).UpdateNetwork(
				ctx, id, "lab", "10.1.0.0/16", "", "tcp", true, true)
			require.ErrorIs(t, err, errNetworkRepo)
			assert.Nil(t, got)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestNetworkRepository_UpdateNetwork(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	ctx := context.Background()
	id := uuid.New()
	update := func() (*Network, error) {
		return repo.UpdateNetwork(ctx, id, "lab", "10.1.0.0/16", "moved", "tcp", false, true)
	}

	expectExistingRange(mock, id)
	mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).
		WithArgs(id, "lab", "10.1.0.0/16", "moved", "tcp", false, true).
		WillReturnRows(sqlmock.NewRows(networkCols).AddRow(networkRepoRow(id, "lab", "10.1.0.0/16")...))
	mock.ExpectCommit()
	got, err := update()
	require.NoError(t, err)
	assert.Equal(t, "lab", got.Name)

	expectExistingRange(mock, id)
	mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	_, err = update()
	assert.True(t, apierrors.IsNotFound(err), "an unknown ID is a not-found error, got %v", err)

	expectExistingRange(mock, id)
	mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).WillReturnError(&pq.Error{Code: "23505"})
	mock.ExpectRollback()
	_, err = update()
	assert.True(t, apierrors.IsConflict(err), "a duplicate name or CIDR is a conflict, got %v", err)

	expectExistingRange(mock, id)
	mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).WillReturnError(errNetworkRepo)
	mock.ExpectRollback()
	_, err = update()
	require.ErrorIs(t, err, errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_DeleteNetwork(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	id := uuid.New()

	mock.ExpectExec(exactSQL(wantDeleteNetworkSQL)).WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.DeleteNetwork(context.Background(), id))

	mock.ExpectExec(exactSQL(wantDeleteNetworkSQL)).WillReturnResult(sqlmock.NewResult(0, 0))
	err := repo.DeleteNetwork(context.Background(), id)
	assert.True(t, apierrors.IsNotFound(err), "an unknown ID is a not-found error, got %v", err)

	mock.ExpectExec(exactSQL(wantDeleteNetworkSQL)).WillReturnError(errNetworkRepo)
	require.ErrorIs(t, repo.DeleteNetwork(context.Background(), id), errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_ListNetworks(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)

	mock.ExpectQuery(exactSQL(wantListNetworksSQL + " ORDER BY name")).
		WillReturnRows(sqlmock.NewRows(networkCols).
			AddRow(networkRepoRow(uuid.New(), "a", "10.0.0.0/24")...).
			AddRow(networkRepoRow(uuid.New(), "b", "10.0.1.0/24")...))
	all, err := repo.ListNetworks(context.Background(), false)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "a", all[0].Name)
	assert.Equal(t, net.IPv4(10, 0, 0, 0).String(), all[0].CIDR.IP.String())

	mock.ExpectQuery(exactSQL(wantListNetworksSQL + " WHERE is_active = true ORDER BY name")).
		WillReturnRows(sqlmock.NewRows(networkCols))
	active, err := repo.ListNetworks(context.Background(), true)
	require.NoError(t, err)
	assert.Empty(t, active)

	mock.ExpectQuery(exactSQL(wantListNetworksSQL + " ORDER BY name")).WillReturnError(errNetworkRepo)
	_, err = repo.ListNetworks(context.Background(), false)
	require.ErrorIs(t, err, errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_SearchNetworks(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)

	mock.ExpectQuery(exactSQL(wantSearchNetworksSQL)).WithArgs("%off%", 5).
		WillReturnRows(sqlmock.NewRows(networkCols).AddRow(networkRepoRow(uuid.New(), "office", "10.0.0.0/24")...))
	got, err := repo.SearchNetworks(context.Background(), "off", 5)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "office", got[0].Name)

	// No match is an empty list, not nil: the result is JSON-encoded.
	mock.ExpectQuery(exactSQL(wantSearchNetworksSQL)).WillReturnRows(sqlmock.NewRows(networkCols))
	none, err := repo.SearchNetworks(context.Background(), "zzz", 5)
	require.NoError(t, err)
	assert.NotNil(t, none)
	assert.Empty(t, none)

	mock.ExpectQuery(exactSQL(wantSearchNetworksSQL)).WillReturnError(errNetworkRepo)
	_, err = repo.SearchNetworks(context.Background(), "off", 5)
	require.ErrorIs(t, err, errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}
