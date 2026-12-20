//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func (f *discoveryInventoryFixture) localResult(t *testing.T, mac string) DiscoveredHost {
	t.Helper()
	return DiscoveredHost{IPAddress: discoveryInventoryIP, RunID: f.startRun(t), ObservedAt: f.now(t),
		Method: "ping", Status: HostStatusUp, MACAddress: mac, ResponseTimeMS: 12}
}

func (f *discoveryInventoryFixture) recordLocal(t *testing.T, h DiscoveredHost) DiscoveryInventoryResult {
	t.Helper()
	got, err := NewDiscoveryRepository(f.database).RecordLocalDiscovery(f.ctx, h)
	require.NoError(t, err)
	return got
}

func TestLocalDiscoveryHoldsConflict(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	first := f.localResult(t, discoveryInventoryMAC)
	created := f.recordLocal(t, first)
	require.Equal(t, inventoryCreated, created.Outcome)
	f.finishRun(t, first.RunID)
	host := created.HostID
	device := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES('Printer') RETURNING id")
	f.exec(t, "UPDATE hosts SET device_id=$1, status='down', vendor='Manual', timeout_count=2 WHERE id=$2",
		device, host)
	before := hostHistorySnapshot(f.ctx, t, f.database, host)
	h := f.localResult(t, discoveryInventoryOther)
	h.Vendor, h.ResponseTimeMS = "Other", 33
	held := f.recordLocal(t, h)
	require.Equal(t, inventoryHeld, held.Outcome)
	require.Equal(t, host, held.HostID)
	require.NotEqual(t, uuid.Nil, held.CandidateID)
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
	assertCandidateRows(t, f.database, 1, 1)
	rows, _, err := f.repo.GetHostAddressCandidates(f.ctx, host, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	c := rows[0]
	assert.Equal(t, held.CandidateID, c.ID)
	assert.Equal(t, &device, c.IncumbentDeviceID)
	assert.Equal(t, discoveryInventoryMAC, c.IncumbentMAC)
	assert.Equal(t, discoveryInventoryOther, c.CandidateMAC)
	require.NotNil(t, c.IncumbentFirstReport)
	assert.Equal(t, first.RunID, c.IncumbentFirstReport.RunID)
	assert.Equal(t, h.RunID, c.FirstReport.RunID)
	assert.Equal(t, "server", c.FirstReport.ObserverKind)
	assert.Equal(t, serverObserverName, c.FirstReport.ObserverName)
	assert.True(t, h.ObservedAt.Equal(c.FirstReport.ObservedAt))
	var scoped bool
	require.NoError(t, f.database.GetContext(f.ctx, &scoped, `SELECT observed_network_id=$1 AND observed_network=$2
		AND observed_ip=$3 AND discovery_method='ping' AND observation_kind='discovery'
		FROM host_address_candidate_observations WHERE candidate_id=$4`, f.network, discoveryInventoryCIDR,
		h.IPAddress, c.ID))
	assert.True(t, scoped)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, host, c.ID,
		HostAddressDecision{Action: decisionSeparate, EvidenceVersion: c.EvidenceVersion},
		DecisionActor{Kind: "config_key"}))
	f.finishRun(t, h.RunID)
	held.Replay = true
	assert.Equal(t, held, f.recordLocal(t, h))
	next := f.localResult(t, discoveryInventoryOther)
	assert.Equal(t, c.ID, f.recordLocal(t, next).CandidateID)
	assertCandidateRows(t, f.database, 1, 2)
	rows, _, err = f.repo.GetHostAddressCandidates(f.ctx, host, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
}

func TestLocalDiscoveryAcceptsMatchingEvidence(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	h := f.localResult(t, "")
	created := f.recordLocal(t, h)
	host := created.HostID
	require.Equal(t, DiscoveryInventoryResult{HostID: host, Outcome: inventoryCreated}, created)
	f.finishRun(t, h.RunID)
	f.exec(t, "UPDATE hosts SET status='gone', vendor='Manual' WHERE id=$1", host)
	for _, mac := range []string{discoveryInventoryMAC, "02-00-00-00-01-11", ""} {
		h = f.localResult(t, mac)
		h.ResponseTimeMS = 4
		if mac != "" {
			h.Vendor = "Inferred"
		}
		got := f.recordLocal(t, h)
		require.Equal(t, DiscoveryInventoryResult{HostID: host, Outcome: inventoryUpdated}, got)
		f.finishRun(t, h.RunID)
		got.Replay = true
		if mac != "" {
			h.MACAddress = discoveryInventoryMAC
		}
		assert.Equal(t, got, f.recordLocal(t, h))
		h.ResponseTimeMS++
		_, err := NewDiscoveryRepository(f.database).RecordLocalDiscovery(f.ctx, h)
		require.True(t, apierrors.IsConflict(err))
	}
	var accepted bool
	require.NoError(t, f.database.GetContext(f.ctx, &accepted, `SELECT status='up' AND vendor='Manual'
		AND mac_address=$1 AND discovery_count=4 AND response_time_min_ms=4 AND response_time_max_ms=12
		AND response_time_ms=4 FROM hosts WHERE id=$2`, discoveryInventoryMAC, host))
	assert.True(t, accepted)
	history := f.sightings(t, host)
	assert.EqualValues(t, 4, history.Total)
	assert.Nil(t, history.FirstDiscoveredBy.ObservedMAC)
	assert.Nil(t, history.LastObservedBy.ObservedMAC)
	assertCandidateRows(t, f.database, 0, 0)
}

