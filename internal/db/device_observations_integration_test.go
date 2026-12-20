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

func TestDeviceObservationsOwnership(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	f := seedLocalAssignmentEvidence(t, database)
	repo := NewDeviceRepository(database)
	page := func(device uuid.UUID, want int) []DeviceObservation {
		t.Helper()
		rows, n, err := repo.GetDeviceObservations(ctx, device, 0, 5)
		require.NoError(t, err)
		require.Len(t, rows, want)
		assert.EqualValues(t, want, n)
		assert.NotNil(t, rows)
		return rows
	}
	_, _, err := repo.GetDeviceObservations(ctx, uuid.New(), 0, 5)
	assert.True(t, apierrors.IsNotFound(err))
	other := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Printer') RETURNING id")
	page(other, 0)
	f.exec(t, `INSERT INTO discovery_jobs (id,network,method,status,completed_at)
		VALUES ($1,$2,'arp','completed',now())`, f.run, discoveryInventoryCIDR)
	original := page(f.device, 2)
	var linking DeviceObservation
	for _, row := range original {
		assert.Equal(t, &f.device, row.DeviceIDAtObservation)
		assert.Equal(t, &f.network, row.ObservedNetworkID)
		assert.Equal(t, strPtr(discoveryInventoryCIDR), row.ObservedNetwork)
		assert.Equal(t, strPtr("00:11:22:33:44:55"), row.ObservedMAC)
		assert.Equal(t, strPtr("arp-response"), row.DiscoveryResponse)
		if row.RunID == f.run {
			linking = row
		}
	}
	require.Equal(t, f.run, linking.RunID)
	assert.True(t, linking.RunAvailable)
	assert.Equal(t, discoveryInventoryNewIP, linking.ObservedIP)
	assert.Equal(t, "Renamed", linking.ObserverName)
	assert.Equal(t, strPtr("arp"), linking.DiscoveryMethod)

	// Detach, record an unassigned sighting and reassign both hosts.
	f.exec(t, "UPDATE hosts SET device_id=NULL, mac_address=NULL")
	f.exec(t, `INSERT INTO host_observations (host_id,observed_ip,observation_kind,run_id,
		observer_kind,observer_id,observer_name,observed_at)
		SELECT id,ip_address,'scan',$1,`+serverObserverSQL+`,now() FROM hosts`, uuid.New())
	f.exec(t, "UPDATE hosts SET device_id=$1", other)
	assert.Equal(t, original, page(f.device, 2))
	page(other, 0)
	f.exec(t, "UPDATE hosts SET retired_at=clock_timestamp() WHERE id=$1", linking.HostID)
	next := inventoryExec(t, database, "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2) RETURNING id",
		linking.ObservedIP, other)
	f.exec(t, `INSERT INTO host_observations (host_id,observed_ip,device_id_at_observation,
		observation_kind,run_id,observer_kind,observer_id,observer_name,observed_at)
		VALUES ($1,$2,$3,'enrichment',$4,'agent',$5,'Office',now())`,
		next, linking.ObservedIP, other, uuid.New(), uuid.New())
	assert.Equal(t, original, page(f.device, 2))
	newRow := page(other, 1)[0]
	assert.Equal(t, next, newRow.HostID)
	assert.Equal(t, "Office", newRow.ObserverName)
	assert.Nil(t, newRow.ObservedMAC)
	assert.False(t, newRow.RunAvailable)
	f.exec(t, "DELETE FROM discovery_jobs WHERE id=$1", f.run)
	for _, row := range page(f.device, 2) {
		assert.False(t, row.RunAvailable)
	}
	f.exec(t, "DELETE FROM hosts WHERE id=$1", linking.HostID)
	assert.Equal(t, f.priorRun, page(f.device, 1)[0].RunID)
	assert.Equal(t, newRow, page(other, 1)[0])
}

func TestDeviceObservationPages(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	id := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	repo := NewDeviceRepository(f.database)
	const host = "INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2) RETURNING id"
	first := inventoryExec(t, f.database, host, discoveryInventoryIP, id)
	second := inventoryExec(t, f.database, host, discoveryInventoryNewIP, id)
	run := inventoryExec(t, f.database, `INSERT INTO scan_jobs (status,started_at,completed_at)
		VALUES ('completed',now(),now()) RETURNING id`)
	now := f.now(t)
	batch := []ServerScanSighting{
		{HostID: first, ObservedIP: discoveryInventoryIP, DeviceID: &id, ObservedAt: now},
		{HostID: second, ObservedIP: discoveryInventoryNewIP, DeviceID: &id, ObservedAt: now},
	}
	hosts := NewHostRepository(f.database)
	require.NoError(t, hosts.RecordServerScans(f.ctx, run, batch))
	// A later delivery with an earlier observation time sorts after both.
	batch[0].ObservedAt = now.Add(-time.Hour)
	require.NoError(t, hosts.RecordServerScans(f.ctx, uuid.New(), batch[:1]))
	if first.String() > second.String() {
		first, second = second, first
	}
	for i, want := range []uuid.UUID{first, second, batch[0].HostID, uuid.Nil} {
		rows, n, err := repo.GetDeviceObservations(f.ctx, id, i, 1)
		require.NoError(t, err)
		assert.EqualValues(t, 3, n)
		if want == uuid.Nil {
			assert.Equal(t, []DeviceObservation{}, rows)
			continue
		}
		require.Len(t, rows, 1)
		assert.Equal(t, want, rows[0].HostID)
		assert.Equal(t, i < 2, rows[0].RunAvailable)
		if i < 2 {
			assert.Equal(t, run, rows[0].RunID)
			assert.True(t, now.Equal(rows[0].ObservedAt))
		}
	}
}
