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
)

// insertOverviewHost inserts a host first seen daysAgo days ago.
func insertOverviewHost(ctx context.Context, t *testing.T, database *DB, ip, status string, daysAgo int) uuid.UUID {
	t.Helper()
	id := insertActivityTestHost(ctx, t, database, ip)
	_, err := database.ExecContext(ctx,
		`UPDATE hosts SET first_seen = NOW() - make_interval(days => $2) WHERE id = $1`, id, daysAgo)
	require.NoError(t, err)
	if status != HostStatusUp {
		_, err = database.ExecContext(ctx, `UPDATE hosts SET status = $2 WHERE id = $1`, id, status)
		require.NoError(t, err)
	}
	return id
}

func TestHostRepository_ListHostChanges(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	since := time.Now().Add(-7 * 24 * time.Hour)

	exec := func(q string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	before, err := repo.ListHostChanges(ctx, since, 1)
	require.NoError(t, err)

	found := insertOverviewHost(ctx, t, database, "127.10.41.1", HostStatusUp, 1)
	lost := insertOverviewHost(ctx, t, database, "127.10.41.2", HostStatusGone, 30)
	foundThenLost := insertOverviewHost(ctx, t, database, "127.10.41.3", HostStatusGone, 2)
	lostLongAgo := insertOverviewHost(ctx, t, database, "127.10.41.4", HostStatusGone, 60)
	exec(`UPDATE hosts SET status_changed_at = NOW() - interval '20 days' WHERE id = $1`, lostLongAgo)
	unchanged := insertOverviewHost(ctx, t, database, "127.10.41.5", HostStatusUp, 30)
	quiet := insertOverviewHost(ctx, t, database, "127.10.41.6", HostStatusDown, 30)
	back := insertOverviewHost(ctx, t, database, "127.10.41.7", HostStatusGone, 60)
	exec(`UPDATE host_status_events SET changed_at = NOW() - interval '12 days' WHERE host_id = $1`, back)
	exec(`UPDATE hosts SET status = 'up' WHERE id = $1`, back)

	got, err := repo.ListHostChanges(ctx, since, 200)
	require.NoError(t, err)

	byID := make(map[uuid.UUID]HostChange)
	for _, c := range got.Changes {
		_, dup := byID[c.HostID]
		assert.False(t, dup, "a host is listed once")
		byID[c.HostID] = c
	}
	assert.Equal(t, HostChangeNew, byID[found].Kind)
	assert.Equal(t, HostChangeGone, byID[lost].Kind)
	assert.Equal(t, HostChangeGone, byID[foundThenLost].Kind, "the state it is in now wins")
	assert.Equal(t, HostChangeReturned, byID[back].Kind)
	require.NotNil(t, byID[back].AwaySince)
	assert.WithinDuration(t, time.Now().Add(-12*24*time.Hour), *byID[back].AwaySince, time.Hour)
	for _, id := range []uuid.UUID{lostLongAgo, unchanged, quiet} {
		assert.NotContains(t, byID, id)
	}
	for i := 1; i < len(got.Changes); i++ {
		assert.False(t, got.Changes[i].At.After(got.Changes[i-1].At), "newest first")
	}

	// The counts cover changes beyond the limit.
	page, err := repo.ListHostChanges(ctx, since, 1)
	require.NoError(t, err)
	assert.Len(t, page.Changes, 1)
	assert.Equal(t, before.NewCount+1, page.NewCount)
	assert.Equal(t, before.GoneCount+2, page.GoneCount)
	assert.Equal(t, before.ReturnedCount+1, page.ReturnedCount)

	none, err := repo.ListHostChanges(ctx, time.Now().Add(24*time.Hour), 10)
	require.NoError(t, err)
	assert.NotNil(t, none.Changes)
	assert.Empty(t, none.Changes)
}

func TestHostRepository_AddressHostsAndIdentities(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)

	id := insertOverviewHost(ctx, t, database, "127.10.41.20", HostStatusDown, 3)
	_, err := database.ExecContext(ctx,
		`UPDATE hosts SET custom_name = 'Front desk', vendor = 'Example', device_type = 'printer', ip_vacated = true
		 WHERE id = $1`, id)
	require.NoError(t, err)

	hosts, err := repo.ListAddressHosts(ctx)
	require.NoError(t, err)
	var got *AddressHost
	for i := range hosts {
		if hosts[i].ID == id {
			got = &hosts[i]
		}
	}
	require.NotNil(t, got)
	assert.Equal(t, "127.10.41.20", got.IPAddress)
	assert.Equal(t, HostStatusDown, got.Status)
	assert.True(t, got.Vacated)
	assert.WithinDuration(t, time.Now().Add(-3*24*time.Hour), got.FirstSeen, time.Hour)

	identities, err := repo.ListHostIdentities(ctx, []uuid.UUID{id, uuid.New()})
	require.NoError(t, err)
	require.Len(t, identities, 1)
	assert.Equal(t, "Front desk", *identities[0].CustomName)
	assert.Equal(t, "Example", *identities[0].Vendor)
	assert.Equal(t, "printer", *identities[0].DeviceType)

	empty, err := repo.ListHostIdentities(ctx, nil)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
}

func TestNetworkRepository_ExclusionsAndRunningDiscoveries(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewNetworkRepository(database)

	const cidr = "127.10.42.0/24"
	_, err := database.ExecContext(ctx, `DELETE FROM networks WHERE cidr = $1::cidr`, cidr)
	require.NoError(t, err)
	netID, jobID := uuid.New(), uuid.New()
	_, err = database.ExecContext(ctx, `INSERT INTO networks (id, name, cidr) VALUES ($1, $2, $3::cidr)`,
		netID, "overview-"+netID.String()[:8], cidr)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM discovery_jobs WHERE id = $1`, jobID)
		_, _ = database.ExecContext(context.Background(), `DELETE FROM networks WHERE id = $1`, netID)
	})
	_, err = repo.InsertExclusion(ctx, &netID, "127.10.42.16/28", "lab")
	require.NoError(t, err)

	exclusions, err := repo.ListAllExclusions(ctx)
	require.NoError(t, err)
	var found bool
	for _, e := range exclusions {
		if e.NetworkID != nil && *e.NetworkID == netID {
			found = true
			assert.Equal(t, "127.10.42.16/28", e.ExcludedCIDR)
		}
	}
	assert.True(t, found)

	running, err := repo.RunningDiscoveries(ctx)
	require.NoError(t, err)
	assert.NotContains(t, running, netID)

	// A scheduled run saves its job without a start time.
	_, network, err := net.ParseCIDR(cidr)
	require.NoError(t, err)
	created := time.Now().Add(-time.Hour)
	require.NoError(t, NewDiscoveryRepository(database).SaveDiscoveryJob(ctx, &DiscoveryJob{
		ID: jobID, NetworkID: &netID, Network: NetworkAddr{IPNet: *network},
		Method: "tcp", Status: DiscoveryJobStatusRunning, CreatedAt: created,
	}))
	running, err = repo.RunningDiscoveries(ctx)
	require.NoError(t, err)
	assert.WithinDuration(t, created, running[netID], time.Second)

	started := time.Now()
	_, err = database.ExecContext(ctx,
		`UPDATE discovery_jobs SET started_at = $2 WHERE id = $1`, jobID, started)
	require.NoError(t, err)
	running, err = repo.RunningDiscoveries(ctx)
	require.NoError(t, err)
	assert.WithinDuration(t, started, running[netID], time.Second)
}
