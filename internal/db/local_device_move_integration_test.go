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

const moveMAC = "00:11:22:33:44:88"

type moveFixture struct {
	*discoveryInventoryFixture
	old, device, priorRun uuid.UUID
	next                  DiscoveredHost
}

func newMoveFixture(t *testing.T) *moveFixture {
	t.Helper()
	f := newDiscoveryInventoryFixture(t)
	device := inventoryExec(t, f.database, "INSERT INTO devices(name,notes) VALUES('Laptop','Work') RETURNING id")
	old := inventoryExec(t, f.database, `INSERT INTO hosts(ip_address,device_id,custom_name,tags)
        VALUES($1,$2,'Ethernet','{office}') RETURNING id`, discoveryInventoryIP, device)
	h := f.localResult(t, moveMAC)
	h.DiscoveryResponse = DiscoveryResponseARP
	require.Equal(t, inventoryUpdated, f.recordLocal(t, h).Outcome)
	f.finishRun(t, h.RunID)
	next := f.localResult(t, moveMAC)
	next.IPAddress = discoveryInventoryNewIP
	next.DiscoveryResponse = DiscoveryResponseARP
	return &moveFixture{f, old, device, h.RunID, next}
}

func (f *moveFixture) save(t *testing.T, others ...DiscoveredHost) DiscoveryInventoryResult {
	t.Helper()
	hosts := append([]DiscoveredHost{f.next}, others...)
	repo := NewDiscoveryRepository(f.database).WithLocalSweep(discoveryInventoryCIDR, nil, hosts)
	result, err := repo.RecordLocalDiscovery(f.ctx, f.next)
	require.NoError(t, err)
	return result
}

func TestLocalDeviceMove(t *testing.T) {
	f := newMoveFixture(t)
	before := hostHistorySnapshot(f.ctx, t, f.database, f.old)
	got := f.save(t)
	require.Equal(t, inventoryCreated, got.Outcome)
	require.NotEqual(t, f.old, got.HostID)
	require.False(t, got.Replay)
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, f.old))
	sighting := f.sightings(t, got.HostID).FirstDiscoveredBy
	require.NotNil(t, sighting)
	require.Equal(t, &f.device, sighting.DeviceIDAtObservation)
	var clean bool
	require.NoError(t, f.database.GetContext(f.ctx, &clean, `SELECT device_id=$2 AND custom_name IS NULL
        AND COALESCE(cardinality(tags),0)=0 FROM hosts WHERE id=$1`, got.HostID, f.device))
	assert.True(t, clean)
	repo := NewDeviceRepository(f.database)
	rows, total, err := repo.GetDeviceAssignments(f.ctx, f.device, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, rows, 2)
	link := rows[0].AutomaticLink
	require.NotNil(t, link)
	assert.Nil(t, rows[1].EndedAt)
	assert.Equal(t, rows[1].ID, link.PriorAssignmentID)
	assert.Equal(t, moveMAC, link.ObservedMAC)
	assert.Equal(t, f.priorRun, link.PriorReport.RunID)
	assert.Equal(t, f.next.RunID, link.Report.RunID)
	assert.Equal(t, f.network, link.ObservedNetworkID)
	assert.Equal(t, discoveryInventoryIP, link.PriorReport.ObservedIP)
	assert.Equal(t, discoveryInventoryNewIP, link.Report.ObservedIP)
	require.NoError(t, repo.DetachHost(f.ctx, f.device, got.HostID))
	got.Replay = true
	assert.Equal(t, got, f.save(t))
	f.finishRun(t, f.next.RunID)
	f.next.RunID = f.startRun(t)
	f.next.ObservedAt = f.now(t)
	assert.Equal(t, inventoryUpdated, f.save(t).Outcome)
	assert.Nil(t, f.sightings(t, got.HostID).LastObservedBy.DeviceIDAtObservation)
	rows, total, err = repo.GetDeviceAssignments(f.ctx, f.device, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	assert.Equal(t, "detached", rows[1].EndReason)
	assert.Equal(t, link, rows[1].AutomaticLink)
}

func (f *moveFixture) unassigned(t *testing.T, got DiscoveryInventoryResult) {
	t.Helper()
	var unlinked bool
	require.NoError(t, f.database.GetContext(f.ctx, &unlinked,
		"SELECT device_id IS NULL FROM hosts WHERE id=$1", got.HostID))
	assert.True(t, unlinked)
	assert.Nil(t, f.sightings(t, got.HostID).LastObservedBy.DeviceIDAtObservation)
	var n int
	require.NoError(t, f.database.GetContext(f.ctx, &n, "SELECT count(*) FROM device_assignment_evidence"))
	assert.Zero(t, n)
}

