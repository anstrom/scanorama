//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// otherDeviceMAC is a MAC the seeded host neither has nor is known by.
const otherDeviceMAC = "02:00:00:00:00:99"

// A scan another machine ran may have reached another device at the address
// than the host known here. The MAC that answered tells: one that contradicts
// the host's leaves the host alone.
func TestRemoteScanWrite_MACDecidesWhetherItIsTheSameHost(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	for _, tc := range []struct {
		name    string
		seenMAC string
		noMAC   bool     // the host has no MAC stored
		setup   []string // run with the host's ID before the write
		written bool
	}{
		{name: "another MAC is another device", seenMAC: otherDeviceMAC},
		{name: "the host's own MAC", seenMAC: scanWriteMAC, written: true},
		{name: "a MAC the host is known by", seenMAC: scanWriteKnownMAC, setup: []string{recordKnownMAC},
			written: true},
		{name: "the scan saw no MAC", written: true},
		{name: "the host has no MAC", seenMAC: otherDeviceMAC, noMAC: true, written: true},
		{name: "a floating address changes MAC by design", seenMAC: otherDeviceMAC,
			setup: []string{`UPDATE hosts SET is_vip = true WHERE id = $1`}, written: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			id, ip := seedScanHost(t, database, HostStatusDown, tc.noMAC)
			for _, query := range tc.setup {
				_, err := database.ExecContext(ctx, query, id)
				require.NoError(t, err)
			}
			repo := NewHostRepository(database)
			snapshot, err := repo.ScanSnapshot(ctx)
			require.NoError(t, err)
			before := hostRow(t, database, id)

			_, err = repo.ForRemoteScan(snapshot, time.Now()).UpsertForScan(
				ctx, ip, HostStatusUp, "", tc.seenMAC, time.Now())

			write := scanWrite{from: HostStatusDown, to: HostStatusUp, seenMAC: tc.seenMAC}
			requireScanOutcome(t, database, id, write, err, tc.written, before)
		})
	}
}

// A scan this server ran reached the address itself, so another MAC is a
// matter for discovery's conflict handling and does not hold the host.
func TestScanWrite_AnotherMACDoesNotHoldAHostForAScanRunHere(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	id, ip := seedScanHost(t, database, HostStatusDown, false)
	repo := NewHostRepository(database)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)

	host, err := repo.ForScan(snapshot, uuid.Nil).UpsertForScan(ctx, ip, HostStatusUp, "", otherDeviceMAC, time.Now())

	require.NoError(t, err)
	assert.Equal(t, id, host.ID)
	assert.Equal(t, HostStatusUp, host.Status)
}

// The host's MAC is read once the host is locked: a MAC that discovery
// stores while the remote scan's write waits for the host counts.
func TestRemoteScanWrite_SeesAMACStoredWhileItWaits(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	id, ip := seedScanHost(t, database, HostStatusDown, true)
	repo := NewHostRepository(database)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)

	discovery, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer func() { _ = discovery.Rollback() }()
	var pid int
	require.NoError(t, discovery.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	_, err = discovery.ExecContext(ctx, `SELECT id FROM hosts WHERE id = $1 FOR UPDATE`, id)
	require.NoError(t, err)
	_, err = discovery.ExecContext(ctx, `UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, scanWriteMAC)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := repo.ForRemoteScan(snapshot, time.Now()).
			UpsertForScan(ctx, ip, HostStatusUp, "", otherDeviceMAC, time.Now())
		done <- err
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := database.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE $1 = ANY(pg_blocking_pids(pid)) AND query LIKE '%scan_write_owner%')`,
			pid).Scan(&waiting)
		return err == nil && waiting
	}, 10*time.Second, 5*time.Millisecond, "the scan write must wait for discovery")
	require.NoError(t, discovery.Commit())

	require.ErrorIs(t, <-done, ErrHostHeld)
	var status, mac string
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT status, mac_address::text FROM hosts WHERE id = $1`, id).Scan(&status, &mac))
	assert.Equal(t, HostStatusDown, status, "the host is left as discovery stored it")
	assert.Equal(t, scanWriteMAC, mac)
}
