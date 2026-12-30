//go:build integration

package db

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

func TestDeviceIdentificationProfile(t *testing.T) {
	database := newMigratedDatabase(t)
	ctx := t.Context()

	p, err := NewProfileRepository(database).GetProfile(ctx, DeviceIdentificationProfileID)
	require.NoError(t, err)
	assert.Equal(t, "Device identification", p.Name)
	assert.True(t, p.BuiltIn)
	assert.Empty(t, p.OSFamily, "no OS family: it applies to any host")
	assert.Equal(t, devicetype.IdentificationPortSpec(), p.Ports)
	assert.Equal(t, "syn", p.ScanType, "the UDP ports need a SYN-capable scan")
	assert.Equal(t, "normal", p.Timing)
	assert.Equal(t, p.CreatedAt, p.UpdatedAt)
	assert.Equal(t, []string{"http-title"}, []string(p.Scripts))
	assert.Equal(t, 0, p.Priority, "below Generic, so it is never picked as a best-match profile")

	var opts map[string]any
	require.NoError(t, json.Unmarshal(p.Options, &opts))
	assert.Equal(t, false, opts["os_detection"])
	assert.Equal(t, true, opts["service_detection"])
	assert.Equal(t, float64(10), opts["max_rate_pps"])

	// Smart Scan and schedules use the catalog. The API uses the repository.
	catalog, err := NewProfileCatalog(database).GetByID(ctx, DeviceIdentificationProfileID)
	require.NoError(t, err)
	assert.Equal(t, p, catalog)
}

func TestDeviceIdentificationUpgradeKeepsJobSnapshots(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)
	require.NoError(t, baselineOnly(t, database).Up(ctx))
	profiles := NewProfileRepository(database)
	before, err := profiles.GetProfile(ctx, DeviceIdentificationProfileID)
	require.NoError(t, err)
	require.Equal(t, "polite", before.Timing)
	require.NotContains(t, before.Ports, "10250")

	// Only change job state in PostgreSQL. No worker runs.
	scans := NewScanRepository(database)
	options := &ScanRunOptions{Timing: before.Timing, ServiceDetection: true, Scripts: before.Scripts}
	// Seed the old job format before installing the new schema.
	details, err := json.Marshal(map[string]any{
		"name": "Example inventory", "scan_targets": []string{"192.0.2.17"},
		"scan_type": before.ScanType, "ports": before.Ports, detailsRunOptions: options,
	})
	require.NoError(t, err)
	running, pending := uuid.New(), uuid.New()
	_, err = database.ExecContext(ctx, `INSERT INTO scan_jobs
		(id, profile_id, status, execution_details, queued_at, started_at) VALUES
		($1, $3, 'running', $4, now(), now()), ($2, $3, 'pending', $4, now(), NULL)`,
		running, pending, before.ID, string(details))
	require.NoError(t, err)

	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	after, err := profiles.GetProfile(ctx, before.ID)
	require.NoError(t, err)
	assert.Equal(t, "normal", after.Timing)
	assert.JSONEq(t, `{"os_detection":false,"service_detection":true,"max_rate_pps":10}`, string(after.Options))
	assert.Equal(t, before.UpdatedAt, after.UpdatedAt)
	assert.Contains(t, after.Ports, "10250", "migration 003 ran in the same upgrade")
	for job, status := range map[uuid.UUID]string{running: ScanJobStatusRunning, pending: ScanJobStatusPending} {
		got, getErr := scans.GetScan(ctx, job)
		require.NoError(t, getErr)
		assert.Equal(t, options, got.RunOptions)
		assert.Equal(t, before.Ports, got.Ports)
		assert.Equal(t, &before.ID, got.ProfileID)
		assert.Equal(t, status, got.Status)
	}
}

func TestDeviceIdentificationProfilePreservesEdits(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)
	prior := baselineOnly(t, database)
	for _, name := range []string{
		"002_fixed_cost_scan_timing.sql", "003_cluster_ports.sql", "004_adapter_sighting.sql",
	} {
		data, err := releaseFiles.ReadFile("migrations/" + name)
		require.NoError(t, err)
		prior.files.(fstest.MapFS)[name] = &fstest.MapFile{Data: data}
	}
	require.NoError(t, prior.Up(ctx))
	migration, err := releaseFiles.ReadFile("migrations/005_identification_timing.sql")
	require.NoError(t, err)
	for _, edit := range []string{
		"updated_at = created_at + interval '1 second'",
		"built_in = false",
		"name = 'Office inventory'",
		"description = 'Keep this device on polite timing'",
		"ports = 'T:80,U:161'",
		"ports = replace(ports, ',10250,', ',')",
		"scripts = '{banner}'",
		"scan_type = 'connect'",
		"priority = 5",
		"os_family = '{embedded}'",
		"os_pattern = '{example}'",
		"options = options || '{\"max_rate_pps\": 3}'::jsonb",
		"options = '{\"service_detection\": false}'",
		"timing = 'sneaky'",
	} {
		t.Run(edit, func(t *testing.T) {
			tx, err := database.DB.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer rollbackTx(tx)
			_, err = tx.ExecContext(ctx, "UPDATE scan_profiles SET "+edit+" WHERE id = $1",
				DeviceIdentificationProfileID)
			require.NoError(t, err)
			result, err := tx.ExecContext(ctx, string(migration))
			require.NoError(t, err)
			changed, err := result.RowsAffected()
			require.NoError(t, err)
			assert.Zero(t, changed)
		})
	}
}
