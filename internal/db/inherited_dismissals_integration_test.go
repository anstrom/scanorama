//go:build integration

package db

import (
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const (
	inheritedIPLoose   = "198.51.100.45"
	inheritedIPAdopted = "198.51.100.46"
	inheritedName      = "laptop-1533.example"
	inheritedScore     = 85
	inheritedReason    = "name"
)

// inheritedFixture adds an unlinked address to the merge fixture. It shares a
// name with the target's and the unrelated device's addresses, so identity
// matching pairs it with both until a decision says otherwise.
type inheritedFixture struct {
	*mergeTxFixture
	loose uuid.UUID // unlinked host reviewed against the source
}

func newInheritedFixture(t *testing.T) *inheritedFixture {
	t.Helper()
	f := &inheritedFixture{mergeTxFixture: newMergeTxFixture(t)}
	f.loose = inventoryExec(t, f.database, `INSERT INTO hosts (ip_address, status, mdns_name)
		VALUES ($1, 'up', $2) RETURNING id`, inheritedIPLoose, inheritedName)
	f.exec(t, "UPDATE hosts SET mdns_name = $1 WHERE id IN ($2, $3)", inheritedName, f.targetHost, f.otherHost)
	return f
}

// suggest records a pending suggestion and returns its ID.
func (f *inheritedFixture) suggest(t *testing.T, host, device uuid.UUID) uuid.UUID {
	t.Helper()
	require.NoError(t, f.repo.UpsertSuggestion(f.ctx, host, device, inheritedScore, inheritedReason))
	var id uuid.UUID
	require.NoError(t, f.database.GetContext(f.ctx, &id,
		"SELECT id FROM device_suggestions WHERE host_id = $1 AND device_id = $2", host, device))
	return id
}

// decide inserts a decision snapshot with an explicit time, as an older review
// would have left it. No suggestion row needs to survive for it to count.
func (f *inheritedFixture) decide(t *testing.T, action string, device uuid.UUID, at time.Time) {
	t.Helper()
	f.exec(t, `INSERT INTO device_suggestion_decisions (suggestion_id, action, decided_at, host_id,
		observed_ip, device_id, device_name, confidence_score, actor_kind)
		VALUES (uuid_generate_v4(), $1, $2, $3, $4, $5, $6, $7, 'config_key')`,
		action, at, f.loose, inheritedIPLoose, device, mergeTxSourceName, inheritedScore)
}

func (f *inheritedFixture) merge(t *testing.T) {
	t.Helper()
	require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, f.request(t), configActor()))
}

func (f *inheritedFixture) discovered(t *testing.T, host uuid.UUID) []uuid.UUID {
	t.Helper()
	got, err := f.repo.GetSuggestionsForDiscovery(f.ctx, []uuid.UUID{host})
	require.NoError(t, err)
	devices := make([]uuid.UUID, 0, len(got))
	for _, s := range got {
		devices = append(devices, s.DeviceID)
	}
	return devices
}

func (f *inheritedFixture) matches(t *testing.T, host uuid.UUID) []uuid.UUID {
	t.Helper()
	got, total, err := NewHostRepository(f.database).GetHostIdentityMatches(f.ctx, host, 0, 50)
	require.NoError(t, err)
	hosts := make([]uuid.UUID, 0, len(got))
	for i := range got {
		hosts = append(hosts, got[i].HostID)
	}
	assert.Equal(t, int64(len(hosts)), total, "the total counts the same candidates as the page")
	return hosts
}

func (f *inheritedFixture) deviceOf(t *testing.T, host uuid.UUID) uuid.NullUUID {
	t.Helper()
	var device uuid.NullUUID
	require.NoError(t, f.database.GetContext(f.ctx, &device, "SELECT device_id FROM hosts WHERE id = $1", host))
	return device
}

// TestInheritedDismissalsBlockResurfacing reviews an unlinked address against
// a duplicate record, then merges that record into the one an operator keeps.
// Whatever kept the address apart from the absorbed record keeps it apart from
// the survivor: discovery, identity matching from either side and a stale
// suggestion ID. The unrelated printer stays suggestible and matchable.
func TestInheritedDismissalsBlockResurfacing(t *testing.T) {
	cases := map[string]func(*testing.T, *inheritedFixture){
		"dismissed suggestion": func(t *testing.T, f *inheritedFixture) {
			f.suggest(t, f.loose, f.source)
			f.exec(t, "UPDATE device_suggestions SET dismissed = true WHERE host_id = $1 AND device_id = $2",
				f.loose, f.source)
		},
		"dismissed through review": func(t *testing.T, f *inheritedFixture) {
			require.NoError(t, f.repo.DismissSuggestion(f.ctx, f.suggest(t, f.loose, f.source), configActor()))
		},
		"latest keep_separate": func(t *testing.T, f *inheritedFixture) {
			now := time.Now()
			f.decide(t, decisionMerge, f.source, now.Add(-2*time.Hour))
			f.decide(t, decisionSeparate, f.source, now.Add(-time.Hour))
		},
	}
	for name, prior := range cases {
		t.Run(name, func(t *testing.T) {
			f := newInheritedFixture(t)
			prior(t, f)
			stale := f.suggest(t, f.loose, f.target) // proposed before the merge, never reviewed
			f.suggest(t, f.loose, f.other)
			f.merge(t)

			// Discovery runs again after the merge and proposes the survivor.
			f.suggest(t, f.loose, f.target)
			assert.Equal(t, []uuid.UUID{f.other}, f.discovered(t, f.loose))

			assert.NotContains(t, f.matches(t, f.loose), f.targetHost)
			assert.Contains(t, f.matches(t, f.loose), f.otherHost)
			assert.NotContains(t, f.matches(t, f.targetHost), f.loose)
			assert.Contains(t, f.matches(t, f.targetHost), f.otherHost)
			assert.Contains(t, f.matches(t, f.otherHost), f.loose)

			require.True(t, apierrors.IsConflict(f.repo.AcceptSuggestion(f.ctx, stale, configActor())))
			assert.False(t, f.deviceOf(t, f.loose).Valid, "a stale suggestion cannot link through the survivor")
			assert.Zero(t, f.count(t, `SELECT count(*) FROM device_suggestion_decisions
				WHERE host_id = $1 AND device_id = $2`, f.loose, f.target))
			assert.Equal(t, []uuid.UUID{f.other}, f.discovered(t, f.loose))
		})
	}
}

