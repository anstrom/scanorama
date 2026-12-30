//go:build integration

package services

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

// newRetentionTestDB returns a migrated database of the test's own. The limits
// decide what is deleted, so a test must not set them in the shared one.
func newRetentionTestDB(ctx context.Context, t *testing.T) *db.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	server, err := helpers.GetAvailableDatabase()
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	cfg := db.Config{
		Host: server.Host, Port: server.Port, Database: server.Database, Username: server.Username,
		Password: server.Password, SSLMode: server.SSLMode, MaxOpenConns: 2, MaxIdleConns: 2,
		ConnMaxLifetime: time.Minute, ConnMaxIdleTime: time.Minute,
	}
	admin, err := db.Connect(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	cfg.Database = fmt.Sprintf("scanorama_test_retention_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(cfg.Database))
	require.NoError(t, err)
	t.Cleanup(func() { helpers.DropScratchDatabase(admin, cfg.Database, t.Logf) })
	database, err := db.ConnectAndMigrate(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// TestRetentionPurge_SavedSettings runs the cleanup with the limits as stored
// in the settings table: 0 keeps everything, and saved limits apply at once.
func TestRetentionPurge_SavedSettings(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	database := newRetentionTestDB(ctx, t)
	settings := db.NewSettingsRepository(database)
	others := func() []db.Setting {
		t.Helper()
		all, err := settings.ListSettings(ctx)
		require.NoError(t, err)
		return slices.DeleteFunc(all, func(s db.Setting) bool {
			return s.Key == SettingAutoPurgeDays || s.Key == SettingMaxScanHistory
		})
	}
	before := others()
	require.NotEmpty(t, before)

	host := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '127.42.0.1', 'up')`, host)
	require.NoError(t, err)
	for _, days := range []int{40, 20, 10, 5} {
		job := uuid.New()
		_, err := database.ExecContext(ctx, `
			INSERT INTO scan_jobs (id, status, created_at, started_at, completed_at)
			SELECT $1, 'completed', at, at, at FROM (SELECT NOW() - make_interval(days => $2::int) AS at) a`, job, days)
		require.NoError(t, err)
		require.NoError(t, db.NewScanJobRepository(database).RecordHostTiming(ctx, job, host, 20000, 100))
	}

	service := NewRetentionService(db.NewRetentionRepository(database), settings, slog.New(slog.DiscardHandler))
	for _, step := range []struct {
		days, scans string
		want        int
	}{{"0", "0", 4}, {"30", "0", 3}, {"0", "2", 2}, {"7", "2", 1}, {"1", "0", 0}} {
		require.NoError(t, settings.SetSetting(ctx, SettingAutoPurgeDays, step.days))
		require.NoError(t, settings.SetSetting(ctx, SettingMaxScanHistory, step.scans))
		require.NoError(t, service.Purge(ctx))
		var left int
		require.NoError(t, database.GetContext(ctx, &left,
			`SELECT COUNT(*) FROM host_scan_timings WHERE host_id = $1`, host))
		assert.Equal(t, step.want, left, "days %s, scans %s", step.days, step.scans)
		require.NoError(t, database.GetContext(ctx, &left, `SELECT COUNT(*) FROM scan_jobs`))
		assert.Equal(t, step.want, left, "emptied scans go too")
		got, err := db.NewHostRepository(database).GetHost(ctx, host)
		require.NoError(t, err)
		assert.True(t, got.SlowScan)
	}
	assert.Equal(t, before, others(), "a cleanup leaves other settings alone")
}

// TestRetentionPurge_Default365DaysCoversEventsAndScans verifies a freshly
// migrated database defaults to 365 days and purges expired scans, timeout
// events, evaluated status events, discovery jobs, and webhook delivery logs
// while keeping recent rows and protected records.
func TestRetentionPurge_Default365DaysCoversEventsAndScans(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	database := newRetentionTestDB(ctx, t)
	settings := db.NewSettingsRepository(database)

	days, err := settings.GetIntSetting(ctx, SettingAutoPurgeDays)
	require.NoError(t, err)
	assert.Equal(t, 365, days)

	host := uuid.New()
	netID := uuid.New()
	epID := uuid.New()
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '192.0.2.70'::inet, 'up')`, host)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx,
		`INSERT INTO networks (id, name, cidr) VALUES ($1, 'lab', '192.0.2.0/24'::cidr)`, netID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx,
		`INSERT INTO webhook_endpoints (id, url, secret, events, enabled)
		 VALUES ($1, 'https://hooks.example.test/e2e', 'secret', ARRAY['host.offline'], true)`, epID)
	require.NoError(t, err)

	// Old (>365d) and recent (10d) discovery jobs, timeout/status events, webhook logs.
	_, err = database.ExecContext(ctx, `INSERT INTO discovery_jobs
		(network_id, network, method, status, created_at, started_at, completed_at) VALUES
		($1, '192.0.2.0/24'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '400 days', NOW() - INTERVAL '400 days', NOW() - INTERVAL '400 days'),
		($1, '192.0.2.0/24'::cidr, 'ping', 'completed',
			NOW() - INTERVAL '10 days', NOW() - INTERVAL '10 days', NOW() - INTERVAL '10 days')`, netID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO host_timeout_events (host_id, source, recorded_at) VALUES
		($1, 'scan', NOW() - INTERVAL '400 days'),
		($1, 'scan', NOW() - INTERVAL '10 days')`, host)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO host_status_events
		(host_id, from_status, to_status, changed_at, source, alert_evaluated_at) VALUES
		($1, 'up', 'gone', NOW() - INTERVAL '400 days', 'discovery', NOW() - INTERVAL '400 days'),
		($1, 'gone', 'up', NOW() - INTERVAL '400 days', 'discovery', NULL),
		($1, 'up', 'gone', NOW() - INTERVAL '10 days',  'discovery', NOW() - INTERVAL '10 days')`, host)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO webhook_delivery_log
		(endpoint_id, event_type, payload, status_code, attempt_count, delivered_at, created_at) VALUES
		($1, 'host.offline', '{}'::jsonb, 200, 1, NOW() - INTERVAL '400 days', NOW() - INTERVAL '400 days'),
		($1, 'host.offline', '{}'::jsonb, 200, 1, NOW() - INTERVAL '10 days',  NOW() - INTERVAL '10 days')`, epID)
	require.NoError(t, err)

	service := NewRetentionService(db.NewRetentionRepository(database), settings, slog.New(slog.DiscardHandler))
	require.NoError(t, service.Purge(ctx))

	count := func(table string) int {
		var n int
		require.NoError(t, database.GetContext(ctx, &n, `SELECT COUNT(*) FROM `+table))
		return n
	}
	assert.Equal(t, 1, count("discovery_jobs"))
	assert.Equal(t, 1, count("host_timeout_events"))
	assert.Equal(t, 2, count("host_status_events")) // 1 recent + 1 pending alert
	assert.Equal(t, 1, count("webhook_delivery_log"))
}
