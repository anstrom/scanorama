//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *discoveryInventoryFixture) overlappingRun(t *testing.T) uuid.UUID {
	t.Helper()
	network := insertDiscoveryTestNetwork(f.ctx, t, f.database, "nested", "198.51.100.0/25")
	return inventoryExec(t, f.database, `INSERT INTO discovery_jobs(network,network_id,method,status,started_at)
		VALUES ('198.51.100.0/25',$1,'ping','running',now()) RETURNING id`, network)
}

func (f *discoveryInventoryFixture) diff(t *testing.T, run uuid.UUID) *DiscoveryDiff {
	t.Helper()
	diff, err := NewDiscoveryRepository(f.database).GetDiscoveryDiff(f.ctx, run)
	require.NoError(t, err)
	return diff
}

func TestDiscoveryAttributionOverlappingRuns(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	existing := inventoryExec(t, f.database, `INSERT INTO hosts(ip_address,status,first_seen)
		VALUES ($1,'down',now()-interval '1 day') RETURNING id`, discoveryInventoryIP)
	first, other := f.startRun(t), f.overlappingRun(t)
	when := f.now(t).Add(-time.Hour) // Observer time need not match the server clock.
	d := NewDiscoveryRepository(f.database)
	h := DiscoveredHost{RunID: first, ObservedAt: when, Method: "ping", Status: HostStatusUp,
		IPAddress: discoveryInventoryNewIP, MACAddress: discoveryInventoryMAC}
	require.NoError(t, d.InsertDiscoveredHost(f.ctx, &h))
	h.IPAddress = discoveryInventoryIP
	h.MACAddress = ""
	require.NoError(t, d.UpdateDiscoveredHost(f.ctx, &h))
	// A rediscovery by a different run is a sighting, not another transition.
	h.RunID = other
	require.NoError(t, d.UpdateDiscoveredHost(f.ctx, &h))
	h.IPAddress = discoveryInventoryNewIP
	require.NoError(t, d.UpdateDiscoveredHost(f.ctx, &h))
	// A scan with the same UUID and an unrelated manual edit must not count.
	f.exec(t, "INSERT INTO hosts(ip_address) VALUES ('198.51.100.19')")
	f.exec(t, `INSERT INTO host_observations(host_id,observed_ip,observation_kind,run_id,
		observer_kind,observer_id,observer_name,observed_at,created_host)
		SELECT id,ip_address,'scan',$1,`+serverObserverSQL+`,now(),true
		FROM hosts WHERE ip_address='198.51.100.19'`, other)
	f.exec(t, "UPDATE hosts SET status='gone',mac_address=$1,last_seen=now()", discoveryInventoryOther)
	f.finishRun(t, first)
	f.finishRun(t, other)
	got := f.diff(t, first)
	require.Len(t, got.NewHosts, 1)
	assert.Equal(t, discoveryInventoryNewIP, got.NewHosts[0].IPAddress)
	assert.Equal(t, HostStatusUp, got.NewHosts[0].Status)
	require.NotNil(t, got.NewHosts[0].MACAddress)
	assert.Equal(t, discoveryInventoryMAC, *got.NewHosts[0].MACAddress)
	require.Len(t, got.ChangedHosts, 1)
	changed := got.ChangedHosts[0]
	assert.Equal(t, existing, changed.ID)
	require.NotNil(t, changed.PreviousStatus)
	assert.Equal(t, HostStatusDown, *changed.PreviousStatus)
	assert.Equal(t, HostStatusUp, changed.Status)
	assert.True(t, when.Equal(changed.LastSeen))
	assert.Nil(t, changed.MACAddress)
	assert.Equal(t, 1, got.UnchangedCount)
	second := f.diff(t, other)
	assert.Empty(t, second.NewHosts)
	assert.Empty(t, second.ChangedHosts)
	assert.Equal(t, 3, second.UnchangedCount)
	checkDiscoveryActivity(t, f, first, other)
}

func checkDiscoveryActivity(t *testing.T, f *discoveryInventoryFixture, first, other uuid.UUID) {
	t.Helper()
	events, err := NewActivityRepository(f.database).ListRecentActivity(f.ctx, 20)
	require.NoError(t, err)
	counts := map[string][2]int{}
	for i := range events {
		ev := &events[i]
		if ev.Kind == ActivityKindDiscovery {
			counts[ev.ID] = [2]int{ev.NewHosts, ev.ChangedHosts}
		}
	}
	assert.Equal(t, map[string][2]int{first.String(): {1, 1}, other.String(): {0, 0}}, counts)
}

func TestDiscoveryAttributionInventory(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	host := inventoryExec(t, f.database, `INSERT INTO hosts(ip_address,status,first_seen)
		VALUES ($1,'unknown',NULL) RETURNING id`, discoveryInventoryIP)
	first := f.startRun(t)
	report := f.report(t, first, discoveryInventoryIP, discoveryInventoryMAC)
	f.record(t, report)
	require.True(t, f.record(t, report).Replay)
	f.record(t, f.report(t, first, discoveryInventoryNewIP, ""))
	f.finishRun(t, first)
	f.exec(t, "UPDATE hosts SET status='down' WHERE id=$1", host)
	second := f.startRun(t)
	held := f.record(t, f.report(t, second, discoveryInventoryIP, discoveryInventoryOther))
	require.Equal(t, inventoryHeld, held.Outcome)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, host, held.CandidateID,
		discoveryMerge(t, f, host), DecisionActor{Kind: "config_key"}))
	f.finishRun(t, second)
	diff := f.diff(t, first)
	require.Len(t, diff.ChangedHosts, 1)
	changed := diff.ChangedHosts[0]
	require.NotNil(t, changed.PreviousStatus)
	assert.Equal(t, HostStatusUnknown, *changed.PreviousStatus)
	assert.Equal(t, HostStatusUp, changed.Status)
	assert.Equal(t, &report.MAC, changed.MACAddress)
	assert.Nil(t, changed.FirstSeen)
	assert.Empty(t, f.diff(t, second).ChangedHosts, "accepting an old report did not change reachability")
	checkDiscoveryActivity(t, f, first, second)
}

func discoveryMerge(t *testing.T, f *discoveryInventoryFixture, host uuid.UUID) HostAddressDecision {
	t.Helper()
	rows, _, err := f.repo.GetHostAddressCandidates(f.ctx, host, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return HostAddressDecision{Action: decisionMerge, EvidenceVersion: rows[0].EvidenceVersion}
}