// A keep_separate followed by a later link is not in force, so the survivor
// may be proposed and matched as usual once the address is unlinked again.
func TestInheritedDismissalsFollowLatestDecision(t *testing.T) {
	f := newInheritedFixture(t)
	now := time.Now()
	f.decide(t, decisionSeparate, f.source, now.Add(-2*time.Hour))
	f.decide(t, decisionMerge, f.source, now.Add(-time.Hour))
	f.merge(t)

	f.suggest(t, f.loose, f.target)
	assert.Equal(t, []uuid.UUID{f.target}, f.discovered(t, f.loose))
	assert.Contains(t, f.matches(t, f.loose), f.targetHost)
	assert.Contains(t, f.matches(t, f.targetHost), f.loose)
}

// The same request sent again after a merge reports the decision it made,
// and never acts on the survivor in its place.
func TestInheritedDismissalsReplayPreviousDecision(t *testing.T) {
	f := newInheritedFixture(t)
	dismissed := f.suggest(t, f.loose, f.source)
	require.NoError(t, f.repo.DismissSuggestion(f.ctx, dismissed, configActor()))
	adopted := inventoryExec(t, f.database, `INSERT INTO hosts (ip_address, status)
		VALUES ($1, 'up') RETURNING id`, inheritedIPAdopted)
	accepted := f.suggest(t, adopted, f.source)
	require.NoError(t, f.repo.AcceptSuggestion(f.ctx, accepted, configActor()))
	f.merge(t)

	require.NoError(t, f.repo.DismissSuggestion(f.ctx, dismissed, configActor()))
	requireConflict(t, f.repo.AcceptSuggestion(f.ctx, dismissed, configActor()))
	assert.False(t, f.deviceOf(t, f.loose).Valid)

	require.NoError(t, f.repo.AcceptSuggestion(f.ctx, accepted, configActor()))
	requireConflict(t, f.repo.DismissSuggestion(f.ctx, accepted, configActor()))
	assert.Equal(t, uuid.NullUUID{UUID: f.target, Valid: true}, f.deviceOf(t, adopted),
		"the merge moved the accepted address and a replay leaves it there")
	assert.Equal(t, 1, f.count(t, "SELECT count(*) FROM device_suggestion_decisions WHERE suggestion_id = $1",
		dismissed))
	assert.Equal(t, 1, f.count(t, "SELECT count(*) FROM device_suggestion_decisions WHERE suggestion_id = $1",
		accepted))
}

// A dismissal against the absorbed record says nothing about other devices.
func TestInheritedDismissalsLeaveUnrelatedDevice(t *testing.T) {
	f := newInheritedFixture(t)
	require.NoError(t, f.repo.DismissSuggestion(f.ctx, f.suggest(t, f.loose, f.source), configActor()))
	printer := f.suggest(t, f.loose, f.other)
	f.merge(t)

	assert.Equal(t, []uuid.UUID{f.other}, f.discovered(t, f.loose))
	require.NoError(t, f.repo.AcceptSuggestion(f.ctx, printer, configActor()))
	assert.Equal(t, uuid.NullUUID{UUID: f.other, Valid: true}, f.deviceOf(t, f.loose))
	var action string
	require.NoError(t, f.database.GetContext(f.ctx, &action,
		"SELECT action FROM device_suggestion_decisions WHERE suggestion_id = $1", printer))
	assert.Equal(t, decisionMerge, action)
	var ended sql.NullTime
	require.NoError(t, f.database.GetContext(f.ctx, &ended,
		"SELECT ended_at FROM device_address_assignments WHERE host_id = $1 AND device_id = $2", f.loose, f.other))
	assert.False(t, ended.Valid, "the printer holds an open assignment for the address")
}

func TestInheritedDismissalsAcrossTwoMerges(t *testing.T) {
	f := newInheritedFixture(t)
	f.decide(t, decisionSeparate, f.source, time.Now())
	f.merge(t)
	final := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES('Final') RETURNING id")
	stale := f.suggest(t, f.loose, final)
	change := DeviceMergeRequest{EvidenceVersion: f.preview(t, f.target, final), Reason: "duplicate"}
	require.NoError(t, f.repo.MergeDevices(f.ctx, f.target, final, change, configActor()))
	require.Empty(t, f.discovered(t, f.loose))
	require.NotContains(t, f.matches(t, f.loose), f.targetHost)
	require.True(t, apierrors.IsConflict(f.repo.AcceptSuggestion(f.ctx, stale, configActor())))
	require.False(t, f.deviceOf(t, f.loose).Valid)
}
