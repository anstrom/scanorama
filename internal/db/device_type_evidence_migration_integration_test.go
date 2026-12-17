//go:build integration

package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDeviceTypeEvidenceMigration pins migration 053 (#1383): inferred types
// are cleared so the startup backfill reclassifies them, manual types keep
// their type and source, and unclassified rows stay unclassified. The
// migration has already run on the test database, so the test re-runs it in
// a transaction it rolls back.
func TestDeviceTypeEvidenceMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	migration, err := migrationFiles.ReadFile("053_device_type_evidence.sql")
	require.NoError(t, err)

	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	insert := func(ip string, typ, source any, confidence any, evidence any) string {
		var id string
		require.NoError(t, tx.QueryRowContext(ctx, `
			INSERT INTO hosts (ip_address, device_type, device_type_source, device_type_confidence,
			                   device_type_evidence)
			VALUES ($1, $2, $3, $4, $5::jsonb) RETURNING id`,
			ip, typ, source, confidence, evidence,
		).Scan(&id))
		return id
	}
	inferred := insert("198.18.52.1", "camera", "inferred", 40, `[{"source":"os_guess","detail":"x","points":40}]`)
	manual := insert("198.18.52.2", "nas", "manual", nil, nil)
	unclassified := insert("198.18.52.3", nil, nil, nil, nil)

	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)

	type row struct {
		typ, source sql.NullString
		confidence  sql.NullInt64
		evidence    []byte
	}
	get := func(id string) row {
		var r row
		require.NoError(t, tx.QueryRowContext(ctx, `
			SELECT device_type, device_type_source, device_type_confidence, device_type_evidence
			FROM hosts WHERE id = $1`, id,
		).Scan(&r.typ, &r.source, &r.confidence, &r.evidence))
		return r
	}

	r := get(inferred)
	assert.False(t, r.typ.Valid, "inferred type cleared")
	assert.False(t, r.source.Valid, "source cleared so the backfill picks the host up")
	assert.False(t, r.confidence.Valid)
	assert.Nil(t, r.evidence)

	r = get(manual)
	assert.Equal(t, "nas", r.typ.String)
	assert.Equal(t, "manual", r.source.String)

	r = get(unclassified)
	assert.False(t, r.typ.Valid)
	assert.False(t, r.source.Valid)

	var listed bool
	require.NoError(t, tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM hosts WHERE device_type_source IS NULL AND id = $1)`, inferred,
	).Scan(&listed))
	assert.True(t, listed, "the backfill's query must find the cleared host")
}
