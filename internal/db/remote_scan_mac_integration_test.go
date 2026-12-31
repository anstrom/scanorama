//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// otherDeviceMAC is a MAC the seeded host neither has nor is known by.
const otherDeviceMAC = "02:00:00:00:00:99"

// A scan another machine ran may have reached another device at the address
// than the host known here. The MAC that answered tells: one that contradicts
// the host's leaves the host alone.
func TestRemoteScanWrite_MACDecidesWhetherItIsTheSameHost(t *testing.T) {
	database := migratedTestDB(t)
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

// The host's MAC is read once the host is locked: a MAC that discovery
// stores while the remote scan's write waits for the host counts.
func TestRemoteScanWrite_SeesAMACStoredWhileItWaits(t *testing.T) {
	database := migratedTestDB(t)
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
				WHERE $1 = ANY(pg_blocking_pids(pid)) AND query ~ 'scan_(write|sighting)_owner')`,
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

func TestRemoteScanWrite_EndedPeriodLeavesNameAndMACHistory(t *testing.T) {
	database := migratedTestDB(t)
	ctx := t.Context()
	id, ip := seedScanHost(t, database, HostStatusUp, false)
	repo := NewHostRepository(database)
	seenAt := time.Now().UTC().Truncate(time.Microsecond)
	before := seenAt.Add(-time.Hour)
	_, err := database.ExecContext(ctx, `UPDATE hosts SET hostname = 'current.example.test',
		hostname_source = 'ptr' WHERE id = $1`, id)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO host_known_macs (host_id, mac_address, first_seen, last_seen)
		VALUES ($1, $2, $3, $3)`, id, scanWriteMAC, before)
	require.NoError(t, err)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	for _, mac := range []string{otherDeviceMAC, scanWriteMAC} {
		_, err := database.ExecContext(ctx, `UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, mac)
		require.NoError(t, err)
	}

	read := EvidenceRead{Snapshot: snapshot, ObservedAt: seenAt, MAC: scanWriteMAC}
	held, err := NewPortScanRepository(database).CreateBatch(ctx, id, ip.String(), read, nil)
	require.NoError(t, err)
	assert.False(t, held, "the same MAC does not make the old port report current")
	_, err = repo.ForRemoteScan(snapshot, seenAt).UpsertForScan(
		ctx, ip, HostStatusUp, "old.example.test", scanWriteMAC, seenAt)
	assert.ErrorIs(t, err, ErrHostHeld)

	var name string
	require.NoError(t, database.GetContext(ctx, &name, `SELECT hostname FROM hosts WHERE id = $1`, id))
	assert.Equal(t, "current.example.test", name)
	var lastSeen time.Time
	require.NoError(t, database.GetContext(ctx, &lastSeen, `SELECT last_seen FROM host_known_macs
		WHERE host_id = $1 AND mac_address = $2`, id, scanWriteMAC))
	assert.True(t, before.Equal(lastSeen), "the report must leave the MAC history unchanged")

	current, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	host, err := repo.ForRemoteScan(current, seenAt).UpsertForScan(
		ctx, ip, HostStatusUp, "fresh.example.test", scanWriteMAC, seenAt)
	require.NoError(t, err)
	require.NotNil(t, host.Hostname)
	assert.Equal(t, "fresh.example.test", *host.Hostname)
}

func TestScanDown_EndedAddressPeriod(t *testing.T) {
	for _, name := range []string{"local", "remote"} {
		t.Run(name, func(t *testing.T) {
			database := migratedTestDB(t)
			ctx := t.Context()
			id, ip := seedScanHost(t, database, HostStatusUp, false)
			old := scanOf(t, database, name == "remote")
			for _, mac := range []string{otherDeviceMAC, scanWriteMAC} {
				_, err := database.ExecContext(ctx, `UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, mac)
				require.NoError(t, err)
			}
			before := hostRow(t, database, id)
			require.NoError(t, old.MarkDownForScan(ctx, ip))
			assert.JSONEq(t, before, hostRow(t, database, id))
			require.NoError(t, scanOf(t, database, name == "remote").MarkDownForScan(ctx, ip))
			var status string
			require.NoError(t, database.GetContext(ctx, &status, `SELECT status FROM hosts WHERE id = $1`, id))
			assert.Equal(t, HostStatusDown, status)
		})
	}
}
