//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestCurrentAddressOwnershipMigration(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, currentAddressOwnershipMigration)
	const address = "2001:db8::70"
	original := inventoryExec(t, database, `INSERT INTO hosts(ip_address, status, custom_name, tags)
		VALUES ($1, 'down', 'Original', '{studio}') RETURNING id`, address)
	before := hostHistorySnapshot(ctx, t, database, original)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, currentAddressOwnershipMigration))
	require.Equal(t, before, hostHistorySnapshot(ctx, t, database, original))

	// A down host still owns its address. Equivalent spellings must conflict.
	const duplicate = "INSERT INTO hosts(ip_address) VALUES ('2001:db8:0:0:0:0:0:70')"
	_, err := database.ExecContext(ctx, duplicate)
	assertIPConstraint(t, err, "idx_hosts_current_ip_address")
	repo := NewHostRepository(database)
	_, err = repo.CreateHost(ctx, CreateHostInput{IPAddress: address})
	require.True(t, errors.IsConflict(err), "duplicate address: %v", err)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at = now() WHERE id = $1", original)
	require.NoError(t, err)
	history := hostHistorySnapshot(ctx, t, database, original)
	second := insertCurrentEditHost(t, database, address)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at = now() WHERE id = $1", second)
	require.NoError(t, err)
	current, err := repo.CreateHost(ctx, CreateHostInput{IPAddress: address})
	require.NoError(t, err)
	require.NotEqual(t, original, current.ID)
	require.NotEqual(t, second, current.ID)

	// Reapplying 070 with multiple occupants must preserve both the history
	// and the single current owner.
	script, err := migrationFiles.ReadFile(currentAddressOwnershipMigration)
	require.NoError(t, err)
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	// Index predicate rendering follows the database's identifier quoting.
	_, err = tx.ExecContext(ctx, "SET LOCAL quote_all_identifiers = on")
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, string(script))
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.Equal(t, history, hostHistorySnapshot(ctx, t, database, original))
	for _, prior := range []uuid.UUID{original, second} {
		host, err := repo.GetHost(ctx, prior)
		require.NoError(t, err)
		require.NotNil(t, host.RetiredAt)
		require.Equal(t, &current.ID, host.CurrentHostID)
	}
	_, err = database.ExecContext(ctx, duplicate)
	assertIPConstraint(t, err, "idx_hosts_current_ip_address")
}
