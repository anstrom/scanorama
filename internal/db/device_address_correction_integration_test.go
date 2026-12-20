//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func correctionSnapshot(t *testing.T, f *macConflictFixture) string {
	t.Helper()
	var snapshot string
	require.NoError(t, f.database.GetContext(f.ctx, &snapshot, `SELECT jsonb_build_array(
 (SELECT jsonb_agg(d ORDER BY id) FROM devices d),
 (SELECT jsonb_agg(h ORDER BY id) FROM hosts h),
 (SELECT jsonb_agg(m ORDER BY id) FROM device_known_macs m),
 (SELECT jsonb_agg(a ORDER BY id) FROM device_address_assignments a),
 (SELECT jsonb_agg(c ORDER BY id) FROM device_corrections c),
 (SELECT jsonb_agg(r ORDER BY correction_id,host_id) FROM device_correction_hosts r))::text`))
	return snapshot
}

func TestCorrectDeviceAddress(t *testing.T) {
	for _, action := range []string{"move", "split"} {
		t.Run(action, func(t *testing.T) {
			f := newMACConflictFixture(t)
			repo := NewDeviceRepository(f.database)
			old := assignmentsOf(t, f, f.host)[0]
			change := DeviceAddressCorrection{IdentityRevision: new(int64),
				AssignmentID: old.ID, Reason: "Wrong printer"}
			if action == "move" {
				id := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
				change.TargetDeviceID = &id
			} else {
				change.NewDeviceName = "Laptop"
			}
			mac := inventoryExec(t, f.database, `INSERT INTO device_known_macs(device_id,mac_address)
 VALUES ($1,$2) RETURNING id`, f.device, macConflictIncumbent)
			_, err := f.database.ExecContext(f.ctx,
				`UPDATE hosts SET notes='Keep',ignore_scanning=true WHERE id=$1`, f.host)
			require.NoError(t, err)
			_, err = f.database.ExecContext(f.ctx, `INSERT INTO host_observations
 (host_id,observed_ip,device_id_at_observation,observation_kind,run_id,
 observer_kind,observer_id,observer_name,observed_at)
 VALUES ($1,$2,$3,'scan',$4,`+serverObserverSQL+`,now())`, f.host, macConflictIP, f.device, uuid.New())
			require.NoError(t, err)
			key := uuid.New()
			actor := DecisionActor{Kind: "api_key", APIKeyID: key.String()}
			target, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
			require.NoError(t, err)
			require.NotEqual(t, f.device, target)
			if change.TargetDeviceID != nil {
				require.Equal(t, *change.TargetDeviceID, target)
			}
			rows := assignmentsOf(t, f, f.host)
			require.Len(t, rows, 2)
			assertClosed(t, rows[0], f.device, "reassigned")
			assertOpen(t, rows[1], f.host, target, macConflictIP)
			assert.Equal(t, rows[0].EndedAt, rows[1].LinkedAt)
			var matches int
			require.NoError(t, f.database.GetContext(f.ctx, &matches, `SELECT count(*) FROM device_corrections c
 JOIN devices src ON src.id=c.source_device_id AND src.name=c.source_name
 JOIN devices dst ON dst.id=c.target_device_id AND dst.name=c.target_name
 JOIN device_correction_hosts r ON r.correction_id=c.id JOIN hosts h ON h.id=r.host_id
 JOIN device_known_macs m ON m.device_id=h.device_id JOIN host_observations o ON o.host_id=h.id
 WHERE c.source_device_id=$1 AND c.target_device_id=$2 AND c.action=$3 AND c.api_key_id=$4
 AND c.reason='Wrong printer' AND c.source_name='Printer' AND c.target_name='Laptop'
 AND r.ended_assignment_id=$5 AND r.started_assignment_id=$6 AND r.ip_address=h.ip_address
 AND h.device_id=$2 AND m.id=$7 AND o.device_id_at_observation=$1 AND h.notes='Keep' AND h.ignore_scanning`,
				f.device, target, action, key, old.ID, rows[1].ID, mac))
			require.Equal(t, 1, matches)
			before := correctionSnapshot(t, f)
			retry, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, DecisionActor{Kind: "config_key"})
			require.NoError(t, err)
			assert.Equal(t, target, retry)
			change.Reason = "Changed intent"
			_, err = repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
			assert.True(t, apierrors.IsConflict(err), "%v", err)
			assert.Equal(t, before, correctionSnapshot(t, f))
		})
	}
}

