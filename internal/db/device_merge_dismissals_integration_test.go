//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMergeDevicesKeepsDismissals(t *testing.T) {
	f := newMergeTxFixture(t)
	require.NoError(t, f.repo.UpsertSuggestion(f.ctx, f.otherHost, f.source, 85, "name"))
	f.exec(t, "UPDATE device_suggestions SET dismissed=true WHERE device_id=$1", f.source)
	require.NoError(t, f.repo.UpsertSuggestion(f.ctx, f.wired, f.target, 85, "name"))
	require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, f.request(t), configActor()))
	require.Equal(t, 1, f.count(t,
		"SELECT count(*) FROM device_suggestions WHERE dismissed AND device_id=$1", f.source))
	require.Zero(t, f.count(t, "SELECT count(*) FROM device_suggestions WHERE NOT dismissed"))
	before := f.snapshot(t)
	assignment, _ := f.openAssignment(t, f.otherHost)
	revision := int64(0)
	_, err := f.repo.CorrectDeviceAddress(f.ctx, f.other, f.otherHost, DeviceAddressCorrection{
		AssignmentID: assignment, IdentityRevision: &revision, TargetDeviceID: &f.target, Reason: "move",
	}, configActor())
	requireConflict(t, err)
	change := DeviceMergeRequest{EvidenceVersion: f.preview(t, f.other, f.target), Reason: "duplicate"}
	requireConflict(t, f.repo.MergeDevices(f.ctx, f.other, f.target, change, configActor()))
	require.Equal(t, before, f.snapshot(t))
}

func TestLocalDeviceMoveRespectsMergedDismissal(t *testing.T) {
	f := newMoveFixture(t)
	repo := NewDeviceRepository(f.database)
	old := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES('Old') RETURNING id")
	f.exec(t, `INSERT INTO device_suggestion_decisions(suggestion_id,action,host_id,observed_ip,
 device_id,device_name,confidence_score,actor_kind)
 VALUES(uuid_generate_v4(),'keep_separate',uuid_generate_v4(),$1,$2,'Old',85,'config_key')`, f.next.IPAddress, old)
	p, err := repo.PreviewDeviceMerge(f.ctx, old, f.device)
	require.NoError(t, err)
	change := DeviceMergeRequest{EvidenceVersion: p.EvidenceVersion, Reason: "duplicate"}
	require.NoError(t, repo.MergeDevices(f.ctx, old, f.device, change, configActor()))
	f.unassigned(t, f.save(t))
}

func TestMergeDevicesRefusesSeparatePairs(t *testing.T) {
	for _, kind := range []string{"current hosts", "recorded owners", "prior suggestion"} {
		t.Run(kind, func(t *testing.T) {
			f := newMergeTxFixture(t)
			change := f.request(t)
			if kind == "prior suggestion" {
				f.exec(t, `INSERT INTO device_suggestion_decisions(suggestion_id,action,host_id,observed_ip,
 device_id,device_name,confidence_score,actor_kind)
 VALUES(uuid_generate_v4(),'keep_separate',$1,$2,$3,'Laptop',85,'config_key')`, f.targetHost, mergeTxIPTarget, f.source)
			} else {
				a, b := f.wired, f.targetHost
				var src, dst any
				if kind == "recorded owners" {
					a, b = f.retired, f.otherHost
					src, dst = f.source, f.target
				}
				f.exec(t, `INSERT INTO host_identity_decisions(host_low,host_high,ip_low,ip_high,device_low_before,
 device_high_before,action,basis_version,evidence_keys,evidence,actor_kind)
 VALUES(LEAST($1::uuid,$2::uuid),GREATEST($1::uuid,$2::uuid),'192.0.2.1','192.0.2.2',$3,$4,
 'keep_separate','review','{name}','{"name":"Laptop"}','config_key')`, a, b, src, dst)
			}
			before := f.snapshot(t)
			requireConflict(t, f.repo.MergeDevices(f.ctx, f.source, f.target, change, configActor()))
			require.Equal(t, before, f.snapshot(t))
		})
	}
}
