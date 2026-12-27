//go:build integration

package db

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupMemberSearchFiltersBeforePagination(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewGroupRepository(database)
	key := uuid.New().String()
	group, err := repo.CreateGroup(ctx, CreateGroupInput{Name: "search-test-" + key})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, repo.DeleteGroup(ctx, group.ID)) })
	names := []string{"alpha", "beta", "switch_last", "switch-last"}
	ids := make([]uuid.UUID, 0, len(names))
	for i, name := range names {
		id := uuid.New()
		ip := fmt.Sprintf("2001:db8:%s:%s::%x", key[:4], key[4:8], i+1)
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, hostname) VALUES ($1, $2, $3)`, id, ip, name)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, id)
			assert.NoError(t, err)
		})
		ids = append(ids, id)
	}
	_, err = repo.AddHostsToGroup(ctx, group.ID, ids)
	require.NoError(t, err)
	first, total, err := repo.GetGroupMembers(ctx, group.ID, 0, 2, "")
	require.NoError(t, err)
	require.Len(t, first, 2)
	assert.EqualValues(t, 4, total)
	for _, row := range first {
		assert.NotEqual(t, ids[2], row.ID)
	}
	found, total, err := repo.GetGroupMembers(ctx, group.ID, 0, 2, "SWITCH_L")
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, found, 1)
	assert.Equal(t, ids[2], found[0].ID)
	found, total, err = repo.GetGroupMembers(ctx, group.ID, 0, 2, "::4")
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, found, 1)
	assert.Equal(t, ids[3], found[0].ID)
}
