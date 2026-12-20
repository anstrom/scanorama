//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	evidenceMigration      = "077_device_assignment_evidence.sql"
	saveAssignmentEvidence = `INSERT INTO device_assignment_evidence
        (prior_assignment_id, assignment_id, prior_run_id, run_id, reason)
        VALUES ($1, $2, $3, $4, 'discovery_mac_match')`
)

type assignmentEvidenceFixture struct {
	*discoveryInventoryFixture
	device, prior, current, priorRun, run uuid.UUID
}

func seedAssignmentEvidence(t *testing.T, database *DB) *assignmentEvidenceFixture {
	t.Helper()
	ctx := t.Context()
	f := &assignmentEvidenceFixture{
		discoveryInventoryFixture: &discoveryInventoryFixture{
			ctx: ctx, database: database,
			network: insertDiscoveryTestNetwork(ctx, t, database, "Office", discoveryInventoryCIDR),
		},
		device:   inventoryExec(t, database, "INSERT INTO devices (name) VALUES ('Laptop') RETURNING id"),
		priorRun: uuid.New(), run: uuid.New(),
	}
	const host = "INSERT INTO hosts (ip_address,device_id) VALUES ($1,$2) RETURNING id"
	old := inventoryExec(t, database, host, discoveryInventoryIP, f.device)
	const assignment = "SELECT id FROM device_address_assignments WHERE host_id=$1"
	f.prior = inventoryExec(t, database, assignment, old)
	const sighting = `INSERT INTO host_observations
        (host_id,observed_ip,device_id_at_observation,observation_kind,run_id,observer_kind,observer_id,
         observer_name,observed_at,recorded_at,observed_mac,observed_network_id,observed_network,
         discovery_method,created_host)
        SELECT id,ip_address,device_id,'discovery',$2,'server',$3,$4,$5,clock_timestamp(),
               '00:11:22:33:44:55',$6,$7,$8,$9 FROM hosts WHERE id=$1`
	f.exec(t, sighting, old, f.priorRun, serverObserverID, "Original", f.now(t),
		f.network, discoveryInventoryCIDR, "ping", false)
	// The new address was observed before the writer established the link.
	observed := f.now(t)
	next := inventoryExec(t, database, host, discoveryInventoryNewIP, f.device)
	f.current = inventoryExec(t, database, assignment, next)
	f.exec(t, sighting, next, f.run, serverObserverID, "Renamed", observed,
		f.network, discoveryInventoryCIDR, "arp", true)
	return f
}

func seedLocalAssignmentEvidence(t *testing.T, database *DB) *assignmentEvidenceFixture {
	t.Helper()
	f := seedAssignmentEvidence(t, database)
	f.exec(t, "UPDATE host_observations SET discovery_response='arp-response'")
	return f
}

func (f *assignmentEvidenceFixture) snapshot(t *testing.T) string {
	t.Helper()
	var value string
	require.NoError(t, f.database.GetContext(f.ctx, &value,
		`SELECT COALESCE(jsonb_agg(e),'[]')::text FROM device_assignment_evidence e`))
	return value
}

