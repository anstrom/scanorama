//go:build integration

package db

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func (f *discoveryInventoryFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := f.database.ExecContext(f.ctx, query, args...)
	require.NoError(t, err)
}

func (f *discoveryInventoryFixture) refused(t *testing.T, r DiscoveryInventoryReport) {
	t.Helper()
	result, err := f.repo.RecordDiscoveryInventory(f.ctx, r)
	require.True(t, apierrors.IsNotFound(err) || apierrors.IsConflict(err), "unexpected error %v", err)
	require.Zero(t, result)
	require.Empty(t, f.receipts(t, r.RunID))
}

func TestDiscoveryInventoryAssignment(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	run := f.startRun(t)
	r := f.report(t, run, discoveryInventoryIP, discoveryInventoryMAC)
	other := insertDiscoveryTestNetwork(f.ctx, t, f.database, "overlap", "198.51.100.0/25")
	wrong := r
	wrong.NetworkID = other
	f.refused(t, wrong)
	wrong = r
	wrong.ObservedIP = "192.0.2.34"
	f.refused(t, wrong)
	f.exec(t, "UPDATE discovery_jobs SET method='dns'")
	f.refused(t, r)
	f.exec(t, "UPDATE discovery_jobs SET method='tcp',network='198.51.100.0/25'")
	f.refused(t, r)
	f.exec(t, "UPDATE discovery_jobs SET network=$1", discoveryInventoryCIDR)
	f.exec(t, "UPDATE networks SET scan_enabled=false WHERE id=$1", f.network)
	f.refused(t, r)
	f.exec(t, "UPDATE networks SET scan_enabled=true,is_active=false WHERE id=$1", f.network)
	f.refused(t, r)
	f.exec(t, "UPDATE networks SET is_active=true WHERE id=$1", f.network)
	for _, scope := range []any{nil, other, f.network} {
		f.exec(t, "INSERT INTO network_exclusions(network_id,excluded_cidr) VALUES ($1,$2)", scope, r.ObservedIP)
		f.refused(t, r)
		f.exec(t, "DELETE FROM network_exclusions")
	}
	f.finishRun(t, run)
	f.refused(t, r)
	f.exec(t, "DELETE FROM discovery_jobs WHERE id=$1", run)
	f.refused(t, r)
	require.Empty(t, f.hosts(t))
}

func TestDiscoveryInventoryCurrentOwner(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	r := f.report(t, f.startRun(t), discoveryInventoryIP, discoveryInventoryMAC)
	f.exec(t, "INSERT INTO hosts(ip_address,ignore_scanning) VALUES ($1,true)", r.ObservedIP)
	f.refused(t, r)
	f.exec(t, "UPDATE hosts SET ignore_scanning=false,exclude_scheduled_scans=true")
	r.Scheduled = true
	f.refused(t, r)
	r.Scheduled = false
	f.exec(t, "UPDATE hosts SET retired_at=clock_timestamp()")
	f.refused(t, r)
	next := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES ($1) RETURNING id", r.ObservedIP)
	before := hostHistorySnapshot(f.ctx, t, f.database, next)
	f.refused(t, r)
	require.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, next))
	f.finishRun(t, r.RunID)
	r = f.report(t, f.startRun(t), discoveryInventoryIP, discoveryInventoryMAC)
	assert.Equal(t, DiscoveryInventoryResult{HostID: next, Outcome: "updated"}, f.record(t, r))
	assert.Nil(t, f.sightings(t, next).FirstDiscoveredBy)
}

func TestDiscoveryInventoryDeviceClaims(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	r := f.report(t, f.startRun(t), discoveryInventoryIP, discoveryInventoryMAC)
	device := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	other := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
	f.exec(t, "INSERT INTO device_known_macs(device_id,mac_address) VALUES ($1,$2)", other, r.MAC)
	host := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2) RETURNING id",
		r.ObservedIP, device)
	before := hostHistorySnapshot(f.ctx, t, f.database, host)
	f.refused(t, r)
	require.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
	r.ObservedIP = discoveryInventoryNewIP
	added := f.record(t, r)
	h, err := f.repo.GetHost(f.ctx, added.HostID)
	require.NoError(t, err)
	assert.Nil(t, h.DeviceID)
}