func TestCorrectDeviceAddressRollback(t *testing.T) {
	f := newMACConflictFixture(t)
	repo := NewDeviceRepository(f.database)
	actor := DecisionActor{Kind: "config_key"}
	change := splitRequest(t, f)
	_, err := f.database.ExecContext(f.ctx, `CREATE FUNCTION reject_correction() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'rollback correction'; END $$;
 CREATE CONSTRAINT TRIGGER reject_correction AFTER INSERT ON device_corrections DEFERRABLE INITIALLY DEFERRED
 FOR EACH ROW EXECUTE FUNCTION reject_correction()`)
	require.NoError(t, err)
	before := correctionSnapshot(t, f)
	id, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	require.Error(t, err)
	assert.Equal(t, uuid.Nil, id)
	assert.Equal(t, before, correctionSnapshot(t, f))
	_, err = f.database.ExecContext(f.ctx, "DROP TRIGGER reject_correction ON device_corrections")
	require.NoError(t, err)
	_, err = repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	require.NoError(t, err)
}

func TestCorrectDeviceAddressConcurrentSplit(t *testing.T) {
	f := newMACConflictFixture(t)
	repo := NewDeviceRepository(f.database)
	change := splitRequest(t, f)
	type result struct {
		id  uuid.UUID
		err error
	}
	results := make(chan result, 4)
	for range cap(results) {
		go func() {
			id, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, DecisionActor{Kind: "config_key"})
			results <- result{id, err}
		}()
	}
	ids := map[uuid.UUID]bool{}
	for range cap(results) {
		r := <-results
		assert.NoError(t, r.err)
		ids[r.id] = true
	}
	assert.Len(t, ids, 1)
	assert.Len(t, assignmentsOf(t, f, f.host), 2)
	var count int
	require.NoError(t, f.database.GetContext(f.ctx, &count, "SELECT count(*) FROM devices"))
	assert.Equal(t, 2, count)
	require.NoError(t, f.database.GetContext(f.ctx, &count, "SELECT count(*) FROM device_corrections"))
	assert.Equal(t, 1, count)
}

func splitRequest(t *testing.T, f *macConflictFixture) DeviceAddressCorrection {
	t.Helper()
	return DeviceAddressCorrection{
		IdentityRevision: new(int64),
		AssignmentID:     assignmentsOf(t, f, f.host)[0].ID, NewDeviceName: "Laptop", Reason: "Separate",
	}
}

func TestCorrectDeviceAddressRefusals(t *testing.T) {
	f := newMACConflictFixture(t)
	repo := NewDeviceRepository(f.database)
	actor := DecisionActor{Kind: "config_key"}
	change := splitRequest(t, f)
	check := func(input DeviceAddressCorrection, code apierrors.ErrorCode) {
		t.Helper()
		before := correctionSnapshot(t, f)
		id, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, input, actor)
		assert.True(t, apierrors.IsCode(err, code), "expected %v, got %v", code, err)
		assert.Equal(t, uuid.Nil, id)
		assert.Equal(t, before, correctionSnapshot(t, f))
	}
	invalid := change
	invalid.Reason = "   "
	check(invalid, apierrors.CodeValidation)
	invalid = change
	both := uuid.New()
	invalid.TargetDeviceID = &both
	check(invalid, apierrors.CodeValidation)
	invalid.NewDeviceName = ""
	invalid.TargetDeviceID = &f.device
	check(invalid, apierrors.CodeValidation)
	missing := uuid.New()
	invalid.TargetDeviceID = &missing
	check(invalid, apierrors.CodeNotFound)
	stale := change
	stale.AssignmentID = uuid.New()
	check(stale, apierrors.CodeNotFound)
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=$1,mac_address=$2 WHERE id=$3",
		f.device, macConflictIncumbent, f.other)
	require.NoError(t, err)
	inventoryExec(t, f.database, "INSERT INTO device_known_macs(device_id,mac_address) VALUES ($1,$2) RETURNING id",
		f.device, macConflictIncumbent)
	check(change, apierrors.CodeConflict)
}

