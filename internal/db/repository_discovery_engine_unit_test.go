package db

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The statements the repository must send, pinned in full.
const wantSaveDiscoveryJobSQL = `
	INSERT INTO discovery_jobs (id, network_id, network, method, status, created_at, completed_at,
	hosts_discovered, hosts_responsive, error_message, unprivileged)
	VALUES ($1, COALESCE($2::uuid, (SELECT id FROM networks WHERE cidr = $3::cidr)),
	$3, $4, $5, $6, $7, $8, $9, $10, $11)
	ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status, completed_at = EXCLUDED.completed_at,
	hosts_discovered = EXCLUDED.hosts_discovered, hosts_responsive = EXCLUDED.hosts_responsive,
	error_message = EXCLUDED.error_message, unprivileged = EXCLUDED.unprivileged
	WHERE discovery_jobs.status = 'running'`

const wantUpdateDiscoveredHostSQL = `
	UPDATE hosts SET status = $2, discovery_method = $3, last_seen = GREATEST(last_seen, clock_timestamp()),
	discovery_count =
	COALESCE(discovery_count, 0) + 1, vendor = COALESCE($4, vendor), mac_address = COALESCE($5::macaddr,
	mac_address), timeout_count = 0, response_time_ms = CASE WHEN $6::integer IS NOT NULL THEN
	$6::integer ELSE response_time_ms END, response_time_min_ms = CASE WHEN $6::integer IS NOT NULL THEN
	LEAST(COALESCE(response_time_min_ms, $6::integer), $6::integer) ELSE response_time_min_ms END,
	response_time_max_ms = CASE WHEN $6::integer IS NOT NULL THEN
	GREATEST(COALESCE(response_time_max_ms, $6::integer), $6::integer) ELSE response_time_max_ms END,
	response_time_avg_ms = CASE WHEN $6::integer IS NOT NULL THEN (COALESCE(response_time_avg_ms, 0) *
	COALESCE(discovery_count, 0) + $6::integer) / (COALESCE(discovery_count, 0) + 1) ELSE
	response_time_avg_ms END WHERE ip_address = $1 AND retired_at IS NULL
	AND host($1::inet)::inet=$1 AND NOT EXISTS (SELECT 1 FROM host_address_review WHERE address=$1)
	AND NOT EXISTS (SELECT 1 FROM hosts prior WHERE prior.ip_address >>= $1::inet
		AND host(prior.ip_address)::inet=$1
		AND prior.retired_at >= (SELECT COALESCE(started_at,created_at) FROM discovery_jobs WHERE id=$7))
	AND ($5::macaddr IS NULL OR mac_address = $5::macaddr OR (mac_address IS NULL AND device_id IS NULL))`

const wantInsertDiscoveredHostSQL = `
	INSERT INTO hosts (ip_address, status, discovery_method, first_seen, last_seen, discovery_count,
	vendor, mac_address, response_time_ms, response_time_min_ms, response_time_max_ms,
	response_time_avg_ms) SELECT $1, $2, $3, NOW(), NOW(), 1, $4, $5::macaddr, $6, $6, $6, $6
	WHERE host($1::inet)::inet=$1 AND NOT EXISTS (SELECT 1 FROM host_address_review WHERE address=$1)
	AND NOT EXISTS (SELECT 1 FROM hosts prior WHERE prior.ip_address >>= $1::inet
		AND host(prior.ip_address)::inet=$1
		AND prior.retired_at >= (SELECT COALESCE(started_at,created_at) FROM discovery_jobs WHERE id=$7))`

