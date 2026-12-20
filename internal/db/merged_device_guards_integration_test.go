//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestMergedDeviceGuards(t *testing.T) {
	f := newMergeHistoryFixture(t)
	repo := NewDeviceRepository(f.database)
	list, err := repo.ListDevices(f.ctx)
	require.NoError(t, err)
	ids := make([]uuid.UUID, 0, len(list))
	for _, row := range list {
		ids = append(ids, row.ID)
	}
	require.ElementsMatch(t, []uuid.UUID{f.c, f.u}, ids)
	signals, err := repo.AllDevicesWithSignals(f.ctx)
	require.NoError(t, err)
	require.Len(t, signals, len(ids))
	for _, signal := range signals {
		require.Contains(t, ids, signal.Device.ID)
	}
	for _, tc := range []struct {
		id    uuid.UUID
		next  *uuid.UUID
		holds bool
	}{
		{f.a, &f.b, false}, {f.b, &f.c, true}, {f.c, nil, true}, {f.u, nil, false},
	} {
		detail, err := repo.GetDeviceDetail(f.ctx, tc.id)
		require.NoError(t, err)
		require.Equal(t, tc.next, detail.MergedIntoDeviceID)
		require.Equal(t, tc.holds, detail.HoldsMergedHistory)
	}
	conflict := func(err error) {
		t.Helper()
		require.Error(t, err)
		require.True(t, apierrors.IsConflict(err), err.Error())
	}
	for _, id := range []uuid.UUID{f.a, f.b, f.c} {
		conflict(repo.DeleteDevice(f.ctx, id))
	}
	name := "Updated"
	_, err = repo.UpdateDevice(f.ctx, f.a, UpdateDeviceInput{Name: &name})
	conflict(err)
	updated, err := repo.UpdateDevice(f.ctx, f.c, UpdateDeviceInput{Name: &name})
	require.NoError(t, err)
	require.True(t, updated.HoldsMergedHistory)
	h := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES ('192.0.2.171') RETURNING id")
	conflict(repo.AttachHost(f.ctx, f.a, h))
	conflict(repo.UpsertKnownMAC(f.ctx, f.a, "02:00:00:00:00:55"))
	require.NoError(t, repo.UpsertKnownMAC(f.ctx, f.c, "02:00:00:00:00:55"))
	conflict(repo.UpsertKnownMAC(f.ctx, f.a, "02:00:00:00:00:55"))
	conflict(repo.UpsertKnownName(f.ctx, f.a, "Laptop", "mdns"))
	conflict(repo.UpsertSuggestion(f.ctx, h, f.a, 3, "test"))
	require.NoError(t, repo.AttachHost(f.ctx, f.c, h))
	for _, query := range []string{"DELETE FROM device_merges", "UPDATE device_merges SET action='merge'"} {
		_, err = f.database.ExecContext(f.ctx, query)
		requireCandidateError(t, err, "P1533", query)
	}
}

func TestMergedDeviceGuardUpgrade(t *testing.T) {
	const migration = "083_merged_device_guards.sql"
	ctx := t.Context()
	database, m := newDiscoveryScratchDB(ctx, t, migration)
	src := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Old') RETURNING id")
	dst := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('New') RETURNING id")
	host := inventoryExec(t, database,
		"INSERT INTO hosts(ip_address, device_id) VALUES ('192.0.2.14',$1) RETURNING id", src)
	correction := inventoryExec(t, database, correctionInsert, "merge", src, dst, "duplicate", "a", "config_key")
	require.NoError(t, m.executeMigration(ctx, database.DB, migration))
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, string(script))
	require.NoError(t, err)
	const link = "INSERT INTO device_merges(source_device_id,target_device_id,correction_id) VALUES ($1,$2,$3)"
	_, err = database.ExecContext(ctx, link, src, dst, correction)
	requireCandidateError(t, err, "P1533", "current address still on source")
	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", host)
	require.NoError(t, err)
	peer := inventoryExec(t, database, "INSERT INTO hosts(ip_address) VALUES ('192.0.2.15') RETURNING id")
	repo := NewDeviceRepository(database)
	require.NoError(t, repo.UpsertSuggestion(ctx, peer, src, 3, "name"))
	_, err = database.ExecContext(ctx, link, src, dst, correction)
	requireCandidateError(t, err, "P1533", "pending suggestion for source")
	_, err = database.ExecContext(ctx, "UPDATE device_suggestions SET dismissed=true WHERE device_id=$1", src)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, link, src, dst, correction)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at=NULL WHERE id=$1", host)
	requireCandidateError(t, err, "P1533", "reviving an absorbed link")
	var owner uuid.UUID
	require.NoError(t, database.GetContext(ctx, &owner,
		"SELECT device_id FROM hosts WHERE id=$1 AND retired_at IS NOT NULL", host))
	require.Equal(t, src, owner)
}