func TestDiscoveryInventoryMixedReview(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	host := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,mac_address) VALUES ($1,$2) RETURNING id",
		discoveryInventoryIP, discoveryInventoryMAC)
	r := f.report(t, f.startRun(t), discoveryInventoryIP, discoveryInventoryOther)
	held := f.record(t, r)
	review := func() HostAddressDecision {
		rows, total, err := f.repo.GetHostAddressCandidates(f.ctx, host, 0, 1)
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		require.True(t, rows[0].MergeAvailable)
		require.True(t, rows[0].ReplaceAvailable)
		return HostAddressDecision{Action: decisionMerge, EvidenceVersion: rows[0].EvidenceVersion}
	}
	first := review()
	// Equal run IDs from separate kinds must neither collide nor lose attribution.
	enriched := MACEnrichmentReport{HostID: host, RunID: r.RunID, ObservedIP: r.ObservedIP, MAC: r.MAC,
		ObserverID: uuid.New(), ObserverName: "Another agent", ObservedAt: f.now(t)}
	id, err := f.repo.RecordMACConflict(f.ctx, enriched)
	require.NoError(t, err)
	require.Equal(t, held.CandidateID, id)
	actor := DecisionActor{Kind: "config_key"}
	err = f.repo.DecideHostAddressCandidate(f.ctx, host, id, first, actor)
	require.True(t, apierrors.IsConflict(err))
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, host, id, review(), actor))
	held.Replay = true
	assert.Equal(t, held, f.record(t, r))
	history := f.sightings(t, host)
	require.Len(t, history.Data, 2)
	assert.Nil(t, history.FirstDiscoveredBy)
	for _, row := range history.Data {
		if row.ObservationKind == "discovery" {
			assertDiscoverySighting(t, r, row, &r.MAC)
		} else {
			assert.Equal(t, "enrichment", row.ObservationKind)
			assert.Equal(t, enriched.ObserverID, row.ObserverID)
			assert.Equal(t, &r.MAC, row.ObservedMAC)
		}
	}
}

func TestDiscoveryInventoryConcurrentDelivery(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	r := f.report(t, f.startRun(t), discoveryInventoryIP, discoveryInventoryMAC)
	type delivery struct {
		result DiscoveryInventoryResult
		err    error
	}
	const copies = 4
	results := make(chan delivery, copies)
	for range copies {
		go func() {
			result, err := f.repo.RecordDiscoveryInventory(f.ctx, r)
			results <- delivery{result, err}
		}()
	}
	var first int
	ids := make(map[uuid.UUID]bool)
	for range copies {
		d := <-results
		assert.NoError(t, d.err)
		assert.Equal(t, "created", d.result.Outcome)
		ids[d.result.HostID] = true
		if !d.result.Replay {
			first++
		}
	}
	require.Equal(t, 1, first)
	require.Len(t, ids, 1)
	require.Len(t, f.receipts(t, r.RunID), 1)
	for id := range ids {
		assert.Equal(t, int64(1), f.sightings(t, id).Total)
	}
}

