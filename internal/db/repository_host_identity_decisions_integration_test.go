//go:build integration

package db

import (
	"bytes"
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

type reviewPair struct {
	db        *DB
	repo      *HostRepository
	low, high uuid.UUID
	name      string
	actor     DecisionActor
}

func newReviewPair(t *testing.T) reviewPair {
	t.Helper()
	db := connectTestDB(t)
	low, high := uuid.New(), uuid.New()
	if bytes.Compare(low[:], high[:]) > 0 {
		low, high = high, low
	}
	name := "Studio " + low.String()
	_, err := db.ExecContext(t.Context(), `INSERT INTO hosts (id, ip_address, mdns_name, mac_address) VALUES
		($1,'192.0.2.227','desk-227.example','02:00:00:00:02:27'),
		($2,'192.0.2.228','desk-227.example','02:00:00:00:02:28')`, low, high)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx := context.Background()
		_, err := db.ExecContext(ctx, "DELETE FROM host_identity_decisions WHERE host_low=$1", low)
		assert.NoError(t, err)
		_, err = db.ExecContext(ctx, "DELETE FROM hosts WHERE id IN ($1,$2)", low, high)
		assert.NoError(t, err)
		_, err = db.ExecContext(ctx, "DELETE FROM devices WHERE name=$1", name)
		assert.NoError(t, err)
	})
	return reviewPair{db: db, repo: NewHostRepository(db), low: low, high: high, name: name,
		actor: DecisionActor{Kind: "oidc", OIDCIssuer: "https://id.example", OIDCSubject: "reviewer"}}
}

func (p reviewPair) matches(t *testing.T, selected uuid.UUID, count int) []HostIdentityMatch {
	t.Helper()
	rows, total, err := p.repo.GetHostIdentityMatches(t.Context(), selected, 0, 5)
	require.NoError(t, err)
	require.Len(t, rows, count)
	assert.Equal(t, int64(count), total)
	return rows
}

func (p reviewPair) checkOwners(t *testing.T, low, high *uuid.UUID) {
	t.Helper()
	var a, b *uuid.UUID
	require.NoError(t, p.db.QueryRowContext(t.Context(), `SELECT a.device_id,b.device_id
		FROM hosts a, hosts b WHERE a.id=$1 AND b.id=$2`, p.low, p.high).Scan(&a, &b))
	assert.Equal(t, low, a)
	assert.Equal(t, high, b)
}

func (p reviewPair) version(t *testing.T) string {
	t.Helper()
	forward := p.matches(t, p.low, 1)[0]
	reverse := p.matches(t, p.high, 1)[0]
	require.Equal(t, p.high, forward.HostID)
	require.Equal(t, p.low, reverse.HostID)
	require.NotEmpty(t, forward.EvidenceVersion)
	assert.Equal(t, forward.EvidenceVersion, reverse.EvidenceVersion)
	return forward.EvidenceVersion
}

func TestHostIdentityDecisionCreateAndReplay(t *testing.T) {
	ctx := t.Context()
	p := newReviewPair(t)
	req := HostIdentityDecision{Action: decisionMerge, EvidenceVersion: p.version(t)}
	err := p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor)
	require.True(t, errors.IsCode(err, errors.CodeValidation), "missing device name returned %v", err)
	req.DeviceName = p.name
	err = p.repo.DecideHostIdentity(ctx, p.low, uuid.New(), req, p.actor)
	require.True(t, errors.IsNotFound(err), "missing host returned %v", err)

	// A rejected attribution must roll back both new links and the device.
	err = p.repo.DecideHostIdentity(ctx, p.low, p.high, req, DecisionActor{Kind: "oidc"})
	require.Error(t, err)
	p.checkOwners(t, nil, nil)
	var count int
	require.NoError(t, p.db.GetContext(ctx, &count, "SELECT count(*) FROM devices WHERE name=$1", p.name))
	assert.Zero(t, count)

	// Submit from the high UUID first. Snapshot addresses must still be in canonical order.
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor))
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor))
	changed := req
	changed.DeviceName = "Another device"
	err = p.repo.DecideHostIdentity(ctx, p.low, p.high, changed, p.actor)
	assert.True(t, errors.IsConflict(err), "retry with another device name returned %v", err)
	var device uuid.UUID
	require.NoError(t, p.db.GetContext(ctx, &device, `SELECT d.id FROM devices d
		JOIN host_identity_decisions r ON r.result_device_id=d.id
		WHERE r.host_low=$1 AND r.host_high=$2 AND r.ip_low='192.0.2.227' AND r.ip_high='192.0.2.228'
		AND r.created_device AND d.name=$3 AND r.result_device_name=d.name AND r.basis_version=$4
		AND r.actor_kind='oidc' AND r.oidc_issuer=$5 AND r.oidc_subject=$6 AND r.api_key_id IS NULL
		AND r.evidence #>> '{shared,0,values,0}'='desk-227.example'
		AND r.evidence #>> '{differences,0,values,0}'='02:00:00:00:02:27'
		AND r.evidence #>> '{differences,0,other_values,0}'='02:00:00:00:02:28' AND r.superseded_at IS NULL`,
		p.low, p.high, p.name, req.EvidenceVersion, p.actor.OIDCIssuer, p.actor.OIDCSubject))
	p.checkOwners(t, &device, &device)
	p.matches(t, p.low, 0)

	devices := NewDeviceRepository(p.db)
	require.NoError(t, devices.DetachHost(ctx, device, p.low))
	require.NoError(t, devices.DetachHost(ctx, device, p.high))
	assert.NotEqual(t, req.EvidenceVersion, p.version(t), "a fresh review must differ from a retry")
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor))
	p.checkOwners(t, nil, nil)
	require.NoError(t, p.db.GetContext(ctx, &count,
		"SELECT count(*) FROM host_identity_decisions WHERE host_low=$1", p.low))
	assert.Equal(t, 1, count)
}

