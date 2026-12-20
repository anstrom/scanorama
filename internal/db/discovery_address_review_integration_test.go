//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// Neither the exact-IP index nor a missing MAC establishes which record to update.
func TestDiscoveryAddressReview(t *testing.T) {
	for _, tc := range []struct {
		name string
		full bool
		mac  string
	}{
		{"one masked address", false, ""},
		{"conflicting MAC", true, discoveryInventoryOther},
		{"matching MAC", true, discoveryInventoryMAC},
		{"no MAC", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDiscoveryInventoryFixture(t)
			local := NewDiscoveryRepository(f.database)
			h := f.localResult(t, tc.mac)
			const insert = `INSERT INTO hosts(ip_address,mac_address,status) VALUES ($1,$2,'up') RETURNING id`
			masked := inventoryExec(t, f.database, insert, h.IPAddress+"/24", discoveryInventoryMAC)
			if tc.full {
				inventoryExec(t, f.database, insert, h.IPAddress, discoveryInventoryMAC)
			}
			before := deviceReviewSnapshot(f.ctx, t, f.database)
			result, err := local.RecordLocalDiscovery(f.ctx, h)
			require.True(t, apierrors.IsConflict(err), "local discovery: %v", err)
			assert.Zero(t, result)
			f.refused(t, f.report(t, h.RunID, h.IPAddress, tc.mac))
			unconfirmed := DiscoveredHost{IPAddress: h.IPAddress, Status: "down", Method: DiscoveryMethodDNS}
			if tc.full {
				require.NoError(t, local.UpdateDiscoveredHost(f.ctx, &unconfirmed))
			} else {
				require.NoError(t, local.InsertDiscoveredHost(f.ctx, &unconfirmed))
			}
			n, err := f.repo.MarkGoneHosts(f.ctx, discoveryInventoryCIDR, []string{}, nil, h.RunID)
			require.NoError(t, err)
			assert.Zero(t, n)
			assert.Equal(t, before, deviceReviewSnapshot(f.ctx, t, f.database))
			assertCandidateRows(t, f.database, 0, 0)
			assert.Empty(t, f.receipts(t, h.RunID))

			// A different IP in the same prefix still accepts a report.
			peer := f.report(t, h.RunID, discoveryInventoryNewIP, "")
			assert.Equal(t, inventoryCreated, f.record(t, peer).Outcome)
			f.exec(t, "UPDATE hosts SET retired_at=clock_timestamp() WHERE id=$1", masked)
			// The old run still crosses a handover, even after review clears.
			_, err = local.RecordLocalDiscovery(f.ctx, h)
			assert.True(t, apierrors.IsConflict(err), "local after retirement: %v", err)
			_, err = f.repo.RecordDiscoveryInventory(f.ctx, f.report(t, h.RunID, h.IPAddress, tc.mac))
			assert.True(t, apierrors.IsConflict(err), "inventory after retirement: %v", err)
			// The retirement check must compare all address bits, not subnet membership.
			peer = f.report(t, h.RunID, "198.51.100.12", "")
			assert.Equal(t, inventoryCreated, f.record(t, peer).Outcome)
			f.finishRun(t, h.RunID)
			f.recordLocal(t, f.localResult(t, tc.mac))
		})
	}
}

func TestDiscoveryAddressReviewReplay(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	h := f.localResult(t, discoveryInventoryMAC)
	local := f.recordLocal(t, h)
	r := f.report(t, h.RunID, discoveryInventoryNewIP, discoveryInventoryOther)
	inventory := f.record(t, r)
	f.exec(t, "INSERT INTO hosts(ip_address) VALUES ($1),($2)", h.IPAddress+"/24", r.ObservedIP+"/24")
	local.Replay, inventory.Replay = true, true
	assert.Equal(t, local, f.recordLocal(t, h))
	assert.Equal(t, inventory, f.record(t, r))
	f.assertConflicts(t, r)
	assert.Len(t, f.receipts(t, h.RunID), 2)
}

func TestMACAddressReview(t *testing.T) {
	f, network := enrichmentFixture(t, false)
	target := f.target(t, network)
	accepted := f.report(macConflictIncumbent)
	_, err := f.repo.RecordMACEnrichment(f.ctx, target, accepted)
	require.NoError(t, err)
	held := f.report(macEnrichmentFill)
	id, err := f.repo.RecordMACConflict(f.ctx, held)
	require.NoError(t, err)
	inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES ($1) RETURNING id", macConflictIP+"/24")
	before := hostHistorySnapshot(f.ctx, t, f.database, f.host)
	_, err = f.repo.GetMACEnrichmentTarget(f.ctx, network, f.host, false)
	assert.True(t, apierrors.IsNotFound(err), "ineligible target: %v", err)
	for _, mac := range []string{macConflictIncumbent, macEnrichmentFill} {
		result, err := f.repo.RecordMACEnrichment(f.ctx, target, f.report(mac))
		assert.True(t, apierrors.IsConflict(err), "changed target: %v", err)
		assert.Zero(t, result)
	}
	other, err := f.repo.RecordMACConflict(f.ctx, f.report(macEnrichmentFill))
	assert.True(t, apierrors.IsConflict(err), "new comparison: %v", err)
	assert.Equal(t, uuid.Nil, other)
	retry, err := f.repo.RecordMACConflict(f.ctx, held)
	require.NoError(t, err)
	assert.Equal(t, id, retry)
	result, err := f.repo.RecordMACEnrichment(f.ctx, target, accepted)
	require.NoError(t, err)
	assert.True(t, result.Replay)
	assertCandidateRows(t, f.database, 1, 1)
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, f.host))
	assert.EqualValues(t, 1, f.sightings(t).Total)
}

