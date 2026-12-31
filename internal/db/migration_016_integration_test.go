//go:build integration

package db

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// migratorThrough015 returns a Migrator with embedded migrations 001 through 015
// so upgrade tests can seed pre-016 state before applying 016_default_retention.
func migratorBefore(t *testing.T, db *DB, before string) *Migrator {
	t.Helper()
	full := NewMigrator(db.DB)
	files, err := full.getMigrationFiles()
	require.NoError(t, err)
	subset := fstest.MapFS{}
	for _, f := range files {
		if f >= before {
			break
		}
		data, err := fs.ReadFile(full.files, f)
		require.NoError(t, err)
		subset[f] = &fstest.MapFile{Data: data}
	}
	return &Migrator{db: db.DB, files: subset}
}

// simulatePre016ReleaseAt015 brings database to migration 015 with the exact
// seeded retention.auto_purge_days = '0' state produced by releases prior to
// this change (where 001_baseline seeded '0' and left it at '0').
func simulatePre016ReleaseAt015(t *testing.T, database *DB) {
	t.Helper()
	ctx := t.Context()
	// Run the immutable baseline and record it as the old migrator did,
	// without applying today's fresh-install defaults or touching settings.
	m := migratorBefore(t, database, "016_")
	content, err := fs.ReadFile(m.files, baselineFile)
	require.NoError(t, err)
	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, createLedger)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, string(content))
	require.NoError(t, err)
	_, err = m.recordAppliedMigration(ctx, tx, baselineFile, "001_baseline",
		m.calculateChecksum(string(content)), nil, nil)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.NoError(t, m.Up(ctx))
	days, err := NewSettingsRepository(database).GetIntSetting(ctx, "retention.auto_purge_days")
	require.NoError(t, err)
	require.Zero(t, days)
}

func TestMigration016_FreshInstallDefaultsTo365Days(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	repo := NewSettingsRepository(database)
	days, err := repo.GetIntSetting(ctx, "retention.auto_purge_days")
	require.NoError(t, err)
	assert.Equal(t, 365, days)

	maxScans, err := repo.GetIntSetting(ctx, "retention.max_scan_history")
	require.NoError(t, err)
	assert.Equal(t, 0, maxScans)

	autoPurge, err := repo.GetSetting(ctx, "retention.auto_purge_days")
	require.NoError(t, err)
	assert.Contains(t, autoPurge.Description, "discovery runs")
	assert.Contains(t, autoPurge.Description, "max_scan_history to 0")

	maxHistory, err := repo.GetSetting(ctx, "retention.max_scan_history")
	require.NoError(t, err)
	assert.Contains(t, maxHistory.Description, "auto_purge_days to 0")

	for _, idx := range []string{
		"idx_host_timeout_events_recorded_at",
		"idx_webhook_delivery_log_created_at",
	} {
		var exists bool
		require.NoError(t, database.GetContext(ctx, &exists,
			`SELECT to_regclass($1) IS NOT NULL`, "public."+idx))
		assert.True(t, exists, "expected index %s to exist", idx)
	}
}

func TestMigration016_InterruptedFirstStartStillDefaultsTo365Days(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)

	// Simulate a first start that applied only 001_baseline and stopped.
	require.NoError(t, baselineOnly(t, database).Up(ctx))

	// Simulate restarting much later (more than 5 minutes after 001_baseline).
	_, err := database.ExecContext(ctx,
		`UPDATE public.schema_migrations SET applied_at = NOW() - INTERVAL '2 hours' WHERE id = 1`)
	require.NoError(t, err)

	// Finish applying 002..016.
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	days, err := NewSettingsRepository(database).GetIntSetting(ctx, "retention.auto_purge_days")
	require.NoError(t, err)
	assert.Equal(t, 365, days)
}

func TestMigration016_ExistingInstallationKeepsItsSetting(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()

	t.Run("at 015 with untouched 0 upgraded immediately", func(t *testing.T) {
		database := baselineDatabase(t)
		simulatePre016ReleaseAt015(t, database)

		// Even with an empty DB upgraded milliseconds after 015, 0 stays 0.
		require.NoError(t, NewMigrator(database.DB).Up(ctx))

		days, err := NewSettingsRepository(database).GetIntSetting(ctx, "retention.auto_purge_days")
		require.NoError(t, err)
		assert.Equal(t, 0, days)
	})

	t.Run("with existing host data and 0", func(t *testing.T) {
		database := baselineDatabase(t)
		simulatePre016ReleaseAt015(t, database)

		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (ip_address, status) VALUES ('192.0.2.10'::inet, 'up')`)
		require.NoError(t, err)

		require.NoError(t, NewMigrator(database.DB).Up(ctx))

		days, err := NewSettingsRepository(database).GetIntSetting(ctx, "retention.auto_purge_days")
		require.NoError(t, err)
		assert.Equal(t, 0, days)
	})

	t.Run("saved custom value survives", func(t *testing.T) {
		database := baselineDatabase(t)
		simulatePre016ReleaseAt015(t, database)

		require.NoError(t, NewSettingsRepository(database).SetSetting(ctx, "retention.auto_purge_days", "90"))

		require.NoError(t, NewMigrator(database.DB).Up(ctx))

		days, err := NewSettingsRepository(database).GetIntSetting(ctx, "retention.auto_purge_days")
		require.NoError(t, err)
		assert.Equal(t, 90, days)
	})

	t.Run("legacy retained_port_states rows stay readable after upgrade", func(t *testing.T) {
		database := baselineDatabase(t)
		simulatePre016ReleaseAt015(t, database)

		hostID := uuid.New()
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '192.0.2.20'::inet, 'up')`, hostID)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `
			INSERT INTO retained_port_states
				(host_id, port, protocol, id, state, service_name, scanned_at, first_open_at)
			VALUES ($1, 22, 'tcp', gen_random_uuid(), 'open', 'ssh',
				NOW() - INTERVAL '10 days', NOW() - INTERVAL '10 days')`, hostID)
		require.NoError(t, err)

		require.NoError(t, NewMigrator(database.DB).Up(ctx))

		ports, err := NewPortScanRepository(database).KnownPorts(ctx, hostID)
		require.NoError(t, err)
		assert.Equal(t, []KnownPort{{Port: 22, Protocol: "tcp", Open: true}}, ports)

		host, err := NewHostRepository(database).GetHost(ctx, hostID)
		require.NoError(t, err)
		assert.Equal(t, 1, host.OpenPorts)
	})
}
