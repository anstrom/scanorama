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