func TestLocalDeviceMoveAmbiguousBatch(t *testing.T) {
	for _, tc := range []struct{ name, ip, mac string }{
		{"same MAC at another IP", "198.51.100.76", "00-11-22-33-44-88"},
		{"old address answered without MAC", discoveryInventoryIP, ""},
		{"old address answered with different MAC", discoveryInventoryIP, discoveryInventoryOther},
		{"conflicting result at new IP", discoveryInventoryNewIP, discoveryInventoryOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMoveFixture(t)
			other := f.next
			other.IPAddress, other.MACAddress = tc.ip, tc.mac
			f.unassigned(t, f.save(t, other))
		})
	}
}

func TestLocalDeviceMoveGuards(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *moveFixture){
		"no response": func(_ *testing.T, f *moveFixture) {
			f.next.DiscoveryResponse = ""
		},
		"old response missing": func(t *testing.T, f *moveFixture) {
			f.exec(t, "UPDATE host_observations SET discovery_response=NULL")
		},
		"stale": func(_ *testing.T, f *moveFixture) {
			f.next.ObservedAt = f.next.ObservedAt.Add(-time.Hour)
		},
		"future": func(_ *testing.T, f *moveFixture) {
			f.next.ObservedAt = f.next.ObservedAt.Add(time.Hour)
		},
		"network changed": func(t *testing.T, f *moveFixture) {
			f.exec(t, "UPDATE networks SET cidr='198.51.100.0/25'")
		},
		"prior job failed": func(t *testing.T, f *moveFixture) {
			f.exec(t, "UPDATE discovery_jobs SET status='failed' WHERE id=$1", f.priorRun)
		},
		"infrastructure device": func(t *testing.T, f *moveFixture) {
			f.exec(t, "UPDATE devices SET manual_device_type='router'")
		},
		"router": func(t *testing.T, f *moveFixture) {
			f.exec(t, "UPDATE hosts SET device_type='router'")
		},
		"unassigned peer": func(t *testing.T, f *moveFixture) {
			f.exec(t, "INSERT INTO hosts(ip_address,mac_address) VALUES ('198.51.100.20',$1)", moveMAC)
		},
		"detach and relink": func(t *testing.T, f *moveFixture) {
			f.exec(t, "UPDATE hosts SET device_id=NULL")
			f.exec(t, "UPDATE hosts SET device_id=$1", f.device)
		},
		"different claim": func(t *testing.T, f *moveFixture) {
			f.exec(t, `WITH d AS (INSERT INTO devices(name) VALUES('Other') RETURNING id)
                UPDATE device_known_macs SET device_id=(SELECT id FROM d)`)
		},
		"detached destination": func(t *testing.T, f *moveFixture) {
			f.exec(t, "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2)", f.next.IPAddress, f.device)
			f.exec(t, "UPDATE hosts SET device_id=NULL WHERE ip_address=$1", f.next.IPAddress)
			f.exec(t, "DELETE FROM hosts WHERE ip_address=$1", f.next.IPAddress)
		},
		"keep separate": func(t *testing.T, f *moveFixture) {
			f.exec(t, `INSERT INTO device_suggestion_decisions(suggestion_id,action,host_id,observed_ip,
                device_id,device_name,confidence_score,actor_kind)
                VALUES(uuid_generate_v4(),'keep_separate',uuid_generate_v4(),$1,$2,'Laptop',85,'config_key')`,
				f.next.IPAddress, f.device)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMoveFixture(t)
			change(t, f)
			f.unassigned(t, f.save(t))
		})
	}
}

func TestLocalDeviceMoveBusy(t *testing.T) {
	for name, query := range map[string]string{
		"owner":                  "SELECT id FROM hosts WHERE mac_address=$1 FOR UPDATE",
		"concurrent device edit": "UPDATE devices SET manual_device_type='switch' WHERE $1::text IS NOT NULL",
		"device claim":           "SELECT " + lockDeviceMAC + " FROM (SELECT $1::text AS mac) candidate",
	} {
		t.Run(name, func(t *testing.T) {
			f := newMoveFixture(t)
			tx, err := f.database.BeginTx(f.ctx)
			require.NoError(t, err)
			defer rollbackTx(tx)
			_, err = tx.ExecContext(f.ctx, query, moveMAC)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
			defer cancel()
			repo := NewDiscoveryRepository(f.database).WithLocalSweep(
				discoveryInventoryCIDR, nil, []DiscoveredHost{f.next})
			result, err := repo.RecordLocalDiscovery(ctx, f.next)
			require.NoError(t, err)
			require.NoError(t, tx.Rollback())
			f.unassigned(t, result)
			assert.True(t, f.save(t).Replay)
			f.unassigned(t, result)
		})
	}
}