// The same physical address and device can be linked again after a manual
// detach. A confirmation opened before the detach must stay invalid.
func TestCorrectDeviceAddressRelink(t *testing.T) {
	f := newMACConflictFixture(t)
	repo := NewDeviceRepository(f.database)
	change := splitRequest(t, f)
	actor := DecisionActor{Kind: "config_key"}
	require.NoError(t, repo.DetachHost(f.ctx, f.device, f.host))
	require.NoError(t, repo.AttachHost(f.ctx, f.device, f.host))
	before := correctionSnapshot(t, f)
	_, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	require.True(t, apierrors.IsConflict(err), "%v", err)
	assert.Equal(t, before, correctionSnapshot(t, f))
	change.AssignmentID = assignmentsOf(t, f, f.host)[1].ID
	require.NoError(t, f.database.GetContext(f.ctx, change.IdentityRevision,
		"SELECT revision FROM host_address_revisions WHERE host_id=$1", f.host))
	target, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	require.NoError(t, err)
	require.NoError(t, repo.DetachHost(f.ctx, target, f.host))
	before = correctionSnapshot(t, f)
	replay, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	require.NoError(t, err)
	assert.Equal(t, target, replay)
	assert.Equal(t, before, correctionSnapshot(t, f), "retry must not undo a later detach")
}

func TestCorrectDeviceAddressKeepSeparate(t *testing.T) {
	f := newMACConflictFixture(t)
	target := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	change := DeviceAddressCorrection{
		IdentityRevision: new(int64),
		AssignmentID:     assignmentsOf(t, f, f.host)[0].ID, TargetDeviceID: &target, Reason: "Reassign",
	}
	_, err := f.database.ExecContext(f.ctx, `INSERT INTO device_suggestion_decisions
 (suggestion_id,action,host_id,observed_ip,device_id,device_name,confidence_score,actor_kind)
 VALUES ($1,'keep_separate',$2,$3,$4,'Laptop',70,'config_key')`, uuid.New(), f.host, macConflictIP, target)
	require.NoError(t, err)
	before := correctionSnapshot(t, f)
	repo := NewDeviceRepository(f.database)
	id, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, DecisionActor{Kind: "config_key"})
	require.True(t, apierrors.IsConflict(err), "%v", err)
	assert.Equal(t, uuid.Nil, id)
	assert.Equal(t, before, correctionSnapshot(t, f))
}

func TestCorrectDeviceAddressWithoutMAC(t *testing.T) {
	f := newMACConflictFixture(t)
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=NULL WHERE id=$1", f.host)
	require.NoError(t, err)
	repo := NewDeviceRepository(f.database)
	change := splitRequest(t, f)
	require.NoError(t, f.database.GetContext(f.ctx, change.IdentityRevision,
		"SELECT revision FROM host_address_revisions WHERE host_id=$1", f.host))
	target, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, DecisionActor{Kind: "config_key"})
	require.NoError(t, err)
	rows := assignmentsOf(t, f, f.host)
	require.Len(t, rows, 2)
	assertOpen(t, rows[1], f.host, target, macConflictIP)
	var count int
	require.NoError(t, f.database.GetContext(f.ctx, &count, "SELECT count(*) FROM device_known_macs"))
	assert.Zero(t, count)
}

func TestCorrectDeviceAddressClearsPendingSuggestion(t *testing.T) {
	f := newMACConflictFixture(t)
	target := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	const suggest = `INSERT INTO device_suggestions(host_id,device_id,confidence_score) VALUES ($1,$2,70) RETURNING id`
	inventoryExec(t, f.database, suggest, f.host, target)
	other := inventoryExec(t, f.database, suggest, f.other, target)
	change := splitRequest(t, f)
	change.NewDeviceName = ""
	change.TargetDeviceID = &target
	repo := NewDeviceRepository(f.database)
	_, err := f.database.ExecContext(f.ctx, `CREATE FUNCTION reject_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'cleanup failed'; END $$;
 CREATE TRIGGER reject_cleanup BEFORE DELETE ON device_suggestions FOR EACH ROW EXECUTE FUNCTION reject_cleanup()`)
	require.NoError(t, err)
	before := correctionSnapshot(t, f)
	_, err = repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, DecisionActor{Kind: "config_key"})
	require.Error(t, err)
	assert.Equal(t, before, correctionSnapshot(t, f))
	_, err = f.database.ExecContext(f.ctx, "DROP TRIGGER reject_cleanup ON device_suggestions")
	require.NoError(t, err)
	_, err = repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, DecisionActor{Kind: "config_key"})
	require.NoError(t, err)
	var ids []uuid.UUID
	require.NoError(t, f.database.SelectContext(f.ctx, &ids, "SELECT id FROM device_suggestions"))
	assert.Equal(t, []uuid.UUID{other}, ids)
}
