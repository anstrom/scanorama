package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	scheduledJobCols = []string{
		"id", "name", "type", "cron_expression", "config", "enabled", "last_run", "next_run", "created_at",
	}
	errSchedulerQuery = errors.New("connection reset")
)

// The statements the repository must send, pinned in full.
const wantListScheduledJobsSQL = `
	SELECT id, name, type, cron_expression, config, enabled, last_run, next_run, created_at FROM
	scheduled_jobs ORDER BY created_at DESC`

const wantListEnabledScheduledJobsSQL = `
	SELECT id, name, type, cron_expression, config, enabled, last_run, next_run, created_at FROM
	scheduled_jobs WHERE enabled = true ORDER BY created_at ASC`

const wantInsertScheduledJobSQL = `
	INSERT INTO scheduled_jobs (id, name, type, cron_expression, config, enabled, last_run, next_run,
	created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

const wantScheduledScanHostsSQL = `
	SELECT id, ip_address, hostname, mac_address, vendor, os_family, os_name, os_version, os_confidence,
	os_detected_at, os_method, os_details, discovery_method, response_time_ms, discovery_count,
	ignore_scanning, first_seen, last_seen, status FROM hosts WHERE ignore_scanning = false
    AND exclude_scheduled_scans = false AND ip_vacated = false`

func scheduledJobRow(id uuid.UUID, name string) []driver.Value {
	return []driver.Value{
		id.String(), name, ScheduledJobTypeScan, "0 * * * *", []byte(`{}`), true, nil, nil, time.Now(),
	}
}

func TestSchedulerRepository_ListScheduledJobs(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectQuery(exactSQL(wantListScheduledJobsSQL)).
		WillReturnRows(sqlmock.NewRows(scheduledJobCols).AddRow(scheduledJobRow(id, "nightly")...))

	jobs, err := NewSchedulerRepository(database).ListScheduledJobs(context.Background())

	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, id, jobs[0].ID)
	assert.Equal(t, "nightly", jobs[0].Name)
	assert.Equal(t, "0 * * * *", jobs[0].CronExpression)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSchedulerRepository_ListScheduledJobs_Errors(t *testing.T) {
	t.Run("query", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM scheduled_jobs").WillReturnError(errSchedulerQuery)

		_, err := NewSchedulerRepository(database).ListScheduledJobs(context.Background())

		require.ErrorIs(t, err, errSchedulerQuery)
		assert.Contains(t, err.Error(), "failed to query scheduled jobs")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("iteration", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM scheduled_jobs").
			WillReturnRows(sqlmock.NewRows(scheduledJobCols).
				AddRow(scheduledJobRow(uuid.New(), "a")...).
				AddRow(scheduledJobRow(uuid.New(), "b")...).
				RowError(1, errSchedulerQuery))

		_, err := NewSchedulerRepository(database).ListScheduledJobs(context.Background())

		require.ErrorIs(t, err, errSchedulerQuery)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unreadable row", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM scheduled_jobs").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New().String()))

		jobs, err := NewSchedulerRepository(database).ListScheduledJobs(context.Background())

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to scan scheduled job")
		assert.Nil(t, jobs)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSchedulerRepository_ListEnabledScheduledJobs(t *testing.T) {
	database, mock := newMockDB(t)
	first, second := uuid.New(), uuid.New()
	mock.ExpectQuery(exactSQL(wantListEnabledScheduledJobsSQL)).
		WillReturnRows(sqlmock.NewRows(scheduledJobCols).
			AddRow(scheduledJobRow(first, "a")...).
			AddRow(scheduledJobRow(second, "b")...))

	jobs, skipped, err := NewSchedulerRepository(database).ListEnabledScheduledJobs(context.Background())

	require.NoError(t, err)
	assert.Empty(t, skipped)
	require.Len(t, jobs, 2)
	assert.Equal(t, first, jobs[0].ID)
	assert.Equal(t, second, jobs[1].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

// One unreadable row must not keep the other jobs from being scheduled.
func TestSchedulerRepository_ListEnabledScheduledJobs_SkipsUnreadableRows(t *testing.T) {
	database, mock := newMockDB(t)
	good := uuid.New()
	bad := scheduledJobRow(uuid.New(), "bad")
	bad[0] = "not-a-uuid"
	mock.ExpectQuery("FROM scheduled_jobs").
		WillReturnRows(sqlmock.NewRows(scheduledJobCols).AddRow(bad...).AddRow(scheduledJobRow(good, "good")...))

	jobs, skipped, err := NewSchedulerRepository(database).ListEnabledScheduledJobs(context.Background())

	require.NoError(t, err)
	require.Len(t, skipped, 1)
	assert.Contains(t, skipped[0].Error(), "failed to scan scheduled job")
	require.Len(t, jobs, 1)
	assert.Equal(t, good, jobs[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSchedulerRepository_ListEnabledScheduledJobs_Errors(t *testing.T) {
	t.Run("query", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM scheduled_jobs").WillReturnError(errSchedulerQuery)

		_, _, err := NewSchedulerRepository(database).ListEnabledScheduledJobs(context.Background())

		require.ErrorIs(t, err, errSchedulerQuery)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("iteration keeps the rows read so far", func(t *testing.T) {
		database, mock := newMockDB(t)
		first := uuid.New()
		mock.ExpectQuery("FROM scheduled_jobs").
			WillReturnRows(sqlmock.NewRows(scheduledJobCols).
				AddRow(scheduledJobRow(first, "a")...).
				AddRow(scheduledJobRow(uuid.New(), "b")...).
				RowError(1, errSchedulerQuery))

		jobs, _, err := NewSchedulerRepository(database).ListEnabledScheduledJobs(context.Background())

		require.ErrorIs(t, err, errSchedulerQuery)
		require.Len(t, jobs, 1)
		assert.Equal(t, first, jobs[0].ID)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// wantRecordScheduledJobRunSQL is UpdateScheduledJobRun's statement.
const wantRecordScheduledJobRunSQL = `
	UPDATE scheduled_jobs SET last_run = $1, next_run = CASE WHEN enabled THEN $2::timestamptz END,
	last_run_status = $3::text,
	last_run_duration_ms = $4, last_error = $5, run_count = run_count + 1,
	success_count = success_count + CASE WHEN $3 = 'success' THEN 1 ELSE 0 END,
	error_count = error_count + CASE WHEN $3 = 'failed' THEN 1 ELSE 0 END,
	consecutive_failures = CASE $3 WHEN 'success' THEN 0
	WHEN 'failed' THEN COALESCE(consecutive_failures, 0) + 1
	ELSE COALESCE(consecutive_failures, 0) END
	WHERE id = $6`

func TestSchedulerRepository_JobWrites(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	last, next := time.Now(), time.Now().Add(time.Hour)

	writes := map[string]struct {
		pattern string
		args    []driver.Value
		call    func(*SchedulerRepository) error
	}{
		"insert": {
			pattern: exactSQL(wantInsertScheduledJobSQL),
			args: []driver.Value{
				id, "nightly", ScheduledJobTypeScan, "0 2 * * *", JSONB(`{"k":"v"}`), true, &last, &next, last,
			},
			call: func(r *SchedulerRepository) error {
				return r.InsertScheduledJob(ctx, &ScheduledJob{
					ID: id, Name: "nightly", Type: ScheduledJobTypeScan, CronExpression: "0 2 * * *",
					Config: JSONB(`{"k":"v"}`), Enabled: true, LastRun: &last, NextRun: &next, CreatedAt: last,
				})
			},
		},
		"delete": {
			pattern: exactSQL("DELETE FROM scheduled_jobs WHERE id = $1"),
			args:    []driver.Value{id},
			call:    func(r *SchedulerRepository) error { return r.DeleteScheduledJob(ctx, id) },
		},
		"enable": {
			pattern: exactSQL("UPDATE scheduled_jobs SET enabled = $1 WHERE id = $2"),
			args:    []driver.Value{false, id},
			call:    func(r *SchedulerRepository) error { return r.SetScheduledJobEnabled(ctx, id, false) },
		},
		"record a successful run": {
			pattern: exactSQL(wantRecordScheduledJobRunSQL),
			args:    []driver.Value{last, next, ScheduledRunSuccess, int64(1500), nil, id},
			call: func(r *SchedulerRepository) error {
				return r.UpdateScheduledJobRun(ctx, id, ScheduledJobRun{
					LastRun: last, NextRun: next, Status: ScheduledRunSuccess,
					Duration: 1500 * time.Millisecond, Error: "ignored",
				})
			},
		},
		"record a failed run": {
			pattern: exactSQL(wantRecordScheduledJobRunSQL),
			args:    []driver.Value{last, next, ScheduledRunFailed, int64(20), "2 of 3 host scans failed", id},
			call: func(r *SchedulerRepository) error {
				return r.UpdateScheduledJobRun(ctx, id, ScheduledJobRun{
					LastRun: last, NextRun: next, Status: ScheduledRunFailed,
					Duration: 20 * time.Millisecond, Error: "2 of 3 host scans failed",
				})
			},
		},
		"record a skipped run without a next run": {
			pattern: exactSQL(wantRecordScheduledJobRunSQL),
			args:    []driver.Value{last, nil, ScheduledRunSkipped, int64(0), nil, id},
			call: func(r *SchedulerRepository) error {
				return r.UpdateScheduledJobRun(ctx, id, ScheduledJobRun{LastRun: last, Status: ScheduledRunSkipped})
			},
		},
	}

	for name, w := range writes {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			repo := NewSchedulerRepository(database)

			mock.ExpectExec(w.pattern).WithArgs(w.args...).WillReturnResult(sqlmock.NewResult(0, 1))
			require.NoError(t, w.call(repo))

			mock.ExpectExec(w.pattern).WillReturnError(errSchedulerQuery)
			require.ErrorIs(t, w.call(repo), errSchedulerQuery)

			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSchedulerRepository_HostsForScheduledScan(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSchedulerRepository(database)
	hostCols := []string{
		"id", "ip_address", "hostname", "mac_address", "vendor", "os_family", "os_name", "os_version",
		"os_confidence", "os_detected_at", "os_method", "os_details", "discovery_method",
		"response_time_ms", "discovery_count", "ignore_scanning", "first_seen", "last_seen", "status",
	}
	now := time.Now()

	mock.ExpectQuery(exactSQL(wantScheduledScanHostsSQL+
		" AND status = $1 AND (ip_address <<= $2) ORDER BY last_seen DESC")).
		WithArgs(HostStatusUp, "10.0.0.0/24").
		WillReturnRows(sqlmock.NewRows(hostCols).AddRow(
			uuid.New().String(), "10.0.0.5", nil, nil, nil, nil, nil, nil,
			nil, nil, nil, nil, nil, nil, 1, false, now, now, HostStatusUp,
		))
	hosts, err := repo.HostsForScheduledScan(context.Background(), ScheduledScanFilter{
		LiveHostsOnly: true, Networks: []string{"10.0.0.0/24"},
	})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	assert.Equal(t, "10.0.0.5", hosts[0].IPAddress.String())
	assert.Equal(t, HostStatusUp, hosts[0].Status)

	mock.ExpectQuery("FROM hosts").WillReturnError(errSchedulerQuery)
	_, err = repo.HostsForScheduledScan(context.Background(), ScheduledScanFilter{})
	require.ErrorIs(t, err, errSchedulerQuery)
	assert.Contains(t, err.Error(), "failed to query hosts to scan")

	mock.ExpectQuery("FROM hosts").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("x"))
	_, err = repo.HostsForScheduledScan(context.Background(), ScheduledScanFilter{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to scan host")

	mock.ExpectQuery(exactSQL(wantScheduledScanHostsSQL + " ORDER BY last_seen DESC")).
		WillReturnRows(sqlmock.NewRows(hostCols).
			AddRow(uuid.New().String(), "10.0.0.5", nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil, nil, 1, false, now, now, HostStatusUp).
			AddRow(uuid.New().String(), "10.0.0.6", nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil, nil, 1, false, now, now, HostStatusUp).
			RowError(1, errSchedulerQuery))
	_, err = repo.HostsForScheduledScan(context.Background(), ScheduledScanFilter{})
	require.ErrorIs(t, err, errSchedulerQuery)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSchedulerRepository_NetworkTargets(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSchedulerRepository(database)
	ctx := context.Background()
	id := uuid.New().String()

	mock.ExpectQuery(exactSQL("SELECT cidr::text, discovery_method, is_active FROM networks WHERE id = $1")).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "discovery_method", "is_active"}).
			AddRow("10.0.0.0/24", "arp", true))
	cidr, method, active, err := repo.NetworkDiscoveryTarget(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.0/24", cidr)
	assert.Equal(t, "arp", method)
	assert.True(t, active)

	mock.ExpectQuery(exactSQL("SELECT cidr::text, is_active AND scan_enabled FROM networks WHERE id = $1")).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "allowed"}).AddRow("10.0.0.0/24", false))
	cidr, allowed, err := repo.NetworkScanTarget(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.0/24", cidr)
	assert.False(t, allowed)

	mock.ExpectQuery("FROM networks WHERE id").WillReturnError(sql.ErrNoRows)
	_, _, _, err = repo.NetworkDiscoveryTarget(ctx, id)
	require.ErrorIs(t, err, sql.ErrNoRows)

	mock.ExpectQuery("FROM networks WHERE id").WillReturnError(errSchedulerQuery)
	_, _, err = repo.NetworkScanTarget(ctx, id)
	require.ErrorIs(t, err, errSchedulerQuery)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSchedulerRepository_RegisteredNetworkFlags(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSchedulerRepository(database)
	ctx := context.Background()
	query := exactSQL("SELECT is_active, scan_enabled FROM networks WHERE cidr = network($1::inet)")

	mock.ExpectQuery(query).WithArgs("10.0.0.7/24").
		WillReturnRows(sqlmock.NewRows([]string{"is_active", "scan_enabled"}).AddRow(true, false))
	found, active, scanEnabled, err := repo.RegisteredNetworkFlags(ctx, "10.0.0.7/24")
	require.NoError(t, err)
	assert.True(t, found)
	assert.True(t, active)
	assert.False(t, scanEnabled)

	// A CIDR that is not a registered network is not an error.
	mock.ExpectQuery(query).WillReturnError(sql.ErrNoRows)
	found, _, _, err = repo.RegisteredNetworkFlags(ctx, "192.0.2.0/24")
	require.NoError(t, err)
	assert.False(t, found)

	mock.ExpectQuery(query).WillReturnError(errSchedulerQuery)
	_, _, _, err = repo.RegisteredNetworkFlags(ctx, "10.0.0.0/24")
	require.ErrorIs(t, err, errSchedulerQuery)

	require.NoError(t, mock.ExpectationsWereMet())
}
