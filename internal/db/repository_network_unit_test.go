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
	last_scan, scan_interval_seconds, scan_ports, scan_type, gateway_ip, host_count, active_host_count,
	created_at, updated_at, created_by FROM networks WHERE id
	= $1`

const wantGlobalExclusionsSQL = `
	SELECT id, network_id, excluded_cidr::text, reason, enabled, created_at, updated_at, created_by FROM
	network_exclusions WHERE network_id IS NULL AND enabled = true ORDER BY excluded_cidr`

const wantNetworkExclusionsSQL = `
	SELECT id, network_id, excluded_cidr::text, reason, enabled, created_at, updated_at, created_by FROM
	network_exclusions WHERE network_id = $1 AND enabled = true ORDER BY excluded_cidr`

const wantApplicableUserExclusionsSQL = `
	SELECT DISTINCT e.excluded_cidr::text FROM network_exclusions e LEFT JOIN networks n ON n.id =
	e.network_id WHERE e.enabled = true AND ($2 OR e.network_id IS NULL OR n.cidr && ANY($1::cidr[]))`

const wantInsertExclusionSQL = `
	INSERT INTO network_exclusions ( network_id, excluded_cidr, reason, enabled ) VALUES ( $1, $2, $3,
	true ) RETURNING id, network_id, excluded_cidr::text, reason, enabled, created_at, updated_at,
	created_by`

const wantEnsureExclusionSQL = `
	INSERT INTO network_exclusions (network_id, excluded_cidr, reason, enabled) VALUES ($1, $2, $3, true)
	ON CONFLICT DO NOTHING`

const wantDeleteExclusionSQL = `
	DELETE FROM network_exclusions WHERE id = $1`

const wantNetworkStatsSQL = `
	SELECT COUNT(*) as total_networks, COUNT(*) FILTER (WHERE is_active = true) as active_networks,
	COUNT(*) FILTER (WHERE scan_enabled = true) as scan_enabled_networks FROM networks`

const wantHostCountsSQL = `
	SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 'up') FROM hosts`

const wantExclusionStatsSQL = `
	SELECT COUNT(*) as total_exclusions, COUNT(*) FILTER (WHERE network_id IS NULL) as
	global_exclusions, COUNT(*) FILTER (WHERE network_id IS NOT NULL) as network_exclusions FROM
	network_exclusions WHERE enabled = true`

const wantInsertNetworkSQL = `
	INSERT INTO networks ( name, cidr, description, discovery_method, is_active, scan_enabled, gateway_ip )
	VALUES ( $1, $2, $3, $4, $5, $6, NULLIF($7, '')::inet )
	RETURNING id, name, cidr, description, discovery_method, is_active,
	scan_enabled, last_discovery, last_scan, scan_interval_seconds, scan_ports, scan_type, gateway_ip, host_count,
	active_host_count, created_at, updated_at,
	created_by`

const wantBackfillCountsSQL = `
	UPDATE networks SET host_count = ( SELECT COUNT(*) FROM hosts WHERE NOT ip_vacated AND ip_address <<= $1 ),
	active_host_count = (
		SELECT COUNT(*) FROM hosts WHERE NOT ip_vacated AND ip_address <<= $1 AND status = 'up'
	),
	updated_at = NOW() WHERE id = $2 RETURNING host_count, active_host_count, updated_at`

const wantUpdateNetworkSQL = `
	UPDATE networks SET name = $2, cidr = $3, description = $4, discovery_method = $5, is_active = $6,
	scan_enabled = $7, gateway_ip = CASE WHEN $8 THEN NULLIF($9, '')::inet ELSE gateway_ip END,
	host_count = CASE WHEN cidr = $3::cidr THEN host_count ELSE (
		SELECT COUNT(*) FROM hosts WHERE NOT ip_vacated AND ip_address <<= $3::cidr
	) END,
	active_host_count = CASE WHEN cidr = $3::cidr THEN active_host_count ELSE (
		SELECT COUNT(*) FROM hosts WHERE NOT ip_vacated AND ip_address <<= $3::cidr AND status = 'up'
	) END,
	updated_at = NOW() WHERE id = $1 RETURNING id, name, cidr, description, discovery_method, is_active,
	scan_enabled, last_discovery, last_scan, scan_interval_seconds, scan_ports, scan_type, gateway_ip, host_count,
	active_host_count, created_at, updated_at,
	created_by`

const wantDeleteNetworkSQL = `
	DELETE FROM networks WHERE id = $1`

const wantListNetworksSQL = `
	SELECT id, name, cidr, description, discovery_method, is_active, scan_enabled, last_discovery,
	last_scan, scan_interval_seconds, scan_ports, scan_type, gateway_ip, host_count, active_host_count,
	created_at, updated_at, created_by FROM networks`

const wantSearchNetworksSQL = `
	SELECT id, name, cidr, description, discovery_method, is_active, scan_enabled, last_discovery,
	last_scan, scan_interval_seconds, scan_ports, scan_type, gateway_ip, host_count, active_host_count,
	created_at, updated_at, created_by FROM networks WHERE
	name ILIKE $1 OR cidr::text ILIKE $1 ORDER BY name LIMIT $2`

var (
	networkCols = []string{
		"id", "name", "cidr", "description", "discovery_method", "is_active", "scan_enabled",
		"last_discovery", "last_scan", "scan_interval_seconds", "scan_ports", "scan_type", "gateway_ip", "host_count",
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
		"connect", nil, 4, 3, now, now, nil}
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

func TestNetworkRepository_ApplicableUserExclusions(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)

	// Hostnames are dropped and CIDRs lose their host bits before the cast.
	mock.ExpectQuery(exactSQL(wantApplicableUserExclusionsSQL)).
		WithArgs(pq.Array([]string{"10.0.1.0/24", "10.0.9.9/32"}), false).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).
			AddRow("10.0.1.250/32").AddRow("10.0.1.128/28"))
	got, err := repo.ApplicableUserExclusions(context.Background(), []string{"10.0.1.7/24", "10.0.9.9"})
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.1.250/32", "10.0.1.128/28"}, got.Strings())

	// A hostname may resolve into any network, so every exclusion applies.
	mock.ExpectQuery(exactSQL(wantApplicableUserExclusionsSQL)).
		WithArgs(pq.Array([]string{"10.0.9.9/32"}), true).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("10.0.1.250/32"))
	_, err = repo.ApplicableUserExclusions(context.Background(), []string{"10.0.9.9", "host.example"})
	require.NoError(t, err)

	mock.ExpectQuery(exactSQL(wantApplicableUserExclusionsSQL)).WillReturnError(errNetworkRepo)
	_, err = repo.ApplicableUserExclusions(context.Background(), []string{"10.0.1.0/24"})
	require.ErrorIs(t, err, errNetworkRepo)
	assert.NotContains(t, err.Error(), errNetworkRepo.Error(), "scan records show this error; it hides the driver's")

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

	// #1648: a second active exclusion of the same range is a conflict that
	// names the range.
	mock.ExpectQuery(exactSQL(wantInsertExclusionSQL)).
		WillReturnError(&pq.Error{Code: "23505", Constraint: "idx_network_exclusions_global_unique"})
	_, err = repo.InsertExclusion(context.Background(), nil, "192.0.2.0/24", "")
	assert.True(t, apierrors.IsConflict(err), "got %v", err)
	assert.ErrorContains(t, err, "192.0.2.0/24 is already excluded")

	// #1281: an unparseable cidr is a validation error, not a 500.
	mock.ExpectQuery(exactSQL(wantInsertExclusionSQL)).
		WillReturnError(&pq.Error{Code: "22P02", Message: `invalid cidr value: "10.0.0.9/24"`})
	_, err = repo.InsertExclusion(context.Background(), nil, "10.0.0.9/24", "")
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "got %v", err)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_InTx(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	ctx := context.Background()
	exclude := func(tx *NetworkTx) error {
		_, err := tx.EnsureExclusion(ctx, nil, "192.0.2.9/32", "config")
		return err
	}

	mock.ExpectBegin()
	mock.ExpectExec(exactSQL(wantEnsureExclusionSQL)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.InTx(ctx, false, exclude))

	mock.ExpectBegin()
	mock.ExpectRollback()
	require.ErrorIs(t, repo.InTx(ctx, false, func(*NetworkTx) error { return errNetworkRepo }), errNetworkRepo)

	mock.ExpectBegin()
	mock.ExpectExec(exactSQL(wantEnsureExclusionSQL)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit().WillReturnError(errNetworkRepo)
	require.ErrorIs(t, repo.InTx(ctx, false, exclude), errNetworkRepo)

	mock.ExpectBegin().WillReturnError(errNetworkRepo)
	require.ErrorIs(t, repo.InTx(ctx, false, exclude), errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkTx_EnsureExclusion(t *testing.T) {
	database, mock := newMockDB(t)
	tx := &NetworkTx{tx: database}
	networkID := uuid.New()

	mock.ExpectExec(exactSQL(wantEnsureExclusionSQL)).WithArgs(&networkID, "192.0.2.9/32", "config").
		WillReturnResult(sqlmock.NewResult(0, 1))
	added, err := tx.EnsureExclusion(context.Background(), &networkID, "192.0.2.9/32", "config")
	require.NoError(t, err)
	assert.True(t, added)

	mock.ExpectExec(exactSQL(wantEnsureExclusionSQL)).WillReturnResult(sqlmock.NewResult(0, 0))
	added, err = tx.EnsureExclusion(context.Background(), nil, "192.0.2.9/32", "config")
	require.NoError(t, err)
	assert.False(t, added, "a range that is already excluded is left alone")

	mock.ExpectExec(exactSQL(wantEnsureExclusionSQL)).WillReturnError(errNetworkRepo)
	_, err = tx.EnsureExclusion(context.Background(), nil, "192.0.2.9/32", "config")
	require.ErrorIs(t, err, errNetworkRepo)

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

func expectNetworkCountTx(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec(exactSQL(`SET LOCAL lock_timeout = '500ms'`)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(exactSQL(`LOCK TABLE hosts IN EXCLUSIVE MODE`)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(exactSQL(`SET LOCAL lock_timeout = DEFAULT`)).WillReturnResult(sqlmock.NewResult(0, 0))
}

func expectNetworkUpdateTx(mock sqlmock.Sqlmock) {
	const readCIDR = `SELECT cidr::text FROM networks`
	const original = "198.51.100.0/24"
	mock.ExpectQuery(readCIDR).WillReturnRows(sqlmock.NewRows([]string{"cidr"}).AddRow(original))
	expectNetworkCountTx(mock)
	mock.ExpectQuery(readCIDR + `.*FOR NO KEY UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"cidr"}).AddRow(original))
}