func TestLocalDiscoveryAddressReviewUnregistered(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	repo := NewDiscoveryRepository(f.database)
	const ip = "2001:db8::14"
	h := DiscoveredHost{IPAddress: ip, Status: HostStatusUp, Method: "ping",
		RunID: uuid.New(), ObservedAt: f.now(t)}
	first := f.recordLocal(t, h)
	f.exec(t, "INSERT INTO hosts(ip_address) VALUES ($1)", ip+"/64")
	before := hostHistorySnapshot(f.ctx, t, f.database, first.HostID)
	require.Equal(t, DiscoveryInventoryResult{HostID: first.HostID, Replay: true}, f.recordLocal(t, h))
	h.RunID = uuid.New()
	_, err := repo.RecordLocalDiscovery(f.ctx, h)
	assert.True(t, apierrors.IsConflict(err))
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, first.HostID))

	// Unconfirmed writes may not introduce new masked addresses either.
	h.RunID, h.IPAddress = uuid.Nil, "2001:db8::15/64"
	require.NoError(t, repo.InsertDiscoveredHost(f.ctx, &h))
	assert.Len(t, f.hosts(t), 2)
	h.IPAddress = "2001:db8::15"
	require.NoError(t, repo.InsertDiscoveredHost(f.ctx, &h))
	assert.Len(t, f.hosts(t), 3)
}

// A legacy import can commit after initial owner lookup but before the
// discovery transaction acquires the host lock. Recheck under that lock.
func TestDiscoveryAddressReviewAfterLockWait(t *testing.T) {
	for _, source := range []string{"local", "inventory"} {
		t.Run(source, func(t *testing.T) {
			f := newDiscoveryInventoryFixture(t)
			h := f.localResult(t, discoveryInventoryMAC)
			report := f.report(t, h.RunID, h.IPAddress, h.MACAddress)
			id := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES ($1) RETURNING id", h.IPAddress)
			before := hostHistorySnapshot(f.ctx, t, f.database, id)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			tx, err := f.database.BeginTx(ctx)
			require.NoError(t, err)
			var worker sync.WaitGroup
			defer func() {
				_ = tx.Rollback()
				worker.Wait()
			}()
			var blocker int
			require.NoError(t, tx.GetContext(ctx, &blocker,
				"SELECT pg_backend_pid() FROM hosts WHERE id=$1 FOR NO KEY UPDATE", id))
			var recordErr error
			worker.Go(func() {
				if source == "local" {
					_, recordErr = NewDiscoveryRepository(f.database).RecordLocalDiscovery(ctx, h)
				} else {
					_, recordErr = f.repo.RecordDiscoveryInventory(ctx, report)
				}
			})
			require.Eventually(t, func() bool {
				var blocked bool
				return f.database.GetContext(ctx, &blocked, recountRaceWaitingQuery, blocker) == nil && blocked
			}, 10*time.Second, 10*time.Millisecond)
			_, err = tx.ExecContext(ctx, "INSERT INTO hosts(ip_address) VALUES ($1)", h.IPAddress+"/24")
			require.NoError(t, err)
			require.NoError(t, tx.Commit())
			worker.Wait()
			require.True(t, apierrors.IsConflict(recordErr) || apierrors.IsNotFound(recordErr), "%v", recordErr)
			assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, id))
			assert.Empty(t, f.receipts(t, h.RunID))
		})
	}
}

func TestDiscoveryAddressReviewLateDNSAndTimeout(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	local := NewDiscoveryRepository(f.database)
	h := f.localResult(t, "")
	h.Method = DiscoveryMethodDNS
	f.exec(t, "INSERT INTO hosts(ip_address,retired_at) VALUES ($1,clock_timestamp())", h.IPAddress+"/24")
	require.NoError(t, local.InsertDiscoveredHost(f.ctx, &h))
	require.Len(t, f.hosts(t), 1, "a delayed DNS result must not create a successor")

	const successor = `INSERT INTO hosts(ip_address,status) VALUES ($1,'up') RETURNING id`
	id := inventoryExec(t, f.database, successor, h.IPAddress)
	before := hostHistorySnapshot(f.ctx, t, f.database, id)
	require.NoError(t, local.UpdateDiscoveredHost(f.ctx, &h))
	n, err := f.repo.MarkGoneHosts(f.ctx, discoveryInventoryCIDR, []string{}, nil, h.RunID)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, id))

	f.finishRun(t, h.RunID)
	h.RunID = f.startRun(t)
	require.NoError(t, local.UpdateDiscoveredHost(f.ctx, &h))
	assert.NotEqual(t, before, hostHistorySnapshot(f.ctx, t, f.database, id))
	n, err = f.repo.MarkGoneHosts(f.ctx, discoveryInventoryCIDR, []string{}, nil, h.RunID)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}
