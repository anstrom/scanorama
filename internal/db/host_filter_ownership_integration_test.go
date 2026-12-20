//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

const (
	slowOwnerIP       = "198.51.100.60"
	slowOwnerOldName  = "old-owner.test"
	slowOwnerNewName  = "new-owner.test"
	slowOwnerDuration = 12000 // ms; slow at 100 ports (>= 10 s and >= 100 ms/port)
	slowOwnerPorts    = 100
)

// Change owners between lookup and count, then repeat the request from
// scratch. Both hosts have slow timings, so timing alone cannot select them.
func TestListHosts_SlowTargetOwnership(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	_, err := database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	repo := NewHostRepository(database)

	insertSlowHost := func(name string) uuid.UUID {
		t.Helper()
		id, job := uuid.New(), uuid.New()
		_, err := database.ExecContext(ctx,
			"INSERT INTO hosts (id, ip_address, hostname, status) VALUES ($1, $2, $3, 'up')",
			id, slowOwnerIP, name)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `INSERT INTO scan_jobs (id, status, started_at, completed_at)
			VALUES ($1, 'completed', now(), now())`, job)
		require.NoError(t, err)
		require.NoError(t, NewScanJobRepository(database).RecordHostTiming(
			ctx, job, id, slowOwnerDuration, slowOwnerPorts))
		return id
	}
	listByName := func(name string) []uuid.UUID {
		t.Helper()
		list, total, err := repo.ListHosts(ctx, &HostFilters{SlowTargets: []string{name}}, 0, 10)
		require.NoError(t, err)
		ids := make([]uuid.UUID, 0, len(list))
		for _, h := range list {
			ids = append(ids, h.ID)
		}
		assert.Equal(t, int64(len(ids)), total)
		return ids
	}

	original := insertSlowHost(slowOwnerOldName)
	assert.Equal(t, []uuid.UUID{original}, listByName(slowOwnerOldName))

	filter := &HostFilters{SlowTargets: []string{slowOwnerOldName}}
	where, args, empty, err := repo.resolveHostFilters(ctx, filter)
	require.NoError(t, err)
	require.False(t, empty)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at = now() WHERE id = $1", original)
	require.NoError(t, err)
	successor := insertSlowHost(slowOwnerNewName)

	count, err := repo.getHostCount(ctx, where, args)
	require.NoError(t, err)
	assert.Zero(t, count, "a replacement must not match an in-flight query for the previous owner")

	assert.Empty(t, listByName(slowOwnerOldName), "a retired name must not select the address's successor")
	assert.Equal(t, []uuid.UUID{successor}, listByName(slowOwnerNewName))

	scans := NewScanRepository(database)
	for _, excluded := range [][]string{nil, {slowOwnerIP}} {
		scan, err := scans.CreateScan(ctx, CreateScanInput{
			Name: "by-name", ScanType: "connect", Ports: "22", Targets: []string{slowOwnerNewName},
			RunOptions: &ScanRunOptions{ExcludedIPs: excluded},
		})
		require.NoError(t, err)
		list, total, err := repo.ListHosts(ctx, &HostFilters{SlowScanID: &scan.ID}, 0, 10)
		require.NoError(t, err)
		if len(excluded) == 0 {
			require.Len(t, list, 1)
			assert.Equal(t, successor, list[0].ID)
			assert.Equal(t, int64(1), total)
		} else {
			assert.Empty(t, list, "the stored job skipped this address")
			assert.Zero(t, total)
		}
	}
}

// "All matching" must never expand a filtered host list to the entire inventory.
func TestSlowInventoryBulkSelection(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewHostRepository(database)
	host := inventoryExec(t, database, `INSERT INTO hosts(ip_address,hostname)
		VALUES ($1,$2) RETURNING id`, slowOwnerIP, slowOwnerNewName)
	inventoryExec(t, database, `INSERT INTO hosts(ip_address,hostname)
		VALUES ('198.51.100.61','unrelated.test') RETURNING id`)
	job := inventoryExec(t, database, `INSERT INTO scan_jobs(status,started_at,completed_at,execution_details)
		VALUES ('completed',now(),now(),'{"scan_targets":["198.51.100.0/24"]}') RETURNING id`)
	jobs := NewScanJobRepository(database)
	require.NoError(t, jobs.RecordHostTiming(ctx, job, host, slowOwnerDuration, slowOwnerPorts))

	for _, filter := range []*HostFilters{
		{SlowTargets: []string{slowOwnerNewName}},
		{SlowScanID: &job},
	} {
		ids, err := repo.ListHostIDs(ctx, filter, 501)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{host}, ids)
		ids, err = repo.ListReclassifiableHostIDs(ctx, filter)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{host}, ids)
	}

	ids, err := repo.ListHostIDs(ctx, &HostFilters{SlowTargets: []string{slowOwnerOldName}}, 501)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{}, ids)

	missing := uuid.New()
	_, err = repo.ListHostIDs(ctx, &HostFilters{SlowScanID: &missing}, 501)
	require.True(t, errors.IsNotFound(err), "missing job must stop bulk selection: %v", err)
}