func TestDeviceAssignmentEvidenceUpgrade(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, evidenceMigration)
	f := seedAssignmentEvidence(t, database)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, evidenceMigration))
	assert.JSONEq(t, "[]", f.snapshot(t), "no automatic decision inferred for existing links")

	f.exec(t, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	var matches bool
	require.NoError(t, database.GetContext(ctx, &matches, `SELECT
        e.assignment_id=$1 AND e.prior_assignment_id=$2 AND e.reason='discovery_mac_match'
        AND e.observed_mac='00:11:22:33:44:55' AND e.observed_network_id=$3 AND e.observed_network=$4
        AND e.observer_kind='server' AND e.observer_id=$5
        AND e.prior_observer_name='Original' AND e.observer_name='Renamed'
        AND e.prior_method='ping' AND e.method='arp'
        AND e.prior_observed_at=p.observed_at AND e.observed_at=n.observed_at AND e.recorded_at>=n.recorded_at
        FROM device_assignment_evidence e
        JOIN host_observations p ON e.prior_run_id=p.run_id
        JOIN host_observations n ON e.run_id=n.run_id`,
		f.current, f.prior, f.network, discoveryInventoryCIDR, serverObserverID))
	require.True(t, matches)
	before := f.snapshot(t)
	_, err := database.ExecContext(ctx, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	requireCandidateError(t, err, pqerror.UniqueViolation, "one explanation per assignment")
	for _, stmt := range []string{
		"UPDATE device_assignment_evidence SET observer_name='Changed'",
		"DELETE FROM device_assignment_evidence",
	} {
		_, err = database.ExecContext(ctx, stmt)
		requireCandidateError(t, err, pqerror.CheckViolation, stmt)
	}
	f.exec(t, "DELETE FROM devices WHERE id=$1", f.device)
	f.exec(t, "DELETE FROM hosts")
	f.exec(t, "DELETE FROM networks WHERE id=$1", f.network)
	script, err := migrationFiles.ReadFile(evidenceMigration)
	require.NoError(t, err)
	f.exec(t, string(script))
	assert.JSONEq(t, before, f.snapshot(t), "assignment history outlives inventory and the original reports")
}

func TestDeviceAssignmentEvidenceMismatches(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	f := seedLocalAssignmentEvidence(t, database)
	const update = "UPDATE host_observations SET "
	const target = " WHERE created_host"
	const clearResponse = ", discovery_response=NULL" + target
	for name, stmt := range map[string]string{
		"no MAC":               update + "observed_mac=NULL" + target,
		"other MAC":            update + "observed_mac='00:11:22:33:44:56'" + target,
		"unknown owner":        update + "device_id_at_observation=NULL" + target,
		"other owner":          update + "device_id_at_observation=uuid_generate_v4()" + target,
		"other address":        update + "observed_ip='198.51.100.35'" + target,
		"other observer":       update + "observer_id=uuid_generate_v4()" + clearResponse,
		"other kind":           update + "observer_kind='agent'" + clearResponse,
		"unregistered network": update + "observed_network_id=NULL",
		"other network":        update + "observed_network_id=uuid_generate_v4()" + target,
		"resized network":      update + "observed_network='198.51.100.0/25'" + target,
		"no scope":             update + "observed_network_id=NULL, observed_network=NULL, discovery_method=NULL",
		"scan":                 update + "observation_kind='scan', discovery_method=NULL" + clearResponse,
		"rediscovery":          update + "created_host=false" + target,
		"missing source":       "DELETE FROM host_observations WHERE NOT created_host",
		"before original link": update + "observed_at=observed_at-interval '1 day' WHERE NOT created_host",
		"earlier report":       update + "observed_at=observed_at-interval '1 day'" + target,
		"created after link":   update + "observed_at=observed_at+interval '1 day'" + target,
		"old source record":    update + "recorded_at=recorded_at-interval '1 day' WHERE NOT created_host",
		"late source":          update + "recorded_at=clock_timestamp() WHERE NOT created_host",
		"future record":        update + "recorded_at=recorded_at+interval '1 day'" + target,
		"recorded before link": update + "recorded_at=recorded_at-interval '1 day'" + target,
		"detached source":      "UPDATE hosts SET device_id=NULL WHERE ip_address='198.51.100.10'",
		"retired destination":  "UPDATE hosts SET retired_at=clock_timestamp() WHERE ip_address='198.51.100.11'",
	} {
		t.Run(name, func(t *testing.T) {
			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			defer rollbackTx(tx)
			result, err := tx.ExecContext(ctx, stmt)
			require.NoError(t, err)
			changed, err := result.RowsAffected()
			require.NoError(t, err)
			require.Positive(t, changed)
			_, err = tx.ExecContext(ctx, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
			requireCandidateError(t, err, pqerror.CheckViolation, name)
		})
	}
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	_, err = tx.ExecContext(ctx, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	assert.JSONEq(t, "[]", f.snapshot(t), "a rolled-back decision cannot leave evidence behind")
}

func TestDeviceAssignmentEvidenceRunAndReason(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	f := seedLocalAssignmentEvidence(t, database)
	_, err := database.ExecContext(ctx, `INSERT INTO device_assignment_evidence
        (prior_assignment_id,assignment_id,prior_run_id,run_id,reason)
        VALUES ($1,$2,$3,$4,'hostname')`, f.prior, f.current, f.priorRun, f.run)
	requireCandidateError(t, err, pqerror.CheckViolation, "unsupported reason")
	f.exec(t, "UPDATE host_observations SET run_id=$1", f.run)
	_, err = database.ExecContext(ctx, saveAssignmentEvidence, f.prior, f.current, f.run, f.run)
	requireCandidateError(t, err, pqerror.CheckViolation, "same run at both addresses")
	f.exec(t, "UPDATE host_observations SET run_id=$1 WHERE NOT created_host", f.priorRun)
	// Each report agrees with its own link, but the links name different devices.
	other := uuid.New()
	f.exec(t, "UPDATE device_address_assignments SET device_id=$1 WHERE id=$2", other, f.prior)
	f.exec(t, "UPDATE host_observations SET device_id_at_observation=$1 WHERE NOT created_host", other)
	_, err = database.ExecContext(ctx, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	requireCandidateError(t, err, pqerror.CheckViolation, "different devices")
	assert.JSONEq(t, "[]", f.snapshot(t))
}
