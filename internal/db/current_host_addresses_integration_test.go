//go:build integration

package db

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

const (
	currentAddrIP      = "192.0.2.84"
	currentAddrNetwork = "192.0.2.0/24"
)

// TestCurrentHostAddresses checks that a retired host keeps its row and
// history while host writers work only on the address's current owner. It
// uses stored data only and runs in a disposable database, since the second
// phase drops unique_ip_address to simulate the eventual cutover.
func TestCurrentHostAddresses(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	retired := seedRetiredHost(ctx, t, database)
	before := hostHistorySnapshot(ctx, t, database, retired)
	ip := IPAddr{IP: net.ParseIP(currentAddrIP)}
	hosts, discovery := NewHostRepository(database), NewDiscoveryRepository(database)

	_, err = hosts.GetByIP(ctx, ip)
	assert.True(t, errors.IsNotFound(err), "a retired-only address has no current host, got %v", err)
	exists, err := discovery.HostExistsByIP(ctx, currentAddrIP)
	require.NoError(t, err)
	assert.False(t, exists)

	t.Run("global constraint", func(t *testing.T) {
		var present bool
		require.NoError(t, database.GetContext(ctx, &present,
			"SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'unique_ip_address')"))
		if !present {
			t.Skip("unique_ip_address was dropped by a migration")
		}
		err := hosts.CreateOrUpdate(ctx, &Host{IPAddress: ip, Status: HostStatusUp})
		assert.True(t, errors.IsConflict(err), "CreateOrUpdate: want a conflict, got %v", err)
		_, err = hosts.UpsertForScan(ctx, ip, HostStatusUp, "")
		assert.True(t, errors.IsConflict(err), "UpsertForScan: want a conflict, got %v", err)
		assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, retired))
	})

	t.Run("current address only", func(t *testing.T) {
		_, err := database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
		require.NoError(t, err)
		testCurrentOwnerWrites(ctx, t, database, ip, retired)
		assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, retired),
			"the retired host's row and history must not change")
	})
}

func testCurrentOwnerWrites(ctx context.Context, t *testing.T, database *DB, ip IPAddr, retired uuid.UUID) {
	t.Helper()
	hosts, discovery := NewHostRepository(database), NewDiscoveryRepository(database)

	require.NoError(t, hosts.CreateOrUpdate(ctx, &Host{IPAddress: ip, Status: HostStatusUp}))
	current, err := hosts.GetByIP(ctx, ip)
	require.NoError(t, err)
	assert.NotEqual(t, retired, current.ID)
	assert.Nil(t, current.RetiredAt)
	testDelayedHostWrite(ctx, t, database, current, retired)
	upserted, err := hosts.UpsertForScan(ctx, ip, HostStatusUp, "printer.lan")
	require.NoError(t, err)
	assert.Equal(t, current.ID, upserted.ID, "a scan must update the current owner, not insert another")
	exists, err := discovery.HostExistsByIP(ctx, currentAddrIP)
	require.NoError(t, err)
	assert.True(t, exists)

	runID := uuid.New()
	require.NoError(t, discovery.UpdateDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: currentAddrIP, Status: HostStatusUp, Method: DiscoveryMethodTCP,
		ResponseTimeMS: 3, RunID: runID, ObservedAt: time.Now(),
	}))
	var observed []uuid.UUID
	require.NoError(t, database.SelectContext(ctx, &observed,
		"SELECT host_id FROM host_observations WHERE run_id = $1", runID))
	assert.Equal(t, []uuid.UUID{current.ID}, observed)

	jobID := uuid.New()
	_, err = database.ExecContext(ctx, `INSERT INTO discovery_jobs (id, network, method, status)
		VALUES ($1, $2, 'tcp', 'completed')`, jobID, currentAddrNetwork)
	require.NoError(t, err)
	gone, err := hosts.MarkGoneHosts(ctx, currentAddrNetwork, []string{}, nil, jobID)
	require.NoError(t, err)
	assert.Equal(t, 1, gone, "only the current owner may be marked gone")
	assert.Equal(t, HostStatusGone, currentHostStatus(ctx, t, database, current.ID))

	require.NoError(t, hosts.MarkDownForScan(ctx, ip))
	assert.Equal(t, HostStatusDown, currentHostStatus(ctx, t, database, current.ID))
}

