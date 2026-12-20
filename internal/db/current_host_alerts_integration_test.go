//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestAlertRulesAcrossAddressReuse(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewAlertRepository(database)
	former := insertCurrentEditHost(t, database, currentAddrIP)
	create := func(id uuid.UUID) (*AlertRule, error) {
		return repo.CreateAlertRule(ctx, CreateAlertRuleInput{
			HostID: &id, Trigger: AlertTriggerBoth, ChannelURL: "https://alerts.invalid/host",
		})
	}
	original, err := create(former)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at = now() WHERE id = $1", former)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)
	current := insertCurrentEditHost(t, database, currentAddrIP)
	for _, id := range []uuid.UUID{former, uuid.New()} {
		rule, err := create(id)
		require.True(t, errors.IsNotFound(err), "host %s: %v", id, err)
		require.Nil(t, rule)
	}

	// The old rule still belongs to its original host. A new rule for the
	// successor and a tag rule are independent of that host's retirement.
	existing, err := repo.ListAlertRulesForHost(ctx, former)
	require.NoError(t, err)
	require.Equal(t, []*AlertRule{original}, existing)
	next, err := create(current)
	require.NoError(t, err)
	require.Equal(t, &current, next.HostID)
	tag := "lab"
	tagged, err := repo.CreateAlertRule(ctx, CreateAlertRuleInput{
		Tag: &tag, Trigger: AlertTriggerOnline, ChannelURL: "https://alerts.invalid/tag",
	})
	require.NoError(t, err)
	require.Nil(t, tagged.HostID)
	require.Equal(t, &tag, tagged.Tag)

	require.NoError(t, repo.DeleteAlertRule(ctx, original.ID))
	existing, err = repo.ListAlertRulesForHost(ctx, former)
	require.NoError(t, err)
	require.Equal(t, []*AlertRule{}, existing)
	remaining, err := repo.ListAlertRules(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []*AlertRule{next, tagged}, remaining)
}
