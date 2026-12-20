//go:build integration

package db

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func (p reviewPair) history(t *testing.T, id uuid.UUID, offset, limit, total int) []HostIdentityDecisionRecord {
	t.Helper()
	rows, count, err := p.repo.GetHostIdentityDecisions(t.Context(), id, offset, limit)
	require.NoError(t, err)
	assert.Equal(t, int64(total), count)
	require.NotNil(t, rows)
	require.Len(t, rows, min(limit, max(0, total-offset)))
	return rows
}

func TestHostIdentityDecisionHistory(t *testing.T) {
	p := newReviewPair(t)
	ctx := t.Context()
	p.history(t, p.low, 0, 5, 0)
	keep := HostIdentityDecision{Action: decisionSeparate, EvidenceVersion: p.version(t)}
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.high, p.low, keep, p.actor))
	low := p.history(t, p.low, 0, 5, 1)[0]
	high := p.history(t, p.high, 0, 5, 1)[0]
	assert.Equal(t, low.ID, high.ID)
	assert.NotEqual(t, uuid.Nil, low.ID)
	assert.Equal(t, p.low, low.Selected.HostID)
	assert.Equal(t, "192.0.2.227", low.Selected.IPAddress)
	assert.Equal(t, low.Selected, high.Other)
	assert.Equal(t, low.Other, high.Selected)
	assert.Equal(t, p.high, high.Selected.HostID)
	assert.Equal(t, []HostIdentityEvidence{{Kind: "name", Values: []string{"desk-227.example"}}}, low.Shared)
	assert.Equal(t, low.Shared, high.Shared)
	assert.Equal(t, []HostIdentityEvidence{{
		Kind: "mac", Values: []string{"02:00:00:00:02:28"}, OtherValues: []string{"02:00:00:00:02:27"},
	}}, high.Differences)
	require.Len(t, low.Differences, 1)
	assert.Equal(t, low.Differences[0].Values, high.Differences[0].OtherValues)
	assert.Nil(t, low.ResultDeviceID)
	assert.Nil(t, low.SupersededAt)
	assert.Equal(t, p.actor.Kind, low.ActorKind)

	_, err := p.db.ExecContext(ctx, "UPDATE hosts SET mac_address='02:00:00:00:02:27' WHERE id=$1", p.high)
	require.NoError(t, err)
	merge := HostIdentityDecision{Action: decisionMerge, EvidenceVersion: p.version(t), DeviceName: p.name}
	key := DecisionActor{Kind: "api_key", APIKeyID: uuid.NewString()}
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.low, p.high, merge, key))
	latest := p.history(t, p.high, 0, 1, 2)[0]
	assert.Equal(t, decisionMerge, latest.Action)
	assert.True(t, latest.CreatedDevice)
	assert.Equal(t, &p.name, latest.ResultDeviceName)
	assert.NotNil(t, latest.ResultDeviceID)
	assert.Nil(t, latest.Selected.DeviceID)
	assert.Nil(t, latest.Other.DeviceID)
	assert.Equal(t, []HostIdentityEvidence{}, latest.Differences)
	assert.Nil(t, latest.SupersededAt)
	assert.Equal(t, key.Kind, latest.ActorKind)
	earlier := p.history(t, p.high, 1, 1, 2)[0]
	assert.Equal(t, decisionSeparate, earlier.Action)
	assert.Equal(t, high.ID, earlier.ID)
	assert.Equal(t, high.Differences, earlier.Differences)
	assert.NotNil(t, earlier.SupersededAt)
	assert.False(t, latest.DecidedAt.Before(earlier.DecidedAt))
	p.history(t, p.high, 2, 1, 2)

	// Even with identical timestamps a page boundary must not skip a
	// decision or show it twice. Use the same tie break from either host.
	_, err = p.db.ExecContext(ctx, "UPDATE host_identity_decisions SET decided_at=$1 WHERE id=$2",
		earlier.DecidedAt, latest.ID)
	require.NoError(t, err)
	first := p.history(t, p.low, 0, 1, 2)[0]
	second := p.history(t, p.high, 1, 1, 2)[0]
	assert.Negative(t, bytes.Compare(first.ID[:], second.ID[:]))

	raw, err := json.Marshal(p.history(t, p.low, 0, 5, 2))
	require.NoError(t, err)
	for _, private := range []string{p.actor.OIDCIssuer, p.actor.OIDCSubject, key.APIKeyID,
		keep.EvidenceVersion, merge.EvidenceVersion, "prior_id", "evidence_keys", "basis_version"} {
		assert.NotContains(t, string(raw), private)
	}
}

func TestHostIdentityHistorySurvivesPeerDeletion(t *testing.T) {
	p := newReviewPair(t)
	ctx := t.Context()
	devices := NewDeviceRepository(p.db)
	owner, err := devices.CreateDevice(ctx, CreateDeviceInput{Name: p.name})
	require.NoError(t, err)
	require.NoError(t, devices.AttachHost(ctx, owner.ID, p.high))
	req := HostIdentityDecision{Action: decisionMerge, EvidenceVersion: p.version(t)}
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor))
	before := p.history(t, p.low, 0, 1, 1)[0]
	assert.Equal(t, &owner.ID, before.Other.DeviceID)
	assert.Equal(t, &p.name, before.Other.DeviceName)
	assert.Nil(t, before.Selected.DeviceID)
	assert.Equal(t, &owner.ID, before.ResultDeviceID)
	assert.False(t, before.CreatedDevice)

	renamed := "Changed " + p.name
	_, err = devices.UpdateDevice(ctx, owner.ID, UpdateDeviceInput{Name: &renamed})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := p.db.ExecContext(context.Background(), "DELETE FROM devices WHERE id=$1", owner.ID)
		assert.NoError(t, err)
	})
	assert.Equal(t, before, p.history(t, p.low, 0, 1, 1)[0])
	require.NoError(t, devices.DeleteDevice(ctx, owner.ID))
	require.NoError(t, p.repo.DeleteHost(ctx, p.high))
	_, _, err = p.repo.GetHostIdentityDecisions(ctx, p.high, 0, 1)
	assert.True(t, apierrors.IsNotFound(err))

	// An unrelated host reusing the address must not inherit its decisions.
	replacement := uuid.New()
	_, err = p.db.ExecContext(ctx, "INSERT INTO hosts (id, ip_address) VALUES ($1,'192.0.2.228')", replacement)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, p.repo.DeleteHost(context.Background(), replacement)) })
	p.history(t, replacement, 0, 1, 0)
	assert.Equal(t, before, p.history(t, p.low, 0, 1, 1)[0])
}