// A follow-up write can arrive after its original host has been replaced.
func testDelayedHostWrite(ctx context.Context, t *testing.T, database *DB, current *Host, retired uuid.UUID) {
	t.Helper()
	repo := NewHostRepository(database)
	before := hostHistorySnapshot(ctx, t, database, current.ID)
	mac := &MACAddr{}
	require.NoError(t, mac.UnmarshalText([]byte("02:00:00:00:00:84")))
	for _, id := range []uuid.UUID{retired, uuid.New()} {
		stale := &Host{
			ID: id, IPAddress: current.IPAddress, Status: HostStatusDown,
			Hostname: strPtr("previous.lan"), MACAddress: mac, OSFamily: strPtr("BSD"),
		}
		err := repo.CreateOrUpdate(ctx, stale)
		assert.True(t, errors.IsConflict(err), "wrong owner: want conflict, got %v", err)
		assert.Equal(t, id, stale.ID)
		assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, current.ID))
	}

	// An address-only upsert should return the owner's real ID for later writes.
	update := &Host{IPAddress: current.IPAddress, Status: HostStatusUp}
	require.NoError(t, repo.CreateOrUpdate(ctx, update))
	assert.Equal(t, current.ID, update.ID)
	update.Hostname = strPtr("replacement.lan")
	require.NoError(t, repo.CreateOrUpdate(ctx, update))
	got, err := repo.GetByIP(ctx, current.IPAddress)
	require.NoError(t, err)
	assert.Equal(t, update.Hostname, got.Hostname)
}

// seedRetiredHost stores a former occupant of the address with manual data
// and history. Its stale "up" status would make it a target for every
// status writer that ignores retired_at.
func seedRetiredHost(ctx context.Context, t *testing.T, database *DB) uuid.UUID {
	t.Helper()
	id, device := uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, "INSERT INTO devices (id, name) VALUES ($1, 'Old printer')", device)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, device_id, custom_name, tags,
		status, timeout_count, retired_at)
		VALUES ($1, $2, $3, 'Studio', '{office}', 'up', 2, now() - interval '1 day')`,
		id, currentAddrIP, device)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO host_status_events (host_id, from_status, to_status, source)
		VALUES ($1, 'down', 'up', 'discovery')`, id)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "INSERT INTO host_timeout_events (host_id, source) VALUES ($1, 'scan')", id)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO host_observations (host_id, observed_ip, observation_kind,
		run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, 'discovery', $3, `+serverObserverSQL+`, now() - interval '2 days')`,
		id, currentAddrIP, uuid.New())
	require.NoError(t, err)
	return id
}

// hostHistorySnapshot is the host's whole row plus its history,
// so any write that reaches the host shows up as a difference.
func hostHistorySnapshot(ctx context.Context, t *testing.T, database *DB, id uuid.UUID) string {
	t.Helper()
	var snapshot string
	require.NoError(t, database.GetContext(ctx, &snapshot, `SELECT jsonb_build_object(
		'host', (SELECT to_jsonb(h) FROM hosts h WHERE h.id = $1),
		'status_events', (SELECT jsonb_agg(e ORDER BY e.id) FROM host_status_events e WHERE e.host_id = $1),
		'timeout_events', (SELECT jsonb_agg(e ORDER BY e.id) FROM host_timeout_events e WHERE e.host_id = $1),
		'observations', (SELECT jsonb_agg(o ORDER BY o.run_id) FROM host_observations o WHERE o.host_id = $1)
	)::text`, id))
	return snapshot
}

func currentHostStatus(ctx context.Context, t *testing.T, database *DB, id uuid.UUID) string {
	t.Helper()
	var status string
	require.NoError(t, database.GetContext(ctx, &status, "SELECT status FROM hosts WHERE id = $1", id))
	return status
}
