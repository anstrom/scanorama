//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestHostIdentityRetiredBeforeDecision(t *testing.T) {
	for _, side := range []string{"low", "high"} {
		t.Run(side, func(t *testing.T) {
			ctx := t.Context()
			p := newReviewPair(t)
			version := p.version(t)
			retired := p.low
			if side == "high" {
				retired = p.high
			}
			_, err := p.db.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", retired)
			require.NoError(t, err)
			for _, id := range []uuid.UUID{p.low, p.high} {
				rows, count, err := p.repo.GetHostIdentityMatches(ctx, id, 0, 5)
				require.NoError(t, err)
				assert.Zero(t, count)
				assert.Equal(t, []HostIdentityMatch{}, rows)
			}
			for _, req := range []HostIdentityDecision{
				{Action: decisionMerge, EvidenceVersion: version, DeviceName: p.name},
				{Action: decisionSeparate, EvidenceVersion: version},
			} {
				err := p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor)
				assert.True(t, errors.IsConflict(err), "stale %s returned %v", req.Action, err)
			}
			p.checkOwners(t, nil, nil)
			p.history(t, retired, 0, 5, 0)
			var created bool
			require.NoError(t, p.db.GetContext(ctx, &created,
				"SELECT EXISTS (SELECT FROM devices WHERE name=$1)", p.name))
			assert.False(t, created)
		})
	}
}

func TestHostIdentityReplayAfterRetirement(t *testing.T) {
	ctx := t.Context()
	p := newReviewPair(t)
	req := HostIdentityDecision{Action: decisionMerge, EvidenceVersion: p.version(t), DeviceName: p.name}
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.low, p.high, req, p.actor))
	before := p.history(t, p.high, 0, 5, 1)
	device := before[0].ResultDeviceID
	require.NotNil(t, device)
	require.NoError(t, NewDeviceRepository(p.db).DetachHost(ctx, *device, p.high))
	_, err := p.db.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", p.high)
	require.NoError(t, err)

	// A retry acknowledges the original write without restoring the old link.
	require.NoError(t, p.repo.DecideHostIdentity(ctx, p.high, p.low, req, p.actor))
	p.checkOwners(t, device, nil)
	assert.Equal(t, before, p.history(t, p.high, 0, 5, 1))
}

// A Keep separate decision belongs to the reviewed pair, even if another
// occupant later uses the same address and advertises the same name.
func TestHostIdentityReplacementStartsFresh(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := t.Context()
	database, cleanup, err := setupCleanMigrationDatabase(context.Background(), testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	const insert = "INSERT INTO hosts (ip_address, mdns_name) VALUES ($1, 'printer.local') RETURNING id"
	selected := inventoryExec(t, database, insert, "192.0.2.1")
	const address = "192.0.2.2"
	old := inventoryExec(t, database, insert, address)
	repo := NewHostRepository(database)
	matches, _, err := repo.GetHostIdentityMatches(ctx, selected, 0, 1)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	keep := HostIdentityDecision{Action: decisionSeparate, EvidenceVersion: matches[0].EvidenceVersion}
	actor := DecisionActor{Kind: "config_key"}
	require.NoError(t, repo.DecideHostIdentity(ctx, selected, old, keep, actor))

	// Simulate reuse only inside this disposable database.
	_, err = database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", old)
	require.NoError(t, err)
	replacement := inventoryExec(t, database, insert, address)
	matches, count, err := repo.GetHostIdentityMatches(ctx, selected, 0, 1)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, int64(1), count)
	assert.Equal(t, replacement, matches[0].HostID)
	assert.NotEqual(t, keep.EvidenceVersion, matches[0].EvidenceVersion)
	err = repo.DecideHostIdentity(ctx, selected, replacement, keep, actor)
	assert.True(t, errors.IsConflict(err), "the old review cannot suppress a replacement")
	history, count, err := repo.GetHostIdentityDecisions(ctx, replacement, 0, 1)
	require.NoError(t, err)
	assert.Zero(t, count)
	assert.Empty(t, history)
}
