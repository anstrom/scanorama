//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func identifyRequest() HostIdentification {
	return HostIdentification{IdentityRevision: new(int64), NewDeviceName: " Laptop ", Reason: " label checked "}
}

func TestIdentifyHostConcurrentCreate(t *testing.T) {
	f := newInheritedFixture(t)
	req := identifyRequest()
	before := f.count(t, "SELECT count(*) FROM devices")
	type result struct {
		id  uuid.UUID
		err error
	}
	const callers = 6
	results := make(chan result, callers)
	for range callers {
		go func() {
			id, err := f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
			results <- result{id, err}
		}()
	}
	var device uuid.UUID
	for range callers {
		r := <-results
		require.NoError(t, r.err)
		require.NotEqual(t, uuid.Nil, r.id)
		if device == uuid.Nil {
			device = r.id
		}
		require.Equal(t, device, r.id)
	}
	require.Equal(t, before+1, f.count(t, "SELECT count(*) FROM devices"))
	require.Equal(t, 1, f.count(t, `SELECT count(*) FROM host_device_decisions d
 JOIN device_address_assignments a USING(host_id,device_id)
 WHERE d.host_id=$1 AND d.device_id=$2 AND d.created_device AND d.mac_address IS NULL
 AND d.device_name='Laptop' AND d.reason='label checked' AND d.identity_revision=0 AND a.ended_at IS NULL`,
		f.loose, device))
	require.NoError(t, f.repo.DetachHost(f.ctx, device, f.loose))
	retry := func() {
		id, err := f.repo.IdentifyHost(f.ctx, f.loose, req, DecisionActor{Kind: "unauthenticated"})
		require.NoError(t, err)
		require.Equal(t, device, id)
	}
	retry()
	require.Zero(t, f.count(t, "SELECT count(*) FROM hosts WHERE id=$1 AND device_id IS NOT NULL", f.loose))
	f.exec(t, "DELETE FROM hosts WHERE id=$1", f.loose)
	f.exec(t, "DELETE FROM devices WHERE id=$1", device)
	retry()
	req.Reason = "different"
	id, err := f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	requireConflict(t, err)
	require.Equal(t, uuid.Nil, id)
	require.Equal(t, before, f.count(t, "SELECT count(*) FROM devices"))
}

func TestIdentifyHostLink(t *testing.T) {
	f := newInheritedFixture(t)
	f.suggest(t, f.loose, f.target)
	dismissed := f.suggest(t, f.loose, f.source)
	require.NoError(t, f.repo.DismissSuggestion(f.ctx, dismissed, configActor()))
	f.exec(t, "UPDATE hosts SET mac_address=$1,notes='stay',ignore_scanning=true WHERE id=$2", mergeTxMACWired, f.loose)
	rev := int64(1)
	req := HostIdentification{IdentityRevision: &rev, TargetDeviceID: &f.source, Reason: "manual"}
	_, err := f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	requireConflict(t, err)
	req.TargetDeviceID = &f.target
	id, err := f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	require.NoError(t, err)
	require.Equal(t, f.target, id)
	require.Equal(t, 1, f.count(t, `SELECT count(*) FROM host_device_decisions d JOIN hosts h ON h.id=d.host_id
 WHERE h.id=$1 AND h.device_id=d.device_id AND NOT d.created_device AND d.mac_address=$2
 AND h.notes='stay' AND h.ignore_scanning`, f.loose, mergeTxMACWired))
	require.Equal(t, 1, f.count(t, "SELECT count(*) FROM device_known_macs WHERE device_id=$1 AND mac_address=$2",
		f.source, mergeTxMACWired))
	require.Empty(t, f.discovered(t, f.loose))
	require.Equal(t, 1, f.count(t, "SELECT count(*) FROM device_suggestions WHERE id=$1 AND dismissed", dismissed))
}

