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

func TestDeviceAssignmentHistory(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	repo := NewDeviceRepository(f.database)
	id := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	page := func(offset, limit, want int) []DeviceAddressAssignment {
		t.Helper()
		rows, n, err := repo.GetDeviceAssignments(f.ctx, id, offset, limit)
		require.NoError(t, err)
		assert.EqualValues(t, want, n)
		require.NotNil(t, rows)
		return rows
	}
	assert.Empty(t, page(0, 5, 0))
	_, _, err := repo.GetDeviceAssignments(f.ctx, uuid.New(), 0, 5)
	assert.True(t, apierrors.IsNotFound(err))
	old := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2) RETURNING id",
		discoveryInventoryIP, id)
	f.exec(t, "UPDATE networks SET name='Changed' WHERE id=$1", f.network)
	f.exec(t, "UPDATE hosts SET retired_at=clock_timestamp() WHERE id=$1", old)
	f.exec(t, "INSERT INTO hosts(ip_address) VALUES ($1)", discoveryInventoryIP)
	live := inventoryExec(t, f.database,
		"INSERT INTO hosts(ip_address,device_id) VALUES ('2001:db8::2',$1) RETURNING id", id)
	gone := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2) RETURNING id",
		discoveryInventoryNewIP, id)
	f.exec(t, "DELETE FROM hosts WHERE id=$1", gone)
	current := page(0, 1, 3)
	require.Len(t, current, 1)
	assert.Equal(t, live, current[0].HostID)
	assert.Equal(t, "2001:db8::2", current[0].IPAddress)
	assert.True(t, current[0].HostAvailable)
	assert.Nil(t, current[0].EndedAt)
	assert.Equal(t, []AssignmentNetwork{}, current[0].Networks)
	past := page(1, 2, 3)
	require.Len(t, past, 2)
	assert.Equal(t, gone, past[0].HostID)
	assert.False(t, past[0].HostAvailable)
	assert.Equal(t, "host_deleted", past[0].EndReason)
	assert.Equal(t, old, past[1].HostID)
	assert.True(t, past[1].HostAvailable)
	assert.Equal(t, "retired", past[1].EndReason)
	assert.Equal(t, discoveryInventoryIP, past[1].IPAddress)
	assert.Equal(t, []AssignmentNetwork{{ID: f.network, CIDR: discoveryInventoryCIDR, Name: "inventory"}},
		past[1].Networks)
	assert.Empty(t, page(3, 2, 3))
}

func TestDeviceAssignmentSightingBounds(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	device := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	host := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2) RETURNING id",
		discoveryInventoryIP, device)
	// Give the same device two links to the same host with a gap between them.
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f.exec(t, "UPDATE hosts SET device_id=NULL WHERE id=$1", host)
	f.exec(t, `UPDATE device_address_assignments SET linked_at=NULL, recorded_at=$1, ended_at=$2
		WHERE host_id=$3`, start, start.Add(3*time.Hour), host)
	f.exec(t, "UPDATE hosts SET device_id=$1 WHERE id=$2", device, host)
	f.exec(t, `UPDATE device_address_assignments SET recorded_at=$1,linked_at=$1
		WHERE host_id=$2 AND ended_at IS NULL`, start.Add(5*time.Hour), host)
	add := func(hour int, owner any, ip string) {
		t.Helper()
		f.exec(t, `INSERT INTO host_observations (host_id,observed_ip,device_id_at_observation,observation_kind,
			run_id,observer_kind,observer_id,observer_name,observed_at)
			VALUES ($1,$2,$3,'scan',$4,`+serverObserverSQL+`,$5)`,
			host, ip, owner, uuid.New(), start.Add(time.Duration(hour)*time.Hour))
	}
	for _, hour := range []int{-1, 0, 2, 3, 4, 5, 7} {
		add(hour, device, discoveryInventoryIP)
	}
	add(8, nil, discoveryInventoryIP)
	add(9, uuid.New(), discoveryInventoryIP)
	add(10, device, discoveryInventoryNewIP)
	rows, n, err := NewDeviceRepository(f.database).GetDeviceAssignments(f.ctx, device, 0, 5)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	require.Len(t, rows, 2)
	current, prior := rows[0], rows[1]
	assert.True(t, current.HostAvailable)
	assert.False(t, prior.HostAvailable)
	assert.Nil(t, prior.LinkedAt)
	assert.Equal(t, "detached", prior.EndReason)
	assert.Equal(t, start, prior.RecordedAt)
	require.NotNil(t, prior.FirstObservedAt)
	assert.Equal(t, start, *prior.FirstObservedAt)
	require.NotNil(t, prior.LastObservedAt)
	assert.Equal(t, start.Add(2*time.Hour), *prior.LastObservedAt)
	require.NotNil(t, current.FirstObservedAt)
	assert.Equal(t, start.Add(5*time.Hour), *current.FirstObservedAt)
	require.NotNil(t, current.LastObservedAt)
	assert.Equal(t, start.Add(7*time.Hour), *current.LastObservedAt)
}

