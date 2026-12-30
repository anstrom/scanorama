//go:build integration

package db

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const scanProfilesMigration = "014_scan_profiles.sql"

func preScanProfilesMigration(t *testing.T) *DB {
	t.Helper()
	database := baselineDatabase(t)
	migrator := NewMigrator(database.DB)
	files := make(fstest.MapFS)
	names, err := fs.Glob(migrator.files, "*.sql")
	require.NoError(t, err)
	for _, name := range names {
		if name >= scanProfilesMigration {
			continue
		}
		data, err := fs.ReadFile(migrator.files, name)
		require.NoError(t, err)
		files[name] = &fstest.MapFile{Data: data}
	}
	migrator.files = files
	require.NoError(t, migrator.Up(t.Context()))
	return database
}

func TestScanProfilesUpgrade(t *testing.T) {
	database := preScanProfilesMigration(t)
	ctx := t.Context()
	oldIDs := []string{"linux-workstation", "windows-workstation", "template-iot-embedded", "template-linux-standard"}
	replacements := []string{"linux-server", "windows-server", "device-identification", "linux-server"}
	for _, id := range oldIDs {
		_, err := database.ExecContext(ctx, `
			INSERT INTO scheduled_jobs (name, type, cron_expression, config)
			VALUES ($1::text, 'scan', '0 4 * * *',
			        jsonb_build_object('profile_id', $1::text, 'live_hosts_only', true))`, id)
		require.NoError(t, err)
	}
	_, err := database.ExecContext(ctx, `
		INSERT INTO scan_jobs (profile_id, status, started_at, completed_at, execution_details)
		VALUES ('linux-workstation', 'completed', now(), now(), '{"ports":"T:22,U:631"}')`)
	require.NoError(t, err)

	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	for i, id := range oldIDs {
		var exists bool
		require.NoError(t, database.GetContext(ctx, &exists,
			"SELECT EXISTS (SELECT FROM scan_profiles WHERE id = $1)", id))
		assert.False(t, exists, id)
		var config string
		require.NoError(t, database.GetContext(ctx, &config,
			"SELECT config::text FROM scheduled_jobs WHERE name = $1", id))
		assert.JSONEq(t, `{"profile_id":"`+replacements[i]+`","live_hosts_only":true}`, config)
	}
	var history string
	require.NoError(t, database.GetContext(ctx, &history, `
		SELECT execution_details::text FROM scan_jobs WHERE profile_id IS NULL AND status = 'completed'`))
	assert.JSONEq(t, `{"ports":"T:22,U:631"}`, history)

	catalog := NewProfileCatalog(database)
	for id, name := range map[string]string{"linux-server": "Linux", "windows-server": "Windows"} {
		profile, err := catalog.GetByID(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, name, profile.Name)
		assert.Contains(t, profile.Description, "workstations")
	}
	for _, id := range []string{"device-identification", "generic", "linux-server", "macos", "windows-server"} {
		profile, err := catalog.GetByID(ctx, id)
		require.NoError(t, err)
		ports := portSet(t, profile.Ports)
		for _, port := range []string{"T2380", "T4244", "T50001"} {
			assert.True(t, ports[port], "%s missing %s", id, port)
		}
	}
	network, err := catalog.GetByID(ctx, "template-network-device")
	require.NoError(t, err)
	assert.Equal(t, "22,23,80,443,830", network.Ports)
	assert.NotContains(t, network.Description, "SNMP")
}

func TestScanProfilesUpgradePreservesEdits(t *testing.T) {
	database := preScanProfilesMigration(t)
	ctx := t.Context()
	_, err := database.ExecContext(ctx, `
		UPDATE scan_profiles SET description = 'Local preset' WHERE id IN ('linux-workstation', 'generic');
		UPDATE scan_profiles SET updated_at = created_at + INTERVAL '1 second' WHERE id = 'linux-server';
		UPDATE scan_profiles SET built_in = false WHERE id = 'template-linux-standard';
		DELETE FROM scan_profiles WHERE id = 'windows-server';
		INSERT INTO scheduled_jobs (name, type, cron_expression, config) VALUES
		    ('edited', 'scan', '0 4 * * *', '{"profile_id":"linux-workstation"}'),
		    ('missing replacement', 'scan', '0 4 * * *', '{"profile_id":"windows-workstation"}')`)
	require.NoError(t, err)

	catalog := NewProfileCatalog(database)
	snapshots := make(map[string]*ScanProfile)
	for _, id := range []string{"linux-workstation", "generic", "linux-server", "template-linux-standard"} {
		profile, err := catalog.GetByID(ctx, id)
		require.NoError(t, err)
		snapshots[id] = profile
	}
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	for id, before := range snapshots {
		after, err := catalog.GetByID(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, before, after)
	}
	for name, want := range map[string]string{"edited": "linux-workstation", "missing replacement": "auto"} {
		var got string
		require.NoError(t, database.GetContext(ctx, &got,
			"SELECT config->>'profile_id' FROM scheduled_jobs WHERE name = $1", name))
		assert.Equal(t, want, got)
	}
}
