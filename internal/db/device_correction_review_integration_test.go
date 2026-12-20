//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const reviewOtherMAC = "02:00:00:00:00:55"

// reviewedAssignment reads the fixture host's current assignment the way an
// operator sees it: through GetDeviceAssignments on the owning device.
func reviewedAssignment(t *testing.T, f *macConflictFixture, device uuid.UUID) DeviceAddressAssignment {
	t.Helper()
	rows, _, err := NewDeviceRepository(f.database).GetDeviceAssignments(f.ctx, device, 0, 50)
	require.NoError(t, err)
	for i := range rows {
		if rows[i].HostID == f.host && rows[i].EndedAt == nil {
			return rows[i]
		}
	}
	require.Failf(t, "no current assignment", "host %s on device %s", f.host, device)
	return DeviceAddressAssignment{}
}

// reviewSplit builds a split request from what the operator reviewed.
func reviewSplit(a DeviceAddressAssignment) DeviceAddressCorrection {
	return DeviceAddressCorrection{
		AssignmentID: a.ID, IdentityRevision: a.IdentityRevision, NewDeviceName: "Laptop", Reason: "Separate",
	}
}

func setReviewMAC(t *testing.T, f *macConflictFixture, host uuid.UUID, mac string) {
	t.Helper()
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=$1 WHERE id=$2", mac, host)
	require.NoError(t, err)
}

func reviewRevision(n int64) *int64 { return &n }

func TestDeviceAssignmentsExposeReviewedIdentity(t *testing.T) {
	f := newMACConflictFixture(t)
	current := reviewedAssignment(t, f, f.device)
	require.NotNil(t, current.IdentityRevision, "a host never changed is at revision zero")
	assert.Equal(t, int64(0), *current.IdentityRevision)
	require.NotNil(t, current.CurrentMAC)
	assert.Equal(t, macConflictIncumbent, *current.CurrentMAC)

	setReviewMAC(t, f, f.host, reviewOtherMAC)
	current = reviewedAssignment(t, f, f.device)
	require.NotNil(t, current.IdentityRevision)
	assert.Equal(t, int64(1), *current.IdentityRevision)
	require.NotNil(t, current.CurrentMAC)
	assert.Equal(t, reviewOtherMAC, *current.CurrentMAC)

	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=NULL WHERE id=$1", f.host)
	require.NoError(t, err)
	current = reviewedAssignment(t, f, f.device)
	require.NotNil(t, current.IdentityRevision)
	assert.Equal(t, int64(2), *current.IdentityRevision)
	assert.Nil(t, current.CurrentMAC, "an address with no MAC reports none")

	// After the split the source keeps only a past assignment: no live identity to confirm.
	repo := NewDeviceRepository(f.database)
	target, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, reviewSplit(current),
		DecisionActor{Kind: "config_key"})
	require.NoError(t, err)
	past, total, err := repo.GetDeviceAssignments(f.ctx, f.device, 0, 50)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.NotNil(t, past[0].EndedAt)
	assert.Nil(t, past[0].IdentityRevision, "ended assignments carry no revision")
	assert.Nil(t, past[0].CurrentMAC, "ended assignments carry no MAC")
	moved := reviewedAssignment(t, f, target)
	require.NotNil(t, moved.IdentityRevision)
	assert.Equal(t, int64(3), *moved.IdentityRevision)
}

func TestCorrectDeviceAddressRequiresIdentityRevision(t *testing.T) {
	f := newMACConflictFixture(t)
	change := reviewSplit(reviewedAssignment(t, f, f.device))
	change.IdentityRevision = nil
	before := correctionSnapshot(t, f)
	id, err := NewDeviceRepository(f.database).CorrectDeviceAddress(f.ctx, f.device, f.host, change,
		DecisionActor{Kind: "config_key"})
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "%v", err)
	assert.Equal(t, uuid.Nil, id)
	assert.Equal(t, before, correctionSnapshot(t, f))
}