func TestIdentifyHostRefusals(t *testing.T) {
	f := newInheritedFixture(t)
	f.decide(t, decisionSeparate, f.source, time.Now())
	f.merge(t)
	req := identifyRequest()
	for _, target := range []uuid.UUID{f.source, f.target} {
		_, err := f.repo.IdentifyHost(f.ctx, f.loose, HostIdentification{
			IdentityRevision: req.IdentityRevision, TargetDeviceID: &target, Reason: req.Reason}, configActor())
		requireConflict(t, err)
	}
	_, err := f.repo.IdentifyHost(f.ctx, uuid.New(), req, configActor())
	require.True(t, apierrors.IsNotFound(err))
	f.exec(t, "UPDATE hosts SET mac_address=$1 WHERE id=$2", mergeTxMACWired, f.loose)
	f.exec(t, "UPDATE hosts SET mac_address=NULL WHERE id=$1", f.loose)
	_, err = f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	requireConflict(t, err)
	f.exec(t, "UPDATE hosts SET retired_at=now() WHERE id=$1", f.loose)
	*req.IdentityRevision = 3
	_, err = f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	requireConflict(t, err)
	require.Zero(t, f.count(t, "SELECT count(*) FROM host_device_decisions"))
}

func TestIdentifyHostCommitFailure(t *testing.T) {
	f := newInheritedFixture(t)
	f.suggest(t, f.loose, f.target)
	f.exec(t, `CREATE FUNCTION reject_identification() RETURNS trigger LANGUAGE plpgsql AS
 $$ BEGIN RAISE EXCEPTION 'reject'; END $$;
 CREATE CONSTRAINT TRIGGER reject_identification AFTER INSERT ON host_device_decisions
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_identification()`)
	before := f.snapshot(t)
	id, err := f.repo.IdentifyHost(f.ctx, f.loose, identifyRequest(), configActor())
	require.ErrorContains(t, err, "commit host identification")
	require.Equal(t, uuid.Nil, id)
	require.Equal(t, before, f.snapshot(t))
	require.Equal(t, []uuid.UUID{f.target}, f.discovered(t, f.loose))
	require.Zero(t, f.count(t, "SELECT count(*) FROM host_device_decisions"))
}

func TestIdentifyHostDestination(t *testing.T) {
	f := newInheritedFixture(t)
	missing := uuid.New()
	req := HostIdentification{IdentityRevision: new(int64), TargetDeviceID: &missing, Reason: "verified"}
	_, err := f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	require.True(t, apierrors.IsNotFound(err))
	req.TargetDeviceID = &f.target
	f.exec(t, "UPDATE devices SET name=' ' WHERE id=$1", f.target)
	_, err = f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	requireConflict(t, err)
	f.exec(t, "UPDATE devices SET name='Laptop' WHERE id=$1", f.target)
	id, err := f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	require.NoError(t, err)
	require.Equal(t, f.target, id)
	f.exec(t, "DELETE FROM devices WHERE id=$1", id)
	replay, err := f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	require.NoError(t, err)
	require.Equal(t, id, replay)
	req.TargetDeviceID = &f.source
	_, err = f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	requireConflict(t, err)
}

func TestIdentifyHostRequiresUnassignedSingleAddress(t *testing.T) {
	f := newInheritedFixture(t)
	prefix := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES ('192.0.2.0/24') RETURNING id")
	for host, reason := range map[uuid.UUID]string{prefix: "prefix needs review", f.wired: "already belongs"} {
		req := identifyRequest()
		require.NoError(t, f.database.GetContext(f.ctx, req.IdentityRevision,
			"SELECT COALESCE((SELECT revision FROM host_address_revisions WHERE host_id=$1),0)", host))
		id, err := f.repo.IdentifyHost(f.ctx, host, req, configActor())
		requireConflict(t, err)
		require.ErrorContains(t, err, reason)
		require.Equal(t, uuid.Nil, id)
	}
	require.Zero(t, f.count(t, "SELECT count(*) FROM host_device_decisions"))
}

func TestIdentificationRevisionOnDetail(t *testing.T) {
	f := newInheritedFixture(t)
	repo := NewHostRepository(f.database)
	read := func(id uuid.UUID) *int64 {
		t.Helper()
		h, err := repo.GetHost(f.ctx, id)
		require.NoError(t, err)
		return h.IdentityRevision
	}
	require.Nil(t, read(f.wired))
	require.Nil(t, read(f.retired))
	prefix := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES ('192.0.2.0/24') RETURNING id")
	require.Nil(t, read(prefix))
	require.Equal(t, new(int64), read(f.loose))
	f.exec(t, "UPDATE hosts SET mac_address=$1 WHERE id=$2", mergeTxMACWired, f.loose)
	req := identifyRequest()
	req.IdentityRevision = read(f.loose)
	require.Equal(t, int64(1), *req.IdentityRevision)
	_, err := f.repo.IdentifyHost(f.ctx, f.loose, req, configActor())
	require.NoError(t, err)
	require.Nil(t, read(f.loose))
}
