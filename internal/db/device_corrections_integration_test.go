//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const correctionInsert = `INSERT INTO device_corrections
 (action,source_device_id,target_device_id,source_name,target_name,reason,basis_version,actor_kind)
 VALUES ($1,$2,$3,'Laptop','Notebook',$4,repeat($5,64),$6) RETURNING id`

func TestDeviceCorrectionUpgrade(t *testing.T) {
	const migration = "082_device_corrections.sql"
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, migration)
	f := seedLocalAssignmentEvidence(t, database)
	snapshot := func() string {
		t.Helper()
		var value string
		require.NoError(t, database.GetContext(ctx, &value, `SELECT jsonb_build_array(
   (SELECT jsonb_agg(d ORDER BY id) FROM devices d),
   (SELECT jsonb_agg(h ORDER BY id) FROM hosts h),
   (SELECT jsonb_agg(a ORDER BY id) FROM device_address_assignments a),
   (SELECT jsonb_agg(o ORDER BY host_id,observation_kind,run_id) FROM host_observations o))::text`))
		return value
	}
	before := snapshot()
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	var count int
	require.NoError(t, database.GetContext(ctx, &count, `SELECT
  (SELECT count(*) FROM device_corrections)+(SELECT count(*) FROM device_correction_hosts)
  +(SELECT count(*) FROM device_merges)`))
	require.Zero(t, count)
	target := uuid.New()
	id := inventoryExec(t, database, correctionInsert, "merge", f.device, target, "duplicate", "a", "config_key")
	f.exec(t, `INSERT INTO device_merges(source_device_id,target_device_id,correction_id) VALUES ($1,$2,$3)`,
		f.device, target, id)
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	f.exec(t, string(script))
	assert.JSONEq(t, before, snapshot())
	f.exec(t, "DELETE FROM devices WHERE id=$1", f.device)
	var source uuid.UUID
	require.NoError(t, database.GetContext(ctx, &source,
		"SELECT source_device_id FROM device_merges WHERE correction_id=$1", id))
	assert.Equal(t, f.device, source)
}

func TestDeviceCorrectionGuards(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	src, dst := uuid.New(), uuid.New()
	move := inventoryExec(t, database, correctionInsert, "move", src, dst, "wrong link", "a", "config_key")
	inventoryExec(t, database, correctionInsert, "split", src, dst, "separate interface", "b", "config_key")
	reject := func(code pqerror.Code, query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		requireCandidateError(t, err, code, query)
	}
	reject(pqerror.UniqueViolation, correctionInsert, "merge", src, dst, "stale", "a", "config_key")
	reject(pqerror.CheckViolation, correctionInsert, "merge", src, src, "same", "c", "config_key")
	reject(pqerror.CheckViolation, correctionInsert, "unlink", src, dst, "invalid", "c", "config_key")
	reject(pqerror.CheckViolation, correctionInsert, "move", src, dst, " ", "c", "config_key")
	reject(pqerror.CheckViolation, correctionInsert, "move", src, dst, "bad version", "G", "config_key")
	reject(pqerror.CheckViolation, correctionInsert, "move", src, dst, "missing actor", "c", "api_key")
	const link = `INSERT INTO device_merges(source_device_id,target_device_id,correction_id) VALUES ($1,$2,$3)`
	reject(pqerror.ForeignKeyViolation, link, src, dst, move)
	merge := inventoryExec(t, database, correctionInsert, "merge", src, dst, "duplicate", "c", "config_key")
	reject(pqerror.ForeignKeyViolation, link, dst, src, merge)
	const host = `INSERT INTO device_correction_hosts
  (correction_id,host_id,ip_address,ended_assignment_id,started_assignment_id)
  VALUES ($1,$2,$3,$4,$5)`
	old, next := uuid.New(), uuid.New()
	reject(pqerror.CheckViolation, host, move, uuid.New(), "192.0.2.1/24", old, next)
	reject(pqerror.CheckViolation, host, move, uuid.New(), "192.0.2.1", old, old)
	reject(pqerror.ForeignKeyViolation, host, uuid.New(), uuid.New(), "192.0.2.1", old, next)
	_, err := database.ExecContext(ctx, host, move, uuid.New(), "2001:db8::1", old, next)
	require.NoError(t, err)
	reject(pqerror.UniqueViolation, host, merge, uuid.New(), "2001:db8::1", old, uuid.New())
	reject(pqerror.UniqueViolation, host, merge, uuid.New(), "2001:db8::1", uuid.New(), next)
}
