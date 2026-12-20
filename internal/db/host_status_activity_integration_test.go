//go:build integration

package db

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// insertActivityTestHost inserts a host at ip, removing any left by a killed run.
func insertActivityTestHost(ctx context.Context, t *testing.T, database *DB, ip string) uuid.UUID {
	t.Helper()
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
	require.NoError(t, err)

	id := uuid.New()
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
		 VALUES ($1, $2::inet, $3, 'tcp', NOW(), NOW())`, id, ip, HostStatusUp)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
	})
	return id
}

// TestHostStatusTrigger_NotifiesListener checks that a status UPDATE reaches
// ListenHostStatusChanges through the trigger's pg_notify (migration 037).
func TestHostStatusTrigger_NotifiesListener(t *testing.T) {
	database := connectTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const ip = "127.10.37.5"
	hostID := insertActivityTestHost(ctx, t, database, ip)

	changes := make(chan HostStatusChange, 16)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() {
		_ = ListenHostStatusChanges(ctx, testDBConfig(), logger, func(c HostStatusChange) {
			if c.HostID == hostID.String() {
				changes <- c
			}
		})
	}()

	// LISTEN starts asynchronously, so flip the status until a change arrives.
	statuses := []string{HostStatusDown, HostStatusUp}
	deadline := time.After(10 * time.Second)
	for i := 0; ; i++ {
		_, err := database.ExecContext(ctx,
			`UPDATE hosts SET status = $1 WHERE id = $2`, statuses[i%2], hostID)
		require.NoError(t, err)

		select {
		case c := <-changes:
			assert.Equal(t, ip, c.IPAddress)
			assert.Contains(t, statuses, c.NewStatus)
			assert.NotEqual(t, c.OldStatus, c.NewStatus)
			assert.False(t, c.ChangedAt.IsZero())
			return
		case <-time.After(200 * time.Millisecond):
		case <-deadline:
			t.Fatal("no host status notification received")
		}
	}
}

// TestActivityRepository_ListRecentActivity_RealSchema runs the three
// activity queries against the migrated schema and finds a status change.
func TestActivityRepository_ListRecentActivity_RealSchema(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	const ip = "127.10.37.6"
	hostID := insertActivityTestHost(ctx, t, database, ip)
	_, err := database.ExecContext(ctx, `UPDATE hosts SET status = $1 WHERE id = $2`, HostStatusDown, hostID)
	require.NoError(t, err)

	events, err := NewActivityRepository(database).ListRecentActivity(ctx, 200)
	require.NoError(t, err)

	var found bool
	for _, ev := range events {
		if ev.Kind == ActivityKindHostStatus && ev.ID == hostID.String() {
			found = true
			assert.Equal(t, ip, ev.Target)
			assert.Equal(t, HostStatusUp, ev.OldStatus)
			assert.Equal(t, HostStatusDown, ev.NewStatus)
		}
	}
	assert.True(t, found, "status change should be in recent activity")
}

// TestActivityRepository_ScanAndDiscoveryRows runs the scan and discovery
// activity queries against real rows: targets from execution_details and
// from the linked network, and a discovery's new and gone host counts.
func TestActivityRepository_ScanAndDiscoveryRows(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	const (
		scanNetCIDR = "127.10.39.0/24"
		discCIDR    = "127.10.40.0/24"
		newHostIP   = "127.10.40.5"
		goneHostIP  = "127.10.40.6"
	)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	for _, cidr := range []string{scanNetCIDR, discCIDR} {
		exec(`DELETE FROM networks WHERE cidr = $1::cidr`, cidr)
	}
	for _, ip := range []string{newHostIP, goneHostIP} {
		exec(`DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
	}

	// Registered first so it runs last, after the row cleanups below.
	cleanup := func(q string, id uuid.UUID) {
		t.Cleanup(func() { _, _ = database.ExecContext(context.Background(), q, id) })
	}

	// A host-list scan (targets in execution_details) and a network scan,
	// both finishing "tomorrow" so they sort ahead of anything else in the DB.
	listScan, netScan, netID := uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO networks (id, name, cidr) VALUES ($1, $2, $3::cidr)`, netID, "activity-"+netID.String()[:8], scanNetCIDR)
	cleanup(`DELETE FROM networks WHERE id = $1`, netID)
	exec(`INSERT INTO scan_jobs (id, network_id, status, started_at, completed_at, execution_details)
	      VALUES ($1, NULL, 'completed', NOW(), NOW() + interval '1 day',
	              '{"scan_targets":["127.10.38.5","127.10.38.6"]}')`, listScan)
	cleanup(`DELETE FROM scan_jobs WHERE id = $1`, listScan)
	exec(`INSERT INTO scan_jobs (id, network_id, status, started_at, completed_at, error_message)
	      VALUES ($1, $2, 'failed', NOW(), NOW() + interval '1 day', 'nmap exited 1')`, netScan, netID)
	cleanup(`DELETE FROM scan_jobs WHERE id = $1`, netScan)

	// A scan waiting for a worker: pending with queued_at, never started.
	queuedScan := uuid.New()
	exec(`INSERT INTO scan_jobs (id, network_id, status, queued_at, execution_details)
	      VALUES ($1, NULL, 'pending', NOW() + interval '1 day', '{"scan_targets":["127.10.38.9"]}')`, queuedScan)
	cleanup(`DELETE FROM scan_jobs WHERE id = $1`, queuedScan)

	// A discovery run that found one new host and timed one out.
	discID := uuid.New()
	exec(`INSERT INTO discovery_jobs (id, network, method, status, created_at, started_at, completed_at,
	                                  hosts_discovered)
	      VALUES ($1, $2::cidr, 'tcp', 'completed', NOW() - interval '1 hour', NOW() - interval '1 hour',
	              NOW() + interval '1 day', 3)`, discID, discCIDR)
	cleanup(`DELETE FROM discovery_jobs WHERE id = $1`, discID)
	newHost, goneHost := uuid.New(), uuid.New()
	exec(`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
	      VALUES ($1, $2::inet, 'up', 'tcp', NOW(), NOW())`, newHost, newHostIP)
	cleanup(`DELETE FROM hosts WHERE id = $1`, newHost)
	exec(`INSERT INTO host_observations(host_id, observed_ip, observation_kind, run_id, observer_kind,
	      observer_id, observer_name, observed_at, created_host)
	      VALUES ($1,$2,'discovery',$3,`+serverObserverSQL+`,now(),true)`, newHost, newHostIP, discID)
	exec(`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
	      VALUES ($1, $2::inet, 'up', 'tcp', NOW() - interval '2 hours', NOW() - interval '2 hours')`,
		goneHost, goneHostIP)
	cleanup(`DELETE FROM hosts WHERE id = $1`, goneHost)
	exec(`INSERT INTO host_timeout_events (host_id, discovery_run_id) VALUES ($1, $2)`, goneHost, discID)

	events, err := NewActivityRepository(database).ListRecentActivity(ctx, 200)
	require.NoError(t, err)

	byID := make(map[string]ActivityEvent)
	for _, ev := range events {
		byID[ev.ID] = ev
	}

	list, ok := byID[listScan.String()]
	require.True(t, ok, "host-list scan should be in recent activity")
	assert.Equal(t, ActivityKindScan, list.Kind)
	assert.Equal(t, "completed", list.Status)
	assert.Equal(t, "127.10.38.5, 127.10.38.6", list.Target)

	net, ok := byID[netScan.String()]
	require.True(t, ok, "network scan should be in recent activity")
	assert.Equal(t, "failed", net.Status)
	assert.Equal(t, scanNetCIDR, net.Target)
	assert.Equal(t, "nmap exited 1", net.Error)

	queued, ok := byID[queuedScan.String()]
	require.True(t, ok, "a scan waiting for a worker should be in recent activity")
	assert.Equal(t, "queued", queued.Status)
	assert.Equal(t, "127.10.38.9", queued.Target)

	disc, ok := byID[discID.String()]
	require.True(t, ok, "discovery should be in recent activity")
	assert.Equal(t, ActivityKindDiscovery, disc.Kind)
	assert.Equal(t, discCIDR, disc.Target)
	assert.Equal(t, 3, disc.HostsFound)
	assert.Equal(t, 1, disc.NewHosts)
	assert.Equal(t, 1, disc.GoneHosts)
}