func TestHostIdentityDecisionOwnership(t *testing.T) {
	ctx := t.Context()
	p := newReviewPair(t)
	devices := NewDeviceRepository(p.db)
	owner, err := devices.CreateDevice(ctx, CreateDeviceInput{Name: p.name})
	require.NoError(t, err)
	req := HostIdentityDecision{Action: decisionSeparate, EvidenceVersion: p.version(t)}
	require.NoError(t, devices.AttachHost(ctx, owner.ID, p.low))
	err = p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor)
	require.True(t, errors.IsConflict(err), "stale owner returned %v", err)

	row := p.matches(t, p.low, 1)[0]
	assert.Equal(t, "192.0.2.227", row.SelectedIPAddress)
	assert.Equal(t, &owner.ID, row.SelectedDeviceID)
	assert.Equal(t, &owner.Name, row.SelectedDeviceName)
	req = HostIdentityDecision{Action: decisionMerge, EvidenceVersion: p.version(t), DeviceName: "Rename"}
	err = p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor)
	require.True(t, errors.IsCode(err, errors.CodeValidation), "extraneous device name returned %v", err)
	req.DeviceName = ""
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor))
	p.checkOwners(t, &owner.ID, &owner.ID)

	require.NoError(t, devices.DetachHost(ctx, owner.ID, p.high))
	other, err := devices.CreateDevice(ctx, CreateDeviceInput{Name: "Other"})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, devices.DeleteDevice(context.Background(), other.ID)) })
	require.NoError(t, devices.AttachHost(ctx, other.ID, p.high))
	req.EvidenceVersion = p.version(t)
	err = p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor)
	require.True(t, errors.IsConflict(err), "two owners returned %v", err)
	req.Action = decisionSeparate
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor))
	p.checkOwners(t, &owner.ID, &other.ID)
	p.matches(t, p.high, 0)
}

func TestHostIdentityDecisionKeepSeparate(t *testing.T) {
	ctx := t.Context()
	p := newReviewPair(t)
	req := HostIdentityDecision{Action: decisionSeparate, EvidenceVersion: p.version(t)}
	_, err := p.db.ExecContext(ctx, "UPDATE hosts SET mac_address='02:00:00:00:02:29' WHERE id=$1", p.high)
	require.NoError(t, err)
	err = p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor)
	require.True(t, errors.IsConflict(err), "changed differences returned %v", err)

	_, err = p.db.ExecContext(ctx, "UPDATE hosts SET mac_address='02:00:00:00:02:27' WHERE id=$1", p.high)
	require.NoError(t, err)
	req.EvidenceVersion = p.version(t)
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor))
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor))
	p.matches(t, p.low, 0)
	p.matches(t, p.high, 0)
	p.checkOwners(t, nil, nil)

	// Removing evidence and changing a shared name do not reopen the review.
	_, err = p.db.ExecContext(ctx, `UPDATE hosts SET mac_address=NULL, mdns_name='renamed-227.example'
		WHERE id IN ($1,$2)`, p.low, p.high)
	require.NoError(t, err)
	p.matches(t, p.low, 0)
	_, err = p.db.ExecContext(ctx, `UPDATE hosts SET mac_address='02:00:00:00:02:30'
		WHERE id IN ($1,$2)`, p.low, p.high)
	require.NoError(t, err)
	merge := HostIdentityDecision{Action: decisionMerge, EvidenceVersion: p.version(t), DeviceName: p.name}
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.high, p.low, merge, p.actor))
	err = p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor)
	assert.True(t, errors.IsConflict(err), "superseded retry returned %v", err)
	var history []string
	require.NoError(t, p.db.SelectContext(ctx, &history, `SELECT action FROM host_identity_decisions
		WHERE host_low=$1 ORDER BY superseded_at NULLS LAST`, p.low))
	assert.Equal(t, []string{decisionSeparate, decisionMerge}, history)
}