// The assignment row survives a MAC change, so only the revision shows that
// the reviewed identity is gone. A-B-A restores every visible value.
func TestCorrectDeviceAddressStaleIdentity(t *testing.T) {
	cases := []struct {
		name string
		macs []string
	}{
		{"MAC changed", []string{reviewOtherMAC}},
		{"MAC A to B to A", []string{reviewOtherMAC, macConflictIncumbent}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMACConflictFixture(t)
			repo := NewDeviceRepository(f.database)
			actor := DecisionActor{Kind: "config_key"}
			reviewed := reviewedAssignment(t, f, f.device)
			for _, mac := range tc.macs {
				setReviewMAC(t, f, f.host, mac)
			}
			fresh := reviewedAssignment(t, f, f.device)
			require.Equal(t, reviewed.ID, fresh.ID, "the assignment itself did not end")

			before := correctionSnapshot(t, f)
			id, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, reviewSplit(reviewed), actor)
			assert.True(t, apierrors.IsConflict(err), "%v", err)
			assert.Equal(t, uuid.Nil, id)
			assert.Equal(t, before, correctionSnapshot(t, f))

			target, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, reviewSplit(fresh), actor)
			require.NoError(t, err)
			assert.NotEqual(t, f.device, target)
		})
	}
}

// A successful correction changes the host link and so its revision. An
// exact retry still replays; the same review with another revision does not.
func TestCorrectDeviceAddressRetryAfterRevisionChange(t *testing.T) {
	f := newMACConflictFixture(t)
	repo := NewDeviceRepository(f.database)
	actor := DecisionActor{Kind: "config_key"}
	change := reviewSplit(reviewedAssignment(t, f, f.device))
	target, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	require.NoError(t, err)
	now := reviewedAssignment(t, f, target).IdentityRevision
	require.NotNil(t, now)
	require.NotEqual(t, *change.IdentityRevision, *now, "the correction advanced the revision")

	before := correctionSnapshot(t, f)
	retry, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	require.NoError(t, err)
	assert.Equal(t, target, retry)
	assert.Equal(t, before, correctionSnapshot(t, f))

	for _, revision := range []int64{*now, *change.IdentityRevision + 7} {
		other := change
		other.IdentityRevision = reviewRevision(revision)
		id, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, other, actor)
		assert.True(t, apierrors.IsConflict(err), "revision %d: %v", revision, err)
		assert.Equal(t, uuid.Nil, id)
		assert.Equal(t, before, correctionSnapshot(t, f))
	}
}

// An unassigned address reporting the device's known MAC still relies on it.
// Splitting the reviewed address must not carry that MAC to the new device.
func TestCorrectDeviceAddressSplitUnassignedPeerSharesMAC(t *testing.T) {
	f := newMACConflictFixture(t)
	repo := NewDeviceRepository(f.database)
	actor := DecisionActor{Kind: "config_key"}
	inventoryExec(t, f.database, `INSERT INTO device_known_macs(device_id,mac_address)
 VALUES ($1,$2) RETURNING id`, f.device, macConflictIncumbent)
	setReviewMAC(t, f, f.other, macConflictIncumbent)
	var peerDevice uuid.NullUUID
	require.NoError(t, f.database.GetContext(f.ctx, &peerDevice, "SELECT device_id FROM hosts WHERE id=$1", f.other))
	require.False(t, peerDevice.Valid, "the peer address is unassigned")

	change := reviewSplit(reviewedAssignment(t, f, f.device))
	before := correctionSnapshot(t, f)
	id, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	assert.True(t, apierrors.IsConflict(err), "%v", err)
	assert.Equal(t, uuid.Nil, id)
	assert.Equal(t, before, correctionSnapshot(t, f))

	// Once the peer stops reporting it, the same review goes through and the MAC follows.
	setReviewMAC(t, f, f.other, reviewOtherMAC)
	target, err := repo.CorrectDeviceAddress(f.ctx, f.device, f.host, change, actor)
	require.NoError(t, err)
	var owner uuid.UUID
	require.NoError(t, f.database.GetContext(f.ctx, &owner,
		"SELECT device_id FROM device_known_macs WHERE mac_address=$1", macConflictIncumbent))
	assert.Equal(t, target, owner)
}