func TestDiscoveryInventoryExistingHistory(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	r := f.report(t, f.startRun(t), discoveryInventoryIP, "")
	host := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,mac_address) VALUES ($1,$2) RETURNING id",
		r.ObservedIP, discoveryInventoryMAC)
	f.exec(t, `INSERT INTO host_observations(host_id,observed_ip,observation_kind,run_id,
		observer_kind,observer_id,observer_name,observed_at)
		VALUES ($1,$2,'discovery',$3,`+serverObserverSQL+`,now())`, host, r.ObservedIP, r.RunID)
	before := hostHistorySnapshot(f.ctx, t, f.database, host)
	f.refused(t, r)
	require.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
	f.finishRun(t, r.RunID)
	r = f.report(t, f.startRun(t), discoveryInventoryIP, "")
	r.ObserverID = uuid.MustParse(serverObserverID)
	f.record(t, r)
	sighting := f.sightings(t, host).LastObservedBy
	require.NotNil(t, sighting)
	assert.Nil(t, sighting.ObservedMAC)
	assert.Equal(t, serverObserverName, sighting.ObserverName)
	assert.Equal(t, "server", sighting.ObserverKind)
	assert.Equal(t, []string{discoveryInventoryIP + " " + discoveryInventoryMAC + " true"}, f.hosts(t))
}

func TestDiscoveryInventoryMappedAddress(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	f.exec(t, "INSERT INTO hosts(ip_address,ignore_scanning) VALUES ($1,true)", discoveryInventoryIP)
	v6 := insertDiscoveryTestNetwork(f.ctx, t, f.database, "IPv6", "::/0")
	run := inventoryExec(t, f.database, `INSERT INTO discovery_jobs(network_id,network,method,status,started_at)
		VALUES ($1,'::/0','ping','running',now()) RETURNING id`, v6)
	r := f.report(t, run, "::ffff:"+discoveryInventoryIP, "")
	r.NetworkID = v6
	f.refused(t, r)
	require.Len(t, f.hosts(t), 1)

	r.NetworkID = f.network
	r.RunID = f.startRun(t)
	f.refused(t, r)
	f.exec(t, "UPDATE hosts SET ignore_scanning=false")
	result := f.record(t, r)
	assert.Equal(t, "updated", result.Outcome)
	r.ObservedIP = discoveryInventoryIP
	result.Replay = true
	assert.Equal(t, result, f.record(t, r))
	require.Len(t, f.hosts(t), 1)
	require.Equal(t, discoveryInventoryIP, f.sightings(t, result.HostID).Data[0].ObservedIP)
}

// Network deletion clears the discovery job's network_id. A delivery waiting
// on that network must not hold the job lock that the delete needs.
func TestDiscoveryInventoryNetworkDeletion(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	ctx, cancel := context.WithTimeout(f.ctx, recountRaceTimeout)
	defer cancel()
	run := f.startRun(t)
	original := f.report(t, run, discoveryInventoryIP, "")
	accepted := f.record(t, original)
	next := f.report(t, run, discoveryInventoryNewIP, "")

	tx, err := f.database.BeginTx(ctx)
	require.NoError(t, err)
	var worker sync.WaitGroup
	defer func() {
		cancel()
		_ = tx.Rollback()
		worker.Wait()
	}()
	var pid int
	require.NoError(t, tx.GetContext(ctx, &pid,
		"SELECT pg_backend_pid() FROM networks WHERE id=$1 FOR UPDATE", f.network))
	done := make(chan error, 1)
	worker.Go(func() {
		_, err := f.repo.RecordDiscoveryInventory(ctx, next)
		done <- err
	})
	require.Eventually(t, func() bool {
		var waiting bool
		return f.database.GetContext(ctx, &waiting, recountRaceWaitingQuery, pid) == nil && waiting
	}, recountRaceWait, recountRacePoll)
	_, err = tx.ExecContext(ctx, "SELECT id FROM discovery_jobs WHERE id=$1 FOR UPDATE NOWAIT", run)
	require.NoError(t, err, "delivery must wait for the network before locking the job")
	_, err = tx.ExecContext(ctx, "DELETE FROM networks WHERE id=$1", f.network)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.True(t, apierrors.IsConflict(<-done))
	require.Len(t, f.hosts(t), 1)
	accepted.Replay = true
	assert.Equal(t, accepted, f.record(t, original))
}