func TestHostIdentityDecisionConcurrentReview(t *testing.T) {
	ctx := t.Context()
	p := newReviewPair(t)
	version := p.version(t)
	merge := HostIdentityDecision{Action: decisionMerge, EvidenceVersion: version, DeviceName: p.name}
	separate := HostIdentityDecision{Action: decisionSeparate, EvidenceVersion: version}
	result := make(chan error, 1)
	go func() { result <- p.repo.DecideHostIdentity(ctx, p.high, p.low, merge, p.actor) }()
	separateErr := p.repo.DecideHostIdentity(ctx, p.low, p.high, separate, p.actor)
	mergeErr := <-result
	var actions []string
	require.NoError(t, p.db.SelectContext(ctx, &actions, "SELECT action FROM host_identity_decisions WHERE host_low=$1",
		p.low))
	if mergeErr == nil {
		require.True(t, errors.IsConflict(separateErr), "losing dismissal returned %v", separateErr)
		assert.Equal(t, []string{decisionMerge}, actions)
	} else {
		require.NoError(t, separateErr)
		require.True(t, errors.IsConflict(mergeErr), "losing merge returned %v", mergeErr)
		assert.Equal(t, []string{decisionSeparate}, actions)
		p.checkOwners(t, nil, nil)
	}
}

func TestHostIdentityDecisionRespectsDismissedSuggestion(t *testing.T) {
	ctx := t.Context()
	p := newReviewPair(t)
	devices := NewDeviceRepository(p.db)
	owner, err := devices.CreateDevice(ctx, CreateDeviceInput{Name: p.name})
	require.NoError(t, err)
	require.NoError(t, devices.AttachHost(ctx, owner.ID, p.high))
	req := HostIdentityDecision{Action: decisionMerge, EvidenceVersion: p.version(t)}
	require.NoError(t, devices.UpsertSuggestion(ctx, p.low, owner.ID, 60, "Shared name"))
	rows, err := devices.GetSuggestionsForDiscovery(ctx, []uuid.UUID{p.low})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, devices.DismissSuggestion(ctx, rows[0].ID, p.actor))
	t.Cleanup(func() {
		_, err := p.db.ExecContext(context.Background(),
			"DELETE FROM device_suggestion_decisions WHERE host_id=$1", p.low)
		assert.NoError(t, err)
	})

	err = p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor)
	assert.True(t, errors.IsConflict(err), "review after dismissal returned %v", err)
	p.checkOwners(t, nil, &owner.ID)

	require.NoError(t, devices.UpsertSuggestion(ctx, p.low, owner.ID, 80, "New evidence"))
	req.EvidenceVersion = p.version(t)
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor))
	p.checkOwners(t, &owner.ID, &owner.ID)
}

func TestHostIdentityDecisionBlankOwner(t *testing.T) {
	for _, selectedOwner := range []bool{true, false} {
		t.Run(map[bool]string{true: "selected", false: "peer"}[selectedOwner], func(t *testing.T) {
			p := newReviewPair(t)
			ctx := t.Context()
			devices := NewDeviceRepository(p.db)
			owner, err := devices.CreateDevice(ctx, CreateDeviceInput{Name: p.name})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, devices.DeleteDevice(context.Background(), owner.ID)) })
			linked, blank := p.low, ""
			if !selectedOwner {
				linked, blank = p.high, " \t "
			}
			_, err = devices.UpdateDevice(ctx, owner.ID, UpdateDeviceInput{Name: &blank})
			require.NoError(t, err)
			require.NoError(t, devices.AttachHost(ctx, owner.ID, linked))
			preview := p.matches(t, p.low, 1)[0]
			label := preview.DeviceName
			if selectedOwner {
				label = preview.SelectedDeviceName
			}
			require.NotNil(t, label)
			assert.Equal(t, owner.ID.String(), *label)
			req := HostIdentityDecision{Action: decisionMerge, EvidenceVersion: p.version(t)}
			require.NoError(t, p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor))
			p.checkOwners(t, &owner.ID, &owner.ID)
			var saved, original, current string
			require.NoError(t, p.db.QueryRowContext(ctx, `SELECT result_device_name,
				COALESCE(evidence #>> '{low,device_name}', evidence #>> '{high,device_name}'), d.name
				FROM host_identity_decisions r JOIN devices d ON d.id=r.result_device_id
				WHERE r.host_low=$1`, p.low).Scan(&saved, &original, &current))
			assert.Equal(t, owner.ID.String(), saved)
			assert.Equal(t, blank, original)
			assert.Equal(t, blank, current)
		})
	}
}
