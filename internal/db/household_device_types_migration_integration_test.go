//go:build integration

package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHouseholdDeviceTypesMigration pins migration 054 (#1409): the device
// type constraint accepts appliance, climate and energy, inferred types are
// cleared so the startup backfill reclassifies them with the new rules, and
// manual types are kept. The migration has already run on the test
// database, so the test re-runs it in a transaction it rolls back.
func TestHouseholdDeviceTypesMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	migration, err := migrationFiles.ReadFile("054_household_device_types.sql")
	require.NoError(t, err)

	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	insert := func(ip string, typ, source any) string {
		var id string
		require.NoError(t, tx.QueryRowContext(ctx, `
			INSERT INTO hosts (ip_address, device_type, device_type_source, device_type_confidence,
			                   device_type_evidence)
			VALUES ($1, $2, $3::varchar, CASE WHEN $3::varchar = 'inferred' THEN 45 END,
			        CASE WHEN $3::varchar = 'inferred' THEN '[]'::jsonb END)
			RETURNING id`,
			ip, typ, source,
		).Scan(&id))
		return id
	}
	inferred := insert("198.18.54.1", "camera", "inferred")
	manual := insert("198.18.54.2", "nas", "manual")

	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)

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
	assert.Equal(t, "nas", typ.String)
	assert.Equal(t, "manual", source.String)

	insert("198.18.54.10", "appliance", "manual")
	insert("198.18.54.11", "climate", "manual")
	insert("198.18.54.12", "energy", "manual")

	_, err = tx.ExecContext(ctx, `SAVEPOINT bad_type`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO hosts (ip_address, device_type, device_type_source)
		 VALUES ('198.18.54.20', 'toaster', 'manual')`)
	require.Error(t, err, "the constraint still rejects unknown types")
	_, err = tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT bad_type`)
	require.NoError(t, err)
}
