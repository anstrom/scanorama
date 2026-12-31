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
		WITH target AS MATERIALIZED (
			SELECT COALESCE($2::uuid, (SELECT id FROM networks WHERE cidr = $3::cidr)) AS id
		), locked_networks AS MATERIALIZED (
			SELECT id FROM networks WHERE id = (SELECT id FROM target)
				OR id = (SELECT network_id FROM discovery_jobs WHERE id = $1)
			ORDER BY id FOR NO KEY UPDATE
		)
		INSERT INTO discovery_jobs (id, network_id, network, method, status, created_at, completed_at,
			hosts_discovered, hosts_responsive, error_message, unprivileged, remote)
		SELECT $1, target.id, $3, $4, $5, $6::timestamptz, $7::timestamptz,
		       $8::integer, $9::integer, $10, $11::boolean, $12::boolean FROM target
		WHERE (SELECT count(*) FROM locked_networks) >= 0
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			completed_at = EXCLUDED.completed_at,
			hosts_discovered = EXCLUDED.hosts_discovered,
			hosts_responsive = EXCLUDED.hosts_responsive,
			error_message = EXCLUDED.error_message,
			unprivileged = EXCLUDED.unprivileged
		WHERE discovery_jobs.status = 'running'`

const wantUpdateDiscoveredHostSQL = `
	UPDATE hosts SET status = $2, discovery_method = $3, last_seen = NOW(), discovery_count =
	COALESCE(discovery_count, 0) + 1, vendor = CASE WHEN $5::macaddr IS NOT NULL
	AND $5::macaddr IS DISTINCT FROM mac_address THEN $4
				ELSE COALESCE(NULLIF($4, 'Randomized MAC'), vendor, $4) END,
	device_type_evidence = CASE
		WHEN device_type_source = 'confirmed' AND mac_address = $5::macaddr
		 AND vendor <> $4 AND vendor = convert_from(convert_to($4::text, 'UTF8'), 'LATIN1')
		 AND jsonb_typeof(device_type_evidence) = 'array'
		THEN (SELECT COALESCE(jsonb_agg(CASE
			WHEN item->>'source' = 'vendor' AND item->>'detail' = vendor
			THEN jsonb_set(item, '{detail}', to_jsonb($4::text))
			ELSE item END ORDER BY pos), '[]'::jsonb)
			FROM jsonb_array_elements(device_type_evidence) WITH ORDINALITY AS entries(item, pos))
		ELSE device_type_evidence END,
	mac_address = COALESCE($5::macaddr,
	mac_address), mac_source = CASE WHEN $5::macaddr IS NULL THEN mac_source
				WHEN mac_address = $5::macaddr AND mac_source = 'interface' THEN mac_source
				ELSE $8::varchar END,
	timeout_count = 0,
	last_observed_at = GREATEST(hosts.last_observed_at, CASE WHEN $7::boolean THEN NOW() END),
	last_unobserved_seen_at = CASE WHEN hosts.last_unobserved_seen_at <=
	GREATEST(hosts.last_observed_at, CASE WHEN $7::boolean THEN NOW() END)
	THEN NULL ELSE hosts.last_unobserved_seen_at END,
	response_time_ms = COALESCE($6::integer, response_time_ms),
	response_time_min_ms = LEAST(response_time_min_ms, $6::integer),
	response_time_max_ms = GREATEST(response_time_max_ms, $6::integer),
	response_time_count = response_time_count + CASE WHEN $6::integer IS NULL THEN 0 ELSE 1 END,
	response_time_sum_ms = response_time_sum_ms + COALESCE($6::integer, 0),
	response_time_avg_ms = CASE WHEN $6::integer IS NULL THEN response_time_avg_ms
	ELSE ROUND((response_time_sum_ms + $6::integer)::numeric / (response_time_count + 1)) END
	WHERE ip_address = $1 AND NOT ip_vacated`

const wantInsertDiscoveredHostSQL = `
	INSERT INTO hosts (ip_address, status, discovery_method, first_seen, last_seen, discovery_count,
	vendor, mac_address, mac_source, response_time_ms, response_time_min_ms, response_time_max_ms,
	response_time_avg_ms, response_time_count, response_time_sum_ms, last_observed_at)
	VALUES ($1, $2, $3, NOW(), NOW(), 1, $4, $5::macaddr,
	CASE WHEN $5::macaddr IS NOT NULL THEN $8::varchar END, $6, $6, $6, $6,
	CASE WHEN $6::integer IS NULL THEN 0 ELSE 1 END, COALESCE($6::integer, 0),
	CASE WHEN $7::boolean THEN NOW() END)`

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
			job.CreatedAt, job.CompletedAt, 7, 5, nil, false, false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.SaveDiscoveryJob(context.Background(), job))

	reason := "nmap exited with status 1"
	job.Status = DiscoveryJobStatusFailed
	job.ErrorMessage = &reason
	mock.ExpectExec(exactSQL(wantSaveDiscoveryJobSQL)).
		WithArgs(job.ID, job.NetworkID, "10.0.0.0/24", "ping", DiscoveryJobStatusFailed,
			job.CreatedAt, job.CompletedAt, 7, 5, &reason, false, false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.SaveDiscoveryJob(context.Background(), job), "a failed job stores its reason")

	job.Unprivileged = true
	mock.ExpectExec(exactSQL(wantSaveDiscoveryJobSQL)).
		WithArgs(job.ID, job.NetworkID, "10.0.0.0/24", "ping", DiscoveryJobStatusFailed,
			job.CreatedAt, job.CompletedAt, 7, 5, &reason, true, false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.SaveDiscoveryJob(context.Background(), job), "an unprivileged run is recorded")

	job.Remote = true
	mock.ExpectExec(exactSQL(wantSaveDiscoveryJobSQL)).
		WithArgs(job.ID, job.NetworkID, "10.0.0.0/24", "ping", DiscoveryJobStatusFailed,
			job.CreatedAt, job.CompletedAt, 7, 5, &reason, true, true).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.SaveDiscoveryJob(context.Background(), job), "a remote run is recorded")

	mock.ExpectExec("INSERT INTO discovery_jobs").WillReturnError(dbErr)
	require.ErrorIs(t, repo.SaveDiscoveryJob(context.Background(), job), dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryRepository_MarkDiscoveryJobStarted(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	id, at := uuid.New(), time.Now()
	query := exactSQL(`UPDATE discovery_jobs SET started_at = $2 WHERE id = $1 AND status = 'running'`)

	mock.ExpectExec(query).WithArgs(id, at).WillReturnResult(sqlmock.NewResult(0, 1))
	started, err := repo.MarkDiscoveryJobStarted(context.Background(), id, at)
	require.NoError(t, err)
	assert.True(t, started)

	mock.ExpectExec(query).WillReturnResult(sqlmock.NewResult(0, 0))
	started, err = repo.MarkDiscoveryJobStarted(context.Background(), id, at)
	require.NoError(t, err)
	assert.False(t, started, "a job that is not running is left alone")

	dbErr := errors.New("connection reset")
	mock.ExpectExec(query).WillReturnError(dbErr)
	_, err = repo.MarkDiscoveryJobStarted(context.Background(), id, at)
	require.ErrorIs(t, err, dbErr)

	mock.ExpectExec(query).WillReturnResult(sqlmock.NewErrorResult(dbErr))
	_, err = repo.MarkDiscoveryJobStarted(context.Background(), id, at)
	require.ErrorIs(t, err, dbErr)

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
	const query = "SELECT id FROM hosts WHERE ip_address = \\$1 AND NOT ip_vacated"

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
		WithArgs("10.0.0.5", "up", "arp", "Acme", "aa:bb:cc:dd:ee:ff", 12, true, MACSourceARP).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.UpdateDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress: "10.0.0.5", Status: "up", Method: "arp",
		Vendor: "Acme", MACAddress: "aa:bb:cc:dd:ee:ff", ResponseTimeMS: 12,
	}))

	mock.ExpectExec(query).
		WithArgs("10.0.0.6", "up", "ping", nil, nil, nil, true, MACSourceARP).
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
		WithArgs("10.0.0.5", "up", "ping", nil, nil, 3, true, MACSourceARP).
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