func TestLocalDiscoveryRollbackAndHandover(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	host := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,mac_address) VALUES($1,$2) RETURNING id",
		discoveryInventoryIP, discoveryInventoryMAC)
	h := f.localResult(t, discoveryInventoryOther)
	repo := NewDiscoveryRepository(f.database)
	f.exec(t, `ALTER TABLE discovery_inventory_receipts ADD CONSTRAINT reject_held CHECK (outcome <> 'held')`)
	_, err := repo.RecordLocalDiscovery(f.ctx, h)
	require.Error(t, err)
	assertCandidateRows(t, f.database, 0, 0)
	assert.Empty(t, f.receipts(t, h.RunID))
	f.exec(t, "ALTER TABLE discovery_inventory_receipts DROP CONSTRAINT reject_held")
	held := f.recordLocal(t, h)
	f.finishRun(t, h.RunID)
	late := f.localResult(t, discoveryInventoryOther)
	f.exec(t, "UPDATE hosts SET retired_at=clock_timestamp() WHERE id=$1", host)
	successor := inventoryExec(t, f.database,
		"INSERT INTO hosts(ip_address) VALUES ($1) RETURNING id", discoveryInventoryIP)
	before := hostHistorySnapshot(f.ctx, t, f.database, successor)
	held.Replay = true
	assert.Equal(t, held, f.recordLocal(t, h))
	late.ObservedAt = f.now(t)
	_, err = repo.RecordLocalDiscovery(f.ctx, late)
	require.True(t, apierrors.IsConflict(err))
	assert.Empty(t, f.receipts(t, late.RunID))
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, successor))
}

func TestLocalDiscoveryConcurrentReports(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	h := f.localResult(t, discoveryInventoryMAC)
	other := h
	other.RunID = f.overlappingRun(t)
	other.MACAddress = discoveryInventoryOther
	repo := NewDiscoveryRepository(f.database)
	type outcome struct {
		result DiscoveryInventoryResult
		err    error
	}
	done := make(chan outcome, 4)
	for _, report := range []DiscoveredHost{h, other, h, other} {
		go func() {
			got, err := repo.RecordLocalDiscovery(f.ctx, report)
			done <- outcome{got, err}
		}()
	}
	counts := map[string]int{}
	var host uuid.UUID
	for range cap(done) {
		got := <-done
		require.NoError(t, got.err)
		if host == uuid.Nil {
			host = got.result.HostID
		}
		assert.Equal(t, host, got.result.HostID)
		if !got.result.Replay {
			counts[got.result.Outcome]++
		}
	}
	assert.Equal(t, map[string]int{inventoryCreated: 1, inventoryHeld: 1}, counts)
	assertCandidateRows(t, f.database, 1, 1)
	assert.EqualValues(t, 1, f.sightings(t, host).Total)
}

func TestLocalDiscoveryUnconfirmedConflict(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	h := f.localResult(t, discoveryInventoryMAC)
	host := f.recordLocal(t, h).HostID
	before := hostHistorySnapshot(f.ctx, t, f.database, host)
	h.ObservedAt = time.Time{}
	h.MACAddress = discoveryInventoryOther
	repo := NewDiscoveryRepository(f.database)
	require.NoError(t, repo.UpdateDiscoveredHost(f.ctx, &h))
	_, err := repo.RecordLocalDiscovery(f.ctx, h)
	require.Error(t, err)
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
	assertCandidateRows(t, f.database, 0, 0)
}

