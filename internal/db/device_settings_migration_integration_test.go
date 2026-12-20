//go:build integration

package db

import (
	"testing"

	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/osfamily"
)

const deviceSettingsMigration = "080_device_settings.sql"

func TestDeviceSettingsUpgrade(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, deviceSettingsMigration)
	f := seedLocalAssignmentEvidence(t, database)
	f.exec(t, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	f.exec(t, "UPDATE devices SET notes='Keep this note'")
	f.exec(t, `UPDATE hosts SET tags='{office}', custom_name='Wired', device_type='laptop',
        device_type_source='manual', os_source='manual', os_family='Linux', ignore_scanning=true`)
	f.exec(t, `UPDATE hosts SET tags='{home}', custom_name='Wireless', device_type='workstation',
        os_family='Windows', exclude_scheduled_scans=true WHERE ip_address=$1`, discoveryInventoryNewIP)
	snapshot := func() string {
		t.Helper()
		var rows string
		require.NoError(t, database.GetContext(ctx, &rows, `SELECT jsonb_build_array(
            (SELECT jsonb_agg(h ORDER BY id) FROM hosts h),
            (SELECT jsonb_agg(a ORDER BY id) FROM device_address_assignments a),
            (SELECT jsonb_agg(o ORDER BY host_id) FROM host_observations o),
            (SELECT jsonb_agg(e) FROM device_assignment_evidence e))::text`))
		return rows
	}
	before := snapshot()
	// Pin the pre-upgrade SQL so the test also runs when GetDevice reads the new columns.
	const original = "SELECT id,name,notes,created_at,updated_at FROM devices WHERE id=$1"
	var device, after Device
	require.NoError(t, database.GetContext(ctx, &device, original, f.device))
	require.NoError(t, migrator.executeMigration(ctx, database.DB, deviceSettingsMigration))
	require.NoError(t, database.GetContext(ctx, &after, original, f.device))
	assert.Equal(t, device, after)
	f.exec(t, "INSERT INTO devices(name,notes) VALUES ('Unlinked',NULL)")
	var defaults int
	require.NoError(t, database.GetContext(ctx, &defaults, `SELECT count(*) FROM devices
        WHERE tags='{}' AND manual_device_type IS NULL AND manual_device_type_reason IS NULL
        AND manual_os_family IS NULL AND manual_os_name IS NULL AND manual_os_version IS NULL
        AND manual_os_reason IS NULL`))
	assert.Equal(t, 2, defaults)
	f.exec(t, `UPDATE devices SET tags='{team,portable}', manual_device_type='laptop',
        manual_device_type_reason='Inventory', manual_os_family='Linux', manual_os_name='Fedora',
        manual_os_version='41', manual_os_reason='Confirmed' WHERE id=$1`, f.device)
	script, err := migrationFiles.ReadFile(deviceSettingsMigration)
	require.NoError(t, err)
	f.exec(t, string(script))
	assert.JSONEq(t, before, snapshot())
	// Exercise the current repository only after its later schema dependencies exist.
	require.NoError(t, migrator.Up(ctx))
	name := "Work laptop"
	_, err = NewDeviceRepository(database).UpdateDevice(ctx, f.device, UpdateDeviceInput{Name: &name})
	require.NoError(t, err)
	assert.JSONEq(t, before, snapshot())
	f.exec(t, "UPDATE hosts SET device_id=NULL")
	var kept bool
	require.NoError(t, database.GetContext(ctx, &kept, `SELECT name=$2 AND notes='Keep this note'
        AND tags='{team,portable}' AND manual_device_type='laptop' AND manual_device_type_reason='Inventory'
        AND manual_os_family='Linux' AND manual_os_name='Fedora' AND manual_os_version='41'
        AND manual_os_reason='Confirmed' FROM devices WHERE id=$1`, f.device, name))
	assert.True(t, kept)
}

func TestDeviceSettingsConstraints(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	id := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Test') RETURNING id")
	const update = "UPDATE devices SET "
	for _, typ := range devicetype.All() {
		_, err := database.ExecContext(ctx, update+"manual_device_type=$1 WHERE id=$2", typ, id)
		require.NoError(t, err, typ)
	}
	for _, family := range osfamily.Families() {
		_, err := database.ExecContext(ctx, update+"manual_os_family=$1 WHERE id=$2", family, id)
		require.NoError(t, err, family)
	}
	_, err := database.ExecContext(ctx, update+`manual_device_type=NULL, manual_os_family=NULL,
        tags=ARRAY(SELECT i::text FROM generate_series(1,100) i)`)
	require.NoError(t, err)
	for _, set := range []string{
		"manual_device_type='automatic'", "manual_os_family='FreeBSD'",
		"manual_device_type_reason='orphan'", "manual_os_name='orphan'",
		"manual_os_version='orphan'", "manual_os_reason='orphan'",
		"tags='{a,a}'", "tags=ARRAY[NULL::text]", "tags=ARRAY['']", "tags=ARRAY[' padded']",
		"tags='{Slow-Scan}'", "tags='{{a,b}}'", "tags='[0:1]={a,b}'",
		"tags=ARRAY[repeat('é',26)]", "tags=ARRAY(SELECT i::text FROM generate_series(1,101) i)",
	} {
		_, err = database.ExecContext(ctx, update+set)
		requireCandidateError(t, err, pqerror.CheckViolation, set)
	}
	for _, set := range []string{
		"manual_device_type='printer', manual_device_type_reason=repeat('x',501)",
		"manual_os_family='Linux', manual_os_name=repeat('x',101)",
		"manual_os_family='Linux', manual_os_version=repeat('x',101)",
		"manual_os_family='Linux', manual_os_reason=repeat('x',501)",
	} {
		_, err = database.ExecContext(ctx, update+set)
		requireCandidateError(t, err, pqerror.StringDataRightTruncation, set)
	}
	_, err = database.ExecContext(ctx, update+"tags=NULL")
	requireCandidateError(t, err, pqerror.NotNullViolation, "null tags")
}
