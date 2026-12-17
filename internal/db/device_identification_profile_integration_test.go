//go:build integration

package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// TestDeviceIdentificationProfileMigration pins the built-in profile seeded
// by migration 056 (#1415).
func TestDeviceIdentificationProfileMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	p, err := NewProfileRepository(database).GetProfile(ctx, DeviceIdentificationProfileID)
	require.NoError(t, err)
	assert.Equal(t, "Device identification", p.Name)
	assert.True(t, p.BuiltIn)
	assert.Empty(t, p.OSFamily, "no OS family: it applies to any host")
	assert.Equal(t, devicetype.IdentificationPortSpec(), p.Ports)
	assert.Equal(t, "syn", p.ScanType, "the UDP ports need a SYN-capable scan")
	assert.Equal(t, "polite", p.Timing)
	assert.Equal(t, []string{"http-title"}, []string(p.Scripts))
	assert.Equal(t, 0, p.Priority, "below Generic, so it is never picked as a best-match profile")

	var opts map[string]any
	require.NoError(t, json.Unmarshal(p.Options, &opts))
	assert.Equal(t, false, opts["os_detection"])
	assert.Equal(t, true, opts["service_detection"])
}

// TestGenericProfileIdentificationPorts pins the cheap identification ports
// migration 056 adds to the Generic profile (#1415).
func TestGenericProfileIdentificationPorts(t *testing.T) {
	database := connectTestDB(t)
	p, err := NewProfileRepository(database).GetProfile(context.Background(), "generic")
	require.NoError(t, err)
	assert.Equal(t,
		"T:21,22,23,25,53,80,110,143,443,445,554,631,1400,3389,5000,7000,7100,8008,8009,8060,8080,8123,8443,"+
			"9100,49152,62078,U:53,123,161,500",
		p.Ports)
}

// TestDeviceIdentificationMigration_ClearsInferredTypes pins that migration
// 056 clears inferred device types for the startup backfill to reclassify,
// and keeps manual ones. The migration has already run on the test
// database, so the test re-runs it in a transaction it rolls back.
func TestDeviceIdentificationMigration_ClearsInferredTypes(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	migration, err := migrationFiles.ReadFile(deviceIdentificationMigration)
	require.NoError(t, err)

	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	insert := func(ip, typ, source string) string {
		var id string
		require.NoError(t, tx.QueryRowContext(ctx, `
			INSERT INTO hosts (ip_address, device_type, device_type_source, device_type_confidence,
			                   device_type_evidence)
			VALUES ($1, $2, $3::varchar, CASE WHEN $3::varchar = 'inferred' THEN 65 END,
			        CASE WHEN $3::varchar = 'inferred' THEN '[]'::jsonb END)
			RETURNING id`,
			ip, typ, source,
		).Scan(&id))
		return id
	}
	inferred := insert("198.18.56.1", "camera", "inferred")
	manual := insert("198.18.56.2", "tv_media", "manual")

	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err, "the migration re-runs cleanly")

	var typ, source sql.NullString
	var confidence sql.NullInt64
	var evidence []byte
	require.NoError(t, tx.QueryRowContext(ctx, `
		SELECT device_type, device_type_source, device_type_confidence, device_type_evidence
		FROM hosts WHERE id = $1`, inferred,
	).Scan(&typ, &source, &confidence, &evidence))
	assert.False(t, typ.Valid, "inferred type cleared")
	assert.False(t, source.Valid, "source cleared so the backfill picks the host up")
	assert.False(t, confidence.Valid)
	assert.Nil(t, evidence)

	require.NoError(t, tx.QueryRowContext(ctx,
		`SELECT device_type, device_type_source FROM hosts WHERE id = $1`, manual,
	).Scan(&typ, &source))
	assert.Equal(t, "tv_media", typ.String)
	assert.Equal(t, "manual", source.String)
}