func TestNetworkRepository_InsertNetwork(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	id := uuid.New()
	updated := time.Now().Add(time.Minute).UTC().Truncate(time.Second)

	expectNetworkCountTx(mock)
	mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).
		WithArgs("office", "10.0.0.0/24", "main site", "arp", true, false, "").
		WillReturnRows(sqlmock.NewRows(networkCols).AddRow(networkRepoRow(id, "office", "10.0.0.0/24")...))
	mock.ExpectQuery(exactSQL(wantBackfillCountsSQL)).WithArgs("10.0.0.0/24", id).
		WillReturnRows(sqlmock.NewRows([]string{"host_count", "active_host_count", "updated_at"}).
			AddRow(12, 9, updated))
	mock.ExpectCommit()

	got, err := repo.InsertNetwork(context.Background(), "office", "10.0.0.0/24", "main site", "arp", true, false, "")

	require.NoError(t, err)
	assert.Equal(t, id, got.ID)
	assert.Equal(t, 12, got.HostCount, "host counts come from the backfill, not the insert")
	assert.Equal(t, 9, got.ActiveHostCount)
	assert.True(t, updated.Equal(got.UpdatedAt))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_InsertNetwork_Errors(t *testing.T) {
	ctx := context.Background()

	t.Run("insert", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNetworkCountTx(mock)
		mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).WillReturnError(errNetworkRepo)
		mock.ExpectRollback()

		_, err := NewNetworkRepository(database).InsertNetwork(ctx, "office", "10.0.0.0/24", "", "ping",
			true, true, "")

		require.ErrorIs(t, err, errNetworkRepo)
		assert.Contains(t, err.Error(), "insert network")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// The API turns this into 409; a raw driver error would surface as 500.
	t.Run("duplicate name or CIDR", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNetworkCountTx(mock)
		mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).WillReturnError(&pq.Error{Code: "23505"})
		mock.ExpectRollback()

		_, err := NewNetworkRepository(database).InsertNetwork(ctx, "office", "10.0.0.0/24", "", "ping",
			true, true, "")

		assert.True(t, apierrors.IsConflict(err), "a duplicate is a conflict, got %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// #1281: a value the column can't parse is the client's fault, so the API
	// answers 400 without the driver text.
	t.Run("unparseable value", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNetworkCountTx(mock)
		mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).
			WillReturnError(&pq.Error{Code: "22P02", Message: `invalid cidr value: "10.0.0.5/24"`})
		mock.ExpectRollback()

		_, err := NewNetworkRepository(database).InsertNetwork(ctx, "office", "10.0.0.5/24", "", "ping",
			true, true, "")

		assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "got %v", err)
		assert.NotContains(t, err.Error(), "invalid cidr value")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("backfill", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNetworkCountTx(mock)
		mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).
			WillReturnRows(sqlmock.NewRows(networkCols).AddRow(networkRepoRow(uuid.New(), "office",
				"10.0.0.0/24")...))
		mock.ExpectQuery(exactSQL(wantBackfillCountsSQL)).WillReturnError(errNetworkRepo)
		mock.ExpectRollback()

		_, err := NewNetworkRepository(database).InsertNetwork(ctx, "office", "10.0.0.0/24", "", "ping",
			true, true, "")

		require.ErrorIs(t, err, errNetworkRepo)
		assert.Contains(t, err.Error(), "failed to backfill host counts")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestNetworkRepository_UpdateNetwork(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewNetworkRepository(database)
	ctx := context.Background()
	id := uuid.New()
	update := func() (*Network, error) {
		return repo.UpdateNetwork(ctx, id, "lab", "10.1.0.0/16", "moved", "tcp", false, true, nil)
	}

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).
		WithArgs(id, "lab", "10.1.0.0/16", "moved", "tcp", false, true, false, "").
		WillReturnRows(sqlmock.NewRows(networkCols).AddRow(networkRepoRow(id, "lab", "10.1.0.0/16")...))
	mock.ExpectCommit()
	got, err := update()
	require.NoError(t, err)
	assert.Equal(t, "lab", got.Name)

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	_, err = update()
	assert.True(t, apierrors.IsNotFound(err), "an unknown ID is a not-found error, got %v", err)

	expectNetworkUpdateTx(mock)
	mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).WillReturnError(&pq.Error{Code: "23505"})
	mock.ExpectRollback()
	_, err = update()
	assert.True(t, apierrors.IsConflict(err), "a duplicate name or CIDR is a conflict, got %v", err)

	expectNetworkUpdateTx(mock)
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

	mock.ExpectQuery(exactSQL(wantListNetworksSQL + " ORDER BY name ASC NULLS LAST, name")).
		WillReturnRows(sqlmock.NewRows(networkCols).
			AddRow(networkRepoRow(uuid.New(), "a", "10.0.0.0/24")...).
			AddRow(networkRepoRow(uuid.New(), "b", "10.0.1.0/24")...))
	all, err := repo.ListNetworks(context.Background(), NetworkFilters{})
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "a", all[0].Name)
	assert.Equal(t, net.IPv4(10, 0, 0, 0).String(), all[0].CIDR.IP.String())

	mock.ExpectQuery(exactSQL(wantListNetworksSQL + " WHERE is_active = true ORDER BY name ASC NULLS LAST, name")).
		WillReturnRows(sqlmock.NewRows(networkCols))
	active, err := repo.ListNetworks(context.Background(), NetworkFilters{ActiveOnly: true})
	require.NoError(t, err)
	assert.Empty(t, active)

	mock.ExpectQuery(exactSQL(wantListNetworksSQL + " ORDER BY name ASC NULLS LAST, name")).
		WillReturnError(errNetworkRepo)
	_, err = repo.ListNetworks(context.Background(), NetworkFilters{})
	require.ErrorIs(t, err, errNetworkRepo)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNetworkRepository_ListNetworks_Sort(t *testing.T) {
	tests := []struct {
		name, sortBy, sortOrder, wantOrder string
	}{
		{"cidr ascending by default", "cidr", "", "cidr ASC NULLS LAST, name"},
		{"host count descending", "host_count", "desc", "host_count DESC NULLS LAST, name"},
		{"name descending", "name", "DESC", "name DESC NULLS LAST, name"},
		{"unknown column sorts by name", "cidr; DROP TABLE networks", "asc", "name ASC NULLS LAST, name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database, mock := newMockDB(t)
			mock.ExpectQuery(exactSQL(wantListNetworksSQL + " ORDER BY " + tt.wantOrder)).
				WillReturnRows(sqlmock.NewRows(networkCols))

			_, err := NewNetworkRepository(database).ListNetworks(context.Background(),
				NetworkFilters{SortBy: tt.sortBy, SortOrder: tt.sortOrder})

			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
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

// A network's gateway is written by the insert and update themselves, so a
// failed write never leaves a network without the gateway it was saved with.
func TestNetworkRepository_GatewayIP(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	withGateway := func(gateway driver.Value) []driver.Value {
		row := networkRepoRow(id, "office", "192.168.0.0/24")
		row[12] = gateway // gateway_ip
		return row
	}

	t.Run("insert stores the gateway", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNetworkCountTx(mock)
		mock.ExpectQuery(exactSQL(wantInsertNetworkSQL)).
			WithArgs("office", "192.168.0.0/24", "", "ping", true, true, "10.0.0.1").
			WillReturnRows(sqlmock.NewRows(networkCols).AddRow(withGateway("10.0.0.1")...))
		mock.ExpectQuery(exactSQL(wantBackfillCountsSQL)).
			WillReturnRows(sqlmock.NewRows([]string{"host_count", "active_host_count", "updated_at"}).
				AddRow(0, 0, time.Now()))
		mock.ExpectCommit()

		got, err := NewNetworkRepository(database).InsertNetwork(ctx, "office", "192.168.0.0/24", "", "ping",
			true, true, "10.0.0.1")

		require.NoError(t, err)
		require.NotNil(t, got.GatewayIP)
		assert.Equal(t, "10.0.0.1", got.GatewayIP.String())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update replaces the gateway", func(t *testing.T) {
		database, mock := newMockDB(t)
		gateway := "10.0.0.2"
		expectNetworkUpdateTx(mock)
		mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).
			WithArgs(id, "office", "192.168.0.0/24", "", "ping", true, true, true, "10.0.0.2").
			WillReturnRows(sqlmock.NewRows(networkCols).AddRow(withGateway("10.0.0.2")...))
		mock.ExpectCommit()

		got, err := NewNetworkRepository(database).UpdateNetwork(ctx, id, "office", "192.168.0.0/24", "", "ping",
			true, true, &gateway)

		require.NoError(t, err)
		require.NotNil(t, got.GatewayIP)
		assert.Equal(t, "10.0.0.2", got.GatewayIP.String())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update with an empty gateway clears it", func(t *testing.T) {
		database, mock := newMockDB(t)
		cleared := ""
		expectNetworkUpdateTx(mock)
		mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).
			WithArgs(id, "office", "192.168.0.0/24", "", "ping", true, true, true, "").
			WillReturnRows(sqlmock.NewRows(networkCols).AddRow(withGateway(nil)...))
		mock.ExpectCommit()

		got, err := NewNetworkRepository(database).UpdateNetwork(ctx, id, "office", "192.168.0.0/24", "", "ping",
			true, true, &cleared)

		require.NoError(t, err)
		assert.Nil(t, got.GatewayIP)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update without a gateway keeps the stored one", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNetworkUpdateTx(mock)
		mock.ExpectQuery(exactSQL(wantUpdateNetworkSQL)).
			WithArgs(id, "office", "192.168.0.0/24", "", "ping", true, true, false, "").
			WillReturnRows(sqlmock.NewRows(networkCols).AddRow(withGateway("10.0.0.1")...))
		mock.ExpectCommit()

		got, err := NewNetworkRepository(database).UpdateNetwork(ctx, id, "office", "192.168.0.0/24", "", "ping",
			true, true, nil)

		require.NoError(t, err)
		require.NotNil(t, got.GatewayIP)
		assert.Equal(t, "10.0.0.1", got.GatewayIP.String())
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
