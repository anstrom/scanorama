//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/require"
)

const identifyInsert = `INSERT INTO host_device_decisions
 (host_id,device_id,device_name,created_device,ip_address,identity_revision,reason,actor_kind)
 VALUES ($1,$2,'Laptop',$3,$4,$5,'verified label','config_key') RETURNING id`

func TestHostDeviceDecisionUpgrade(t *testing.T) {
	const migration = "084_host_device_decisions.sql"
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, migration)
	host := inventoryExec(t, database, "INSERT INTO hosts(ip_address) VALUES ('192.0.2.10') RETURNING id")
	device := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	var count int
	require.NoError(t, database.GetContext(ctx, &count, "SELECT count(*) FROM host_device_decisions"))
	require.Zero(t, count)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	exec("UPDATE hosts SET device_id=$1 WHERE id=$2 AND device_id IS NULL", device, host)
	require.NoError(t, database.GetContext(ctx, &count,
		"SELECT revision FROM host_address_revisions WHERE host_id=$1", host))
	require.Equal(t, 1, count)
	id := inventoryExec(t, database, identifyInsert, host, device, false, "192.0.2.10", 0)
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	exec(string(script))
	exec("DELETE FROM hosts WHERE id=$1", host)
	exec("DELETE FROM devices WHERE id=$1", device)
	require.NoError(t, database.GetContext(ctx, &count, `SELECT count(*) FROM host_device_decisions
 WHERE id=$1 AND host_id=$2 AND device_id=$3 AND device_name='Laptop' AND NOT created_device
 AND ip_address='192.0.2.10' AND identity_revision=0 AND mac_address IS NULL AND isfinite(decided_at)`,
		id, host, device))
	require.Equal(t, 1, count)
}

func TestHostDeviceDecisionConstraints(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	host, device := uuid.New(), uuid.New()
	id := inventoryExec(t, database, identifyInsert, host, device, true, "2001:db8::1", 0)
	_, err := database.ExecContext(ctx, identifyInsert, host, uuid.New(), false, "192.0.2.1", 0)
	requireCandidateError(t, err, pqerror.UniqueViolation, "same host revision")
	inventoryExec(t, database, identifyInsert, host, device, false, "192.0.2.1", 2)
	inventoryExec(t, database, identifyInsert, uuid.New(), device, false, "192.0.2.2", 0)
	for _, change := range []string{
		"identity_revision=-1", "device_name='  '", "reason=E'\\t'", "ip_address='192.0.2.1/24'",
		"ip_address='2001:db8::1/64'", "decided_at='infinity'", "actor_kind='other'",
		"actor_kind='system',created_device=false", "actor_kind='system',api_key_id=uuid_generate_v4()",
		"actor_kind='api_key'", "api_key_id=uuid_generate_v4()",
		"actor_kind='oidc',oidc_issuer='issuer',oidc_subject=' '",
	} {
		_, err = database.ExecContext(ctx, "UPDATE host_device_decisions SET "+change+" WHERE id=$1", id)
		requireCandidateError(t, err, pqerror.CheckViolation, change)
	}
	for _, actor := range []string{
		"actor_kind='api_key',api_key_id=uuid_generate_v4()",
		"actor_kind='oidc',api_key_id=NULL,oidc_issuer='issuer',oidc_subject='user'",
		"actor_kind='unauthenticated',oidc_issuer=NULL,oidc_subject=NULL",
	} {
		_, err = database.ExecContext(ctx, "UPDATE host_device_decisions SET "+actor+" WHERE id=$1", id)
		require.NoError(t, err)
	}
}
