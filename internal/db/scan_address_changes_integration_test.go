//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Existing assignments have no change marker at upgrade. The first move
// after the upgrade must still invalidate a scan, even if the host returns.
func TestScanAddressChangesUpgrade(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	migrator := applyMigrationsBefore(ctx, t, database, "087")
	ip := IPAddr{IP: net.ParseIP("192.0.2.87")}
	id := uuid.New()
	_, err = database.ExecContext(ctx, "INSERT INTO hosts(id, ip_address, status) VALUES ($1, $2, 'down')",
		id, ip.String())
	require.NoError(t, err)
	require.NoError(t, migrator.Up(ctx))

	repo := NewHostRepository(database)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	scan := repo.ForScan(snapshot, uuid.Nil)
	host, err := scan.UpsertForScan(ctx, ip, HostStatusUp, "original", "", time.Time{})
	require.NoError(t, err)
	require.Equal(t, id, host.ID)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1", id)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET ip_address = $1 WHERE id = $2", ip.String(), id)
	require.NoError(t, err)
	_, err = scan.UpsertForScan(ctx, ip, HostStatusUp, "stale", "", time.Time{})
	require.ErrorIs(t, err, ErrHostHeld)

	snapshot, err = repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	host, err = repo.ForScan(snapshot, id).UpsertForScan(ctx, ip, HostStatusUp, "", "", time.Time{})
	require.NoError(t, err)
	require.Equal(t, "original", *host.Hostname)
}
