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

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestHostObservationHistory(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	const ip = "192.0.2.247"
	now := time.Now().UTC().Truncate(time.Second)
	discovery, scan, device := uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO discovery_jobs (id, network, method, status, completed_at)
		VALUES ($1, '192.0.2.0/24', 'ping', 'running', NULL)`, discovery)
	t.Cleanup(func() { exec("DELETE FROM discovery_jobs WHERE id=$1", discovery) })
	exec(`INSERT INTO scan_jobs (id, status, started_at, completed_at) VALUES ($1, 'completed', NOW(), NOW())`, scan)
	t.Cleanup(func() { exec("DELETE FROM scan_jobs WHERE id=$1", scan) })
	exec(`INSERT INTO devices (id, name) VALUES ($1, 'Office')`, device)
	t.Cleanup(func() { exec("DELETE FROM devices WHERE id=$1", device) })

	d := NewDiscoveryRepository(database)
	h := &DiscoveredHost{IPAddress: ip, Status: HostStatusUp, Method: "ping", RunID: discovery, ObservedAt: now}
	require.NoError(t, d.InsertDiscoveredHost(ctx, h))
	exec("UPDATE discovery_jobs SET status='completed', completed_at=NOW() WHERE id=$1", discovery)
	t.Cleanup(func() { exec("DELETE FROM hosts WHERE ip_address=$1", ip) })
	exec("UPDATE hosts SET device_id=$1 WHERE ip_address=$2", device, ip)
	repo := NewHostRepository(database)
	host, err := repo.UpsertForScan(ctx, IPAddr{IP: net.ParseIP(ip)}, HostStatusUp, "")
	require.NoError(t, err)
	require.Equal(t, &device, host.DeviceID)
	batch := []ServerScanSighting{{
		HostID: host.ID, ObservedIP: ip, DeviceID: host.DeviceID, ObservedAt: now.Add(time.Minute),
	}}
	require.NoError(t, repo.RecordServerScans(ctx, scan, batch))
	exec("UPDATE hosts SET device_id=NULL WHERE id=$1", host.ID)
	// Replays must not rewrite either the device snapshot or the observation time.
	batch[0].DeviceID = nil
	batch[0].ObservedAt = now.Add(time.Hour)
	require.NoError(t, repo.RecordServerScans(ctx, scan, batch))
	require.NoError(t, d.UpdateDiscoveredHost(ctx, h))
	h.ObservedAt = now.Add(time.Hour)
	require.True(t, apierrors.IsConflict(d.UpdateDiscoveredHost(ctx, h)))

	agent := uuid.New()
	exec(`INSERT INTO host_observations (host_id, observed_ip, observer_kind, observer_id, observer_name,
		observation_kind, run_id, observed_at) VALUES ($1,$2,'agent',$3,'Office','enrichment',$4,$5)`,
		host.ID, ip, agent, uuid.New(), now.Add(2*time.Minute))
	read := func(offset int) *HostObservationHistory {
		t.Helper()
		history, err := repo.GetHostObservations(ctx, host.ID, offset, 1)
		require.NoError(t, err)
		return history
	}
	page := read(1)
	require.Len(t, page.Data, 1)
	assert.Equal(t, int64(3), page.Total)
	require.NotNil(t, page.FirstDiscoveredBy)
	require.NotNil(t, page.LastObservedBy)
	assert.Equal(t, "server", page.FirstDiscoveredBy.ObserverKind)
	assert.Equal(t, discovery, page.FirstDiscoveredBy.RunID)
	assert.True(t, page.FirstDiscoveredBy.RunAvailable)
	assert.Equal(t, agent, page.LastObservedBy.ObserverID)
	assert.Equal(t, page.LastObservedBy, page.LastEnrichedBy)
	assert.False(t, page.LastObservedBy.RunAvailable)
	assert.Equal(t, scan, page.Data[0].RunID)
	assert.True(t, page.Data[0].RunAvailable)
	assert.Equal(t, &device, page.Data[0].DeviceIDAtObservation)
	assert.Equal(t, ip, page.Data[0].ObservedIP)
	assert.Equal(t, page.FirstDiscoveredBy.ObserverID, page.Data[0].ObserverID)

	exec("DELETE FROM scan_jobs WHERE id=$1", scan)
	assert.False(t, read(1).Data[0].RunAvailable)
	// A late report cannot take credit for creating the host.
	exec(`INSERT INTO host_observations (host_id, observed_ip, observer_kind, observer_id, observer_name,
		observation_kind, run_id, observed_at) VALUES ($1,$2,'agent',$3,'Old name','discovery',$4,$5)`,
		host.ID, ip, agent, uuid.New(), now.Add(-time.Minute))
	h.RunID, h.ObservedAt = uuid.New(), now.Add(3*time.Minute)
	require.NoError(t, d.UpdateDiscoveredHost(ctx, h))
	empty := read(10)
	assert.Equal(t, []HostObservation{}, empty.Data)
	assert.Equal(t, int64(5), empty.Total)
	assert.Equal(t, page.FirstDiscoveredBy, empty.FirstDiscoveredBy)
	assert.Equal(t, "Old name", read(4).Data[0].ObserverName)
	assert.Equal(t, h.RunID, empty.LastObservedBy.RunID)
	assert.False(t, empty.LastObservedBy.RunAvailable)
}

func TestHostObservationUnconfirmed(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	const ip = "192.0.2.248"
	h := &DiscoveredHost{
		IPAddress: ip, Status: HostStatusUp, Method: DiscoveryMethodDNS, RunID: uuid.New(), ObservedAt: time.Now(),
	}
	require.NoError(t, NewDiscoveryRepository(database).InsertDiscoveredHost(ctx, h))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address=$1", ip) })
	var hostID uuid.UUID
	require.NoError(t, database.GetContext(ctx, &hostID, "SELECT id FROM hosts WHERE ip_address=$1", ip))
	history, err := NewHostRepository(database).GetHostObservations(ctx, hostID, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, []HostObservation{}, history.Data)
	assert.Nil(t, history.FirstDiscoveredBy)
	assert.Nil(t, history.LastObservedBy)
	assert.Nil(t, history.LastEnrichedBy)

	// A discovery of a pre-existing host provides evidence of presence only.
	h.Method, h.RunID = "ping", uuid.New()
	require.NoError(t, NewDiscoveryRepository(database).UpdateDiscoveredHost(ctx, h))
	history, err = NewHostRepository(database).GetHostObservations(ctx, hostID, 0, 10)
	require.NoError(t, err)
	assert.Nil(t, history.FirstDiscoveredBy)
	require.NotNil(t, history.LastObservedBy)
	assert.Equal(t, h.RunID, history.LastObservedBy.RunID)
	assert.Nil(t, history.LastEnrichedBy)
}

func TestHostObservationScanBatchSurvivesHostDeletion(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	const ip = "192.0.2.249"
	host, err := repo.UpsertForScan(ctx, IPAddr{IP: net.ParseIP(ip)}, HostStatusUp, "")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", host.ID) })
	run := uuid.New()
	require.NoError(t, repo.RecordServerScans(ctx, run, []ServerScanSighting{
		{HostID: uuid.New(), ObservedIP: "192.0.2.250", ObservedAt: time.Now()},
		{HostID: host.ID, ObservedIP: ip, ObservedAt: time.Now()},
	}))
	history, err := repo.GetHostObservations(ctx, host.ID, 0, 10)
	require.NoError(t, err)
	require.Len(t, history.Data, 1)
	assert.Equal(t, run, history.Data[0].RunID)
	assert.Nil(t, history.FirstDiscoveredBy)
}

func TestHostObservationAgentOriginAfterServerUpdate(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	const ip = "192.0.2.246"
	hostID, agent := uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, "INSERT INTO hosts (id, ip_address) VALUES ($1, $2)", hostID, ip)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", hostID) })
	_, err = database.ExecContext(ctx, `INSERT INTO host_observations
		(host_id, observed_ip, observer_kind, observer_id, observer_name, observation_kind,
		 run_id, observed_at, created_host)
		VALUES ($1, $2, 'agent', $3, 'Branch office', 'discovery', $4, NOW() - interval '1 day', true)`,
		hostID, ip, agent, uuid.New())
	require.NoError(t, err)
	require.NoError(t, NewDiscoveryRepository(database).UpdateDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: ip, Status: HostStatusUp, Method: "ping", RunID: uuid.New(), ObservedAt: time.Now(),
	}))
	history, err := NewHostRepository(database).GetHostObservations(ctx, hostID, 0, 1)
	require.NoError(t, err)
	require.NotNil(t, history.FirstDiscoveredBy)
	assert.Equal(t, agent, history.FirstDiscoveredBy.ObserverID)
	require.NotNil(t, history.LastObservedBy)
	assert.Equal(t, "server", history.LastObservedBy.ObserverKind)
}

// The latest enrichment can be outside the visible page. Only the observed
// time of accepted evidence matters, even when review or delivery is delayed.
func TestHostObservationEnrichmentHistory(t *testing.T) {
	f, network := enrichmentFixture(t, false)
	record := func(report MACConflictReport) MACEnrichmentResult {
		t.Helper()
		result, err := f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), report)
		require.NoError(t, err)
		return result
	}
	current := f.report(macConflictIncumbent)
	require.Equal(t, uuid.Nil, record(current).CandidateID)
	delayed := f.report(macConflictIncumbent)
	delayed.ObservedAt = current.ObservedAt.Add(-time.Hour)
	delayed.ObserverName = "Previous agent"
	require.Equal(t, uuid.Nil, record(delayed).CandidateID)

	held := f.report(macConflictCandidate)
	held.ObservedAt = current.ObservedAt.Add(time.Hour)
	held.ObserverName = "New agent"
	candidate := record(held).CandidateID
	require.NotEqual(t, uuid.Nil, candidate)
	scan := uuid.New()
	require.NoError(t, f.repo.RecordServerScans(f.ctx, scan, []ServerScanSighting{{
		HostID: f.host, ObservedIP: macConflictIP, ObservedAt: held.ObservedAt.Add(time.Hour),
	}}))

	page, err := f.repo.GetHostObservations(f.ctx, f.host, 0, 1)
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	assert.Equal(t, scan, page.Data[0].RunID)
	require.NotNil(t, page.LastEnrichedBy)
	assert.Equal(t, current.RunID, page.LastEnrichedBy.RunID)
	assert.Equal(t, current.ObserverID, page.LastEnrichedBy.ObserverID)
	assert.Equal(t, &current.MAC, page.LastEnrichedBy.ObservedMAC)

	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, candidate,
		f.reviewMerge(t), DecisionActor{Kind: "config_key"}))
	empty, err := f.repo.GetHostObservations(f.ctx, f.host, 10, 1)
	require.NoError(t, err)
	assert.Empty(t, empty.Data)
	assert.Equal(t, page.LastObservedBy, empty.LastObservedBy)
	require.NotNil(t, empty.LastEnrichedBy)
	assert.Equal(t, held.RunID, empty.LastEnrichedBy.RunID)
	assert.Equal(t, held.ObserverName, empty.LastEnrichedBy.ObserverName)
	assert.Equal(t, held.ObservedAt, empty.LastEnrichedBy.ObservedAt)
	assert.Equal(t, &held.MAC, empty.LastEnrichedBy.ObservedMAC)
}