func TestDiscoveryRepository_SaveDiscoveryJob(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	_, ipnet, err := net.ParseCIDR("10.0.0.0/24")
	require.NoError(t, err)
	job := &DiscoveryJob{
		ID: uuid.New(), Network: NetworkAddr{IPNet: *ipnet}, Method: "ping",
		Status: DiscoveryJobStatusRunning, CreatedAt: time.Now(), HostsDiscovered: 7, HostsResponsive: 5,
	}
	dbErr := errors.New("connection reset")

	mock.ExpectExec(exactSQL(wantSaveDiscoveryJobSQL)).
		WithArgs(job.ID, job.NetworkID, "10.0.0.0/24", "ping", DiscoveryJobStatusRunning,
			job.CreatedAt, job.CompletedAt, 7, 5, nil, false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.SaveDiscoveryJob(context.Background(), job))

	reason := "nmap exited with status 1"
	job.Status = DiscoveryJobStatusFailed
	job.ErrorMessage = &reason
	mock.ExpectExec(exactSQL(wantSaveDiscoveryJobSQL)).
		WithArgs(job.ID, job.NetworkID, "10.0.0.0/24", "ping", DiscoveryJobStatusFailed,
			job.CreatedAt, job.CompletedAt, 7, 5, &reason, false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.SaveDiscoveryJob(context.Background(), job), "a failed job stores its reason")

	job.Unprivileged = true
	mock.ExpectExec(exactSQL(wantSaveDiscoveryJobSQL)).
		WithArgs(job.ID, job.NetworkID, "10.0.0.0/24", "ping", DiscoveryJobStatusFailed,
			job.CreatedAt, job.CompletedAt, 7, 5, &reason, true).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.SaveDiscoveryJob(context.Background(), job), "an unprivileged run is recorded")

	mock.ExpectExec("INSERT INTO discovery_jobs").WillReturnError(dbErr)
	require.ErrorIs(t, repo.SaveDiscoveryJob(context.Background(), job), dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryRepository_DiscoveryJobStatus(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	id := uuid.New()
	done := time.Now().UTC().Truncate(time.Second)

	mock.ExpectQuery("SELECT status, completed_at FROM discovery_jobs WHERE id = \\$1").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"status", "completed_at"}).AddRow(DiscoveryJobStatusCompleted, done))
	status, completedAt, err := repo.DiscoveryJobStatus(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, DiscoveryJobStatusCompleted, status)
	require.NotNil(t, completedAt)
	assert.True(t, done.Equal(*completedAt))

	// The caller polls until the job row appears, so a missing row must be
	// recognizable.
	mock.ExpectQuery("FROM discovery_jobs WHERE id").WillReturnError(sql.ErrNoRows)
	_, _, err = repo.DiscoveryJobStatus(context.Background(), id)
	require.ErrorIs(t, err, sql.ErrNoRows)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryRepository_HostExistsByIP(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	dbErr := errors.New("connection reset")
	const query = "SELECT id FROM hosts WHERE ip_address = \\$1 AND retired_at IS NULL"

	mock.ExpectQuery(query).WithArgs("10.0.0.5").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New().String()))
	exists, err := repo.HostExistsByIP(context.Background(), "10.0.0.5")
	require.NoError(t, err)
	assert.True(t, exists)

	mock.ExpectQuery(query).WillReturnError(sql.ErrNoRows)
	exists, err = repo.HostExistsByIP(context.Background(), "10.0.0.6")
	require.NoError(t, err)
	assert.False(t, exists)

	mock.ExpectQuery(query).WillReturnError(dbErr)
	_, err = repo.HostExistsByIP(context.Background(), "10.0.0.7")
	require.ErrorIs(t, err, dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

// Unmeasured values go to the database as NULL so COALESCE and the CASE
// expressions keep what is already stored.
func TestDiscoveryRepository_UpdateDiscoveredHost(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	query := exactSQL(wantUpdateDiscoveredHostSQL)

	mock.ExpectExec(query).
		WithArgs("10.0.0.5", "up", "arp", "Acme", "aa:bb:cc:dd:ee:ff", 12, uuid.Nil).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.UpdateDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress: "10.0.0.5", Status: "up", Method: "arp",
		Vendor: "Acme", MACAddress: "aa:bb:cc:dd:ee:ff", ResponseTimeMS: 12,
	}))

	mock.ExpectExec(query).
		WithArgs("10.0.0.6", "up", "ping", nil, nil, nil, uuid.Nil).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.UpdateDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress: "10.0.0.6", Status: "up", Method: "ping",
	}))

	dbErr := errors.New("invalid input syntax for type macaddr")
	mock.ExpectExec(query).WillReturnError(dbErr)
	require.ErrorIs(t, repo.UpdateDiscoveredHost(context.Background(), &DiscoveredHost{IPAddress: "10.0.0.7"}), dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryRepository_InsertDiscoveredHost(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	dbErr := errors.New("duplicate key")
	query := exactSQL(wantInsertDiscoveredHostSQL)

	mock.ExpectExec(query).
		WithArgs("10.0.0.5", "up", "ping", nil, nil, 3, uuid.Nil).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.InsertDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress: "10.0.0.5", Status: "up", Method: "ping", ResponseTimeMS: 3,
	}))

	mock.ExpectExec(query).WillReturnError(dbErr)
	require.ErrorIs(t, repo.InsertDiscoveredHost(context.Background(), &DiscoveredHost{IPAddress: "10.0.0.5"}), dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryRepository_CountRunningDiscoveryJobs(t *testing.T) {
	t.Run("returns the count", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM discovery_jobs WHERE status = \$1`).
			WithArgs(DiscoveryJobStatusRunning).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

		n, err := NewDiscoveryRepository(db).CountRunningDiscoveryJobs(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 2, n)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("database error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).WillReturnError(errors.New("boom"))

		_, err := NewDiscoveryRepository(db).CountRunningDiscoveryJobs(context.Background())
		require.Error(t, err)
	})
}