func TestLocalDeviceMoveRollback(t *testing.T) {
	f := newMoveFixture(t)
	f.exec(t, `CREATE FUNCTION reject_move() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN RAISE EXCEPTION 'reject link'; END; $$;
        CREATE CONSTRAINT TRIGGER reject_move AFTER INSERT ON device_assignment_evidence
        DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_move()`)
	before := f.hosts(t)
	repo := NewDiscoveryRepository(f.database).WithLocalSweep(
		discoveryInventoryCIDR, nil, []DiscoveredHost{f.next})
	got, err := repo.RecordLocalDiscovery(f.ctx, f.next)
	require.Error(t, err)
	assert.Zero(t, got)
	assert.Equal(t, before, f.hosts(t))
	assert.Empty(t, f.receipts(t, f.next.RunID))
	var unchanged bool
	require.NoError(t, f.database.GetContext(f.ctx, &unchanged, `SELECT
        (SELECT count(*) FROM host_observations)=1 AND (SELECT count(*) FROM device_address_assignments)=1
        AND NOT EXISTS (SELECT 1 FROM device_assignment_evidence)
        AND (SELECT last_seen FROM device_known_macs) < $1`, f.next.ObservedAt))
	assert.True(t, unchanged)
	f.exec(t, "DROP TRIGGER reject_move ON device_assignment_evidence")
	result := f.save(t)
	assert.Equal(t, &f.device, f.sightings(t, result.HostID).LastObservedBy.DeviceIDAtObservation)
}

func TestLocalDeviceMoveWriteError(t *testing.T) {
	f := newMoveFixture(t)
	f.exec(t, `ALTER TABLE device_assignment_evidence ADD CONSTRAINT reject_move CHECK(false)`)
	repo := NewDiscoveryRepository(f.database).WithLocalSweep(
		discoveryInventoryCIDR, nil, []DiscoveredHost{f.next})
	result, err := repo.RecordLocalDiscovery(f.ctx, f.next)
	require.Error(t, err)
	assert.Zero(t, result)
	assert.Empty(t, f.receipts(t, f.next.RunID))
	assert.Len(t, f.hosts(t), 1)
}

func TestLocalDeviceMoveExcludedSource(t *testing.T) {
	f := newMoveFixture(t)
	repo := NewDiscoveryRepository(f.database).WithLocalSweep(
		discoveryInventoryCIDR, ParseExclusionList([]string{discoveryInventoryIP}), []DiscoveredHost{f.next})
	result, err := repo.RecordLocalDiscovery(f.ctx, f.next)
	require.NoError(t, err)
	f.unassigned(t, result)
}

func TestLocalDeviceMoveLegacyDetach(t *testing.T) {
	for _, tc := range []struct {
		name, ip string
		link     bool
	}{
		{"same IP", discoveryInventoryNewIP + "/24", false},
		{"neighbor", "198.51.100.24/24", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMoveFixture(t)
			id := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2) RETURNING id",
				tc.ip, f.device)
			require.NoError(t, NewDeviceRepository(f.database).DetachHost(f.ctx, f.device, id))
			f.exec(t, "DELETE FROM hosts WHERE id=$1", id)
			result := f.save(t)
			if tc.link {
				assert.Equal(t, &f.device, f.sightings(t, result.HostID).FirstDiscoveredBy.DeviceIDAtObservation)
			} else {
				f.unassigned(t, result)
			}
		})
	}
}

func TestLocalDeviceMoveWholeSecondReport(t *testing.T) {
	f := newMoveFixture(t)
	// Model a prior job started partway through the second in which the
	// local result was reported. Its assignment was already in effect.
	when := f.next.ObservedAt.Truncate(time.Second).Add(-time.Minute)
	f.exec(t, "UPDATE device_address_assignments SET recorded_at=$1,linked_at=$1", when.Add(-time.Minute))
	f.exec(t, "UPDATE discovery_jobs SET started_at=$1 WHERE id=$2", when.Add(time.Millisecond), f.priorRun)
	f.exec(t, "UPDATE host_observations SET observed_at=$1", when)
	result := f.save(t)
	assert.Equal(t, &f.device, f.sightings(t, result.HostID).FirstDiscoveredBy.DeviceIDAtObservation)
}