func TestDeviceAssignmentAutomaticLinkHistory(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	f := seedLocalAssignmentEvidence(t, database)
	repo := NewDeviceRepository(database)
	page := func(offset, total int) DeviceAddressAssignment {
		t.Helper()
		rows, n, err := repo.GetDeviceAssignments(ctx, f.device, offset, 1)
		require.NoError(t, err)
		require.EqualValues(t, total, n)
		require.Len(t, rows, 1)
		return rows[0]
	}
	// Identical MACs alone never imply an automatic association.
	assert.Nil(t, page(0, 2).AutomaticLink)
	f.exec(t, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	link := page(0, 2)
	require.Equal(t, f.current, link.ID)
	require.NotNil(t, link.AutomaticLink)
	assert.Nil(t, page(1, 2).AutomaticLink)
	var earlier, later, recorded time.Time
	require.NoError(t, database.QueryRowContext(ctx, `SELECT prior_observed_at,observed_at,recorded_at
		FROM device_assignment_evidence WHERE assignment_id=$1`, f.current).Scan(&earlier, &later, &recorded))
	want := &AutomaticDeviceLink{
		Reason: "discovery_mac_match", PriorAssignmentID: f.prior, ObservedMAC: "00:11:22:33:44:55",
		ObservedNetworkID: f.network, ObservedNetwork: discoveryInventoryCIDR,
		ObserverKind: "server", ObserverID: uuid.MustParse(serverObserverID), RecordedAt: recorded.UTC(),
		PriorReport: AssignmentReport{RunID: f.priorRun, ObservedIP: discoveryInventoryIP,
			ObserverName: "Original", ObservedAt: earlier.UTC(), DiscoveryMethod: "ping"},
		Report: AssignmentReport{RunID: f.run, ObservedIP: discoveryInventoryNewIP,
			ObserverName: "Renamed", ObservedAt: later.UTC(), DiscoveryMethod: "arp"},
	}
	assert.Equal(t, want, link.AutomaticLink)
	// The same device can be linked to the very same host again. Only the
	// original interval carries the evidence, even after its sources disappear.
	f.exec(t, "UPDATE hosts SET device_id=NULL WHERE id=$1", link.HostID)
	f.exec(t, "UPDATE hosts SET device_id=$1 WHERE id=$2", f.device, link.HostID)
	assert.Nil(t, page(0, 3).AutomaticLink)
	assert.Equal(t, want, page(2, 3).AutomaticLink)
	f.exec(t, "DELETE FROM hosts")
	f.exec(t, "DELETE FROM networks")
	f.exec(t, "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2)", discoveryInventoryNewIP, f.device)
	assert.Nil(t, page(0, 4).AutomaticLink)
	historical := page(2, 4)
	assert.Equal(t, f.current, historical.ID)
	assert.False(t, historical.HostAvailable)
	assert.Nil(t, historical.FirstObservedAt)
	assert.Equal(t, want, historical.AutomaticLink)
}
