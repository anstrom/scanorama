//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeviceSuggestionDecisionsMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	const migration = "063_device_suggestion_decisions.sql"
	migrator := applyMigrationsBefore(ctx, t, database, migration)
	host, device, suggestion := uuid.New(), uuid.New(), uuid.New()
	exec := func(q string, args ...any) {
		t.Helper()
		_, execErr := database.ExecContext(ctx, q, args...)
		require.NoError(t, execErr)
	}
	exec("INSERT INTO hosts (id, ip_address) VALUES ($1, '192.0.2.63')", host)
	exec("INSERT INTO devices (id, name) VALUES ($1, 'Office')", device)
	exec(`INSERT INTO device_suggestions (id, host_id, device_id, confidence_score, dismissed)
		VALUES ($1, $2, $3, 70, true)`, suggestion, host, device)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	var count int
	require.NoError(t, database.GetContext(ctx, &count, "SELECT count(*) FROM device_suggestion_decisions"))
	assert.Zero(t, count, "a legacy dismissal must not fabricate a decision")

	const snapshot = `INSERT INTO device_suggestion_decisions
		(suggestion_id, host_id, observed_ip, device_id, device_name, confidence_score, confidence_reason,
		 suggested_at, action, actor_kind, api_key_id)
		SELECT s.id, h.id, h.ip_address, d.id, d.name, s.confidence_score, s.confidence_reason,
		       s.created_at, 'keep_separate', 'api_key', $1
		FROM device_suggestions s JOIN hosts h ON h.id=s.host_id JOIN devices d ON d.id=s.device_id
		WHERE s.id=$2`
	key := uuid.New()
	exec(snapshot, key, suggestion)
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	exec(string(script))
	_, err = database.ExecContext(ctx, snapshot, key, suggestion)
	pgErr := pq.As(err)
	require.NotNil(t, pgErr)
	assert.Equal(t, pqerror.UniqueViolation, pgErr.Code)

	exec("DELETE FROM hosts WHERE id=$1", host)
	exec("DELETE FROM devices WHERE id=$1", device)
	require.NoError(t, database.GetContext(ctx, &count, `SELECT count(*) FROM device_suggestion_decisions
		WHERE suggestion_id=$1 AND host_id=$2 AND device_id=$3 AND api_key_id=$4 AND device_name='Office'
		  AND observed_ip='192.0.2.63' AND confidence_score=70 AND confidence_reason IS NULL
		  AND action='keep_separate' AND suggested_at IS NOT NULL AND decided_at IS NOT NULL`,
		suggestion, host, device, key))
	assert.Equal(t, 1, count)
}

func TestDeviceSuggestionDecisionConstraints(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { rollbackTx(tx) })
	const insert = `INSERT INTO device_suggestion_decisions
		(suggestion_id, host_id, observed_ip, device_id, device_name, confidence_score, action,
		 actor_kind, api_key_id, oidc_issuer, oidc_subject)
		VALUES ($1, $2, $3, $4, 'Office', 55, $5, $6, $7, $8, $9)`
	const ip = "2001:db8::63"
	host, device, key := uuid.New(), uuid.New(), uuid.New()
	for _, tc := range []struct {
		name, ip, action, kind string
		key, issuer, subject   any
		valid                  bool
	}{
		{"oidc", ip, "merge", "oidc", nil, "https://issuer.example", "user", true},
		{"key", ip, "keep_separate", "api_key", key, nil, nil, true},
		{"config", ip, "merge", "config_key", nil, nil, nil, true},
		{"no auth", ip, "merge", "unauthenticated", nil, nil, nil, true},
		{"invalid actor", ip, "merge", "unknown", nil, nil, nil, false},
		{"unscoped subject", ip, "merge", "oidc", nil, nil, "user", false},
		{"blank subject", ip, "merge", "oidc", nil, "issuer", " \t", false},
		{"missing key", ip, "merge", "api_key", nil, nil, nil, false},
		{"mixed", ip, "merge", "api_key", key, "issuer", "user", false},
		{"invented key", ip, "merge", "config_key", key, nil, nil, false},
		{"network", "2001:db8::/64", "merge", "config_key", nil, nil, nil, false},
		{"replacement", ip, "replace", "config_key", nil, nil, nil, false},
	} {
		_, err = tx.ExecContext(ctx, "SAVEPOINT decision")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, insert, uuid.New(), host, tc.ip, device, tc.action,
			tc.kind, tc.key, tc.issuer, tc.subject)
		if tc.valid {
			require.NoError(t, err, tc.name)
		} else {
			pgErr := pq.As(err)
			require.NotNil(t, pgErr, tc.name)
			assert.Equal(t, pqerror.CheckViolation, pgErr.Code, tc.name)
			_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT decision")
			require.NoError(t, err)
		}
	}
}