func TestLocalDiscoveryClosedAndInvalidReports(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	repo := NewDiscoveryRepository(f.database)
	h := f.localResult(t, discoveryInventoryMAC)
	bad := h
	bad.MACAddress = "ff:ff:ff:ff:ff:ff"
	_, err := repo.RecordLocalDiscovery(f.ctx, bad)
	require.Error(t, err)
	f.finishRun(t, h.RunID)
	_, err = repo.RecordLocalDiscovery(f.ctx, h)
	require.True(t, apierrors.IsConflict(err))
	assert.Empty(t, f.receipts(t, h.RunID))
	assert.Empty(t, f.hosts(t))
}

func TestLocalDiscoveryDeviceClaims(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	h := f.localResult(t, discoveryInventoryMAC)
	owner := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	other := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
	host := inventoryExec(t, f.database, `INSERT INTO hosts(ip_address,device_id,last_seen)
		VALUES ($1,$2,now()+interval '1 day') RETURNING id`, h.IPAddress, owner)
	before := hostHistorySnapshot(f.ctx, t, f.database, host)
	f.exec(t, "INSERT INTO device_known_macs(device_id,mac_address) VALUES ($1,$2)", other, h.MACAddress)
	repo := NewDiscoveryRepository(f.database)
	unconfirmed := h
	unconfirmed.ObservedAt = time.Time{}
	require.NoError(t, repo.UpdateDiscoveredHost(f.ctx, &unconfirmed))
	claims := func() string {
		t.Helper()
		var snapshot string
		require.NoError(t, f.database.GetContext(f.ctx, &snapshot, `SELECT jsonb_build_object(
			'devices', (SELECT jsonb_agg(d ORDER BY id) FROM devices d),
			'known', (SELECT jsonb_agg(m ORDER BY mac_address) FROM device_known_macs m))::text`))
		return snapshot
	}
	previous := claims()
	_, err := repo.RecordLocalDiscovery(f.ctx, h)
	require.True(t, apierrors.IsConflict(err))
	assert.Equal(t, previous, claims())
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
	assert.Empty(t, f.receipts(t, h.RunID))
	f.exec(t, "DELETE FROM device_known_macs WHERE device_id=$1", other)
	f.exec(t, "INSERT INTO hosts(ip_address,device_id,mac_address) VALUES ($1,$2,$3)",
		discoveryInventoryNewIP, other, h.MACAddress)
	previous = claims()
	_, err = repo.RecordLocalDiscovery(f.ctx, h)
	require.True(t, apierrors.IsConflict(err))
	assert.Equal(t, previous, claims())
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
	assert.Empty(t, f.receipts(t, h.RunID))
	f.exec(t, "UPDATE hosts SET retired_at=now() WHERE device_id=$1", other)
	require.Equal(t, inventoryUpdated, f.recordLocal(t, h).Outcome)
	var accepted bool
	require.NoError(t, f.database.GetContext(f.ctx, &accepted, `SELECT h.device_id=$1 AND h.last_seen>now()
		AND m.mac_address=h.mac_address AND m.mac_address=$2
		FROM hosts h JOIN device_known_macs m USING(device_id) WHERE h.id=$3`, owner, h.MACAddress, host))
	assert.True(t, accepted)
	assert.Equal(t, &owner, f.sightings(t, host).LastObservedBy.DeviceIDAtObservation)
}

// The first run can wait for its job lock while a second run creates a host.
// NOW() in the waiting transaction then predates even the host's first_seen.
func TestLocalDiscoveryOverlappingTimestamps(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	h := f.localResult(t, "")
	tx, err := f.database.BeginTx(f.ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	var started time.Time
	require.NoError(t, tx.GetContext(f.ctx, &started, "SELECT now()"))
	other := h
	other.RunID = f.overlappingRun(t)
	id := f.recordLocal(t, other).HostID
	run, err := h.lockLocalRun(f.ctx, tx)
	require.NoError(t, err)
	report := MACEnrichmentReport{RunID: h.RunID, ObservedIP: h.IPAddress, ObservedAt: h.ObservedAt,
		ObserverID: uuid.MustParse(serverObserverID), ObserverName: serverObserverName}
	got, err := h.storeLocal(f.ctx, tx, report, run)
	require.NoError(t, err)
	assert.Equal(t, id, got.HostID)
	var ordered bool
	require.NoError(t, tx.GetContext(f.ctx, &ordered,
		`SELECT first_seen > $1 AND last_seen >= first_seen AND o.recorded_at >= first_seen
		FROM hosts h JOIN host_observations o ON o.host_id=h.id WHERE h.id=$2 AND o.run_id=$3`, started, id, h.RunID))
	assert.True(t, ordered)
}
