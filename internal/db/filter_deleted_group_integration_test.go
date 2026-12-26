//go:build integration

package db

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// TestHostFilter_DeletedGroup checks that a saved "not in this group" filter
// selects no hosts once the group is deleted, rather than all of them.
func TestHostFilter_DeletedGroup(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	groups := NewGroupRepository(database)
	ctx := context.Background()

	const member, other = "198.18.55.1", "198.18.55.2"
	deleteHosts := func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM hosts WHERE ip_address IN ($1::inet, $2::inet)`, member, other)
	}
	deleteHosts()
	t.Cleanup(deleteHosts)
	ids := make(map[string]uuid.UUID)
	for _, ip := range []string{member, other} {
		var id uuid.UUID
		require.NoError(t, database.QueryRowContext(ctx,
			`INSERT INTO hosts (ip_address) VALUES ($1) RETURNING id`, ip).Scan(&id))
		ids[ip] = id
	}
	group, err := groups.CreateGroup(ctx, CreateGroupInput{Name: "deleted-group-" + uuid.NewString()})
	require.NoError(t, err)
	_, err = groups.AddHostsToGroup(ctx, group.ID, []uuid.UUID{ids[member]})
	require.NoError(t, err)

	notInGroup := FilterExpr{Field: "group", Cmp: "is_not", Value: group.ID.String()}
	saved, err := json.Marshal(FilterExpr{Op: "AND", Conditions: []FilterExpr{
		{Field: "status", Cmp: "is_not", Value: "gone"},
		{Op: "OR", Conditions: []FilterExpr{notInGroup}},
	}})
	require.NoError(t, err)
	expr, err := ParseFilterExpr(saved)
	require.NoError(t, err)
	filters := &HostFilters{Search: "198.18.55.", Expr: expr}

	selected, err := repo.ListHostIDs(ctx, filters, 10)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{ids[other]}, selected)

	require.NoError(t, groups.DeleteGroup(ctx, group.ID))

	checkRejected := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), err)
		assert.Contains(t, err.Error(), group.ID.String())
	}
	t.Run("list and export", func(t *testing.T) {
		hosts, total, err := repo.ListHosts(ctx, filters, 0, 10)
		checkRejected(t, err)
		assert.Empty(t, hosts)
		assert.Zero(t, total)
	})
	t.Run("bulk actions", func(t *testing.T) {
		got, err := repo.ListHostIDs(ctx, filters, 10)
		checkRejected(t, err)
		assert.Empty(t, got)
	})
	t.Run("reclassify", func(t *testing.T) {
		got, err := repo.ListReclassifiableHostIDs(ctx, filters)
		checkRejected(t, err)
		assert.Empty(t, got)
	})
	// The group can be deleted after the check, before the hosts are read.
	t.Run("condition alone matches nothing", func(t *testing.T) {
		where, args, err := TranslateFilterExpr(&notInGroup, 1)
		require.NoError(t, err)
		var n int
		require.NoError(t, database.QueryRowContext(ctx, `SELECT count(*) FROM hosts h WHERE `+where, args...).Scan(&n))
		assert.Zero(t, n)
	})
}
