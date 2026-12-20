//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
)

// A queued backfill may hold an old ID even after the host has disappeared
// from the work list. Guard both selection and the eventual write.
func TestCurrentHostMetadata(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	hosts := NewHostRepository(database)
	retired := seedRetiredHost(ctx, t, database)
	current := insertCurrentEditHost(t, database, "192.0.2.85")
	_, err = database.ExecContext(ctx, `UPDATE hosts SET mac_address = '02:00:00:00:00:01',
		knowledge_score = 0, last_seen = now()`)
	require.NoError(t, err)
	before := hostHistorySnapshot(ctx, t, database, retired)

	missing, err := hosts.ListHostsMissingVendor(ctx, uuid.Nil, 10)
	require.NoError(t, err)
	require.Equal(t, []HostMAC{{ID: current, MAC: "02:00:00:00:00:01"}}, missing)
	ids, err := hosts.ListUnclassifiedHostIDs(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{current}, ids)

	changed, err := hosts.SetVendorIfEmpty(ctx, HostMAC{retired, "02:00:00:00:00:01"}, "Acme")
	require.NoError(t, err)
	assert.False(t, changed)
	assert.True(t, errors.IsNotFound(hosts.ReclassifyDeviceType(ctx, retired)))
	require.NoError(t, hosts.RecalculateKnowledgeScore(ctx, retired))
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, retired))

	changed, err = hosts.SetVendorIfEmpty(ctx, HostMAC{current, "02:00:00:00:00:02"}, "Stale")
	require.NoError(t, err)
	assert.False(t, changed)
	changed, err = hosts.SetVendorIfEmpty(ctx, missing[0], "Acme")
	require.NoError(t, err)
	assert.True(t, changed)
	require.NoError(t, hosts.RecalculateKnowledgeScore(ctx, current))
	var score int
	require.NoError(t, database.GetContext(ctx, &score, "SELECT knowledge_score FROM hosts WHERE id=$1", current))
	assert.Equal(t, 20, score)

	os, typ := &ManualOS{Family: "Linux"}, devicetype.Printer
	_, err = hosts.SetManualOS(ctx, retired, os)
	assert.True(t, errors.IsNotFound(err))
	_, err = hosts.SetManualDeviceType(ctx, retired, &typ, "")
	assert.True(t, errors.IsNotFound(err))
	both := []uuid.UUID{retired, current}
	for _, override := range []*ManualOS{os, nil} {
		n, err := hosts.BulkSetOS(ctx, both, override)
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)
		assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, retired))
	}
	for _, override := range []*devicetype.Type{&typ, nil} {
		n, err := hosts.BulkSetDeviceType(ctx, both, override, "")
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)
		assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, retired))
	}
}
