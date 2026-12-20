//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// TestCurrentGroupMembers checks that group membership reads and writes reach
// only current hosts, while a retired host's stored membership stays as
// history. It uses stored data only, in a scratch database where
// unique_ip_address is dropped so a successor can share the retired address.
func TestCurrentGroupMembers(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	_, err = database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)

	retired := seedRetiredHost(ctx, t, database)
	groups := NewGroupRepository(database)
	hosts := NewHostRepository(database)

	historic := createMembersGroup(ctx, t, groups, "historic")
	storeGroupMembership(ctx, t, database, historic, retired)
	successor := insertCurrentEditHost(t, database, currentAddrIP)

	t.Run("retired-only group stays visible with no members", func(t *testing.T) {
		assertGroupCounts(ctx, t, groups, historic, 0)
		page, total, err := groups.GetGroupMembers(ctx, historic, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(0), total)
		require.NotNil(t, page, "an empty page must encode as [] not null")
		assert.Empty(t, page)
		past, total, err := groups.GetGroupMembers(ctx, historic, 10, 10)
		require.NoError(t, err)
		assert.Zero(t, total)
		assert.Equal(t, []*Host{}, past)
	})
	t.Run("successor does not inherit membership", func(t *testing.T) {
		got, err := hosts.GetHostGroups(ctx, successor)
		require.NoError(t, err)
		assert.Empty(t, got)
		old, err := hosts.GetHostGroups(ctx, retired)
		require.NoError(t, err)
		require.Len(t, old, 1, "the retired host's membership stays readable as history")
		assert.Equal(t, historic, old[0].ID)
	})
	t.Run("mixed add is not found and atomic", func(t *testing.T) {
		testMixedGroupAdd(ctx, t, database, groups, retired, successor)
	})
	t.Run("mixed remove skips retired and missing", func(t *testing.T) {
		group := createMembersGroup(ctx, t, groups, "remove")
		storeGroupMembership(ctx, t, database, group, retired)
		storeGroupMembership(ctx, t, database, group, successor)
		n, err := groups.RemoveHostsFromGroup(ctx, group, []uuid.UUID{retired, successor, uuid.New()})
		require.NoError(t, err)
		assert.Equal(t, int64(1), n, "only the current membership counts")
		assert.Equal(t, []uuid.UUID{retired}, storedGroupMembers(ctx, t, database, group),
			"the retired host's membership is history and stays")
		assertGroupCounts(ctx, t, groups, group, 0)
	})
	t.Run("counts and pages hold only current members", func(t *testing.T) {
		testCurrentGroupPaging(ctx, t, database, groups, retired)
	})
}

func testMixedGroupAdd(
	ctx context.Context, t *testing.T, database *DB, groups *GroupRepository, retired, successor uuid.UUID,
) {
	t.Helper()
	group := createMembersGroup(ctx, t, groups, "add")
	for name, ids := range map[string][]uuid.UUID{
		"retired": {successor, retired},
		"missing": {successor, uuid.New()},
	} {
		n, err := groups.AddHostsToGroup(ctx, group, ids)
		assert.True(t, errors.IsNotFound(err), "%s: want not found, got %v", name, err)
		assert.Zero(t, n, name)
		assert.Empty(t, storedGroupMembers(ctx, t, database, group), "%s: no membership may be added", name)
	}

	n, err := groups.AddHostsToGroup(ctx, group, []uuid.UUID{successor, successor})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "a repeated current ID counts once")
	n, err = groups.AddHostsToGroup(ctx, group, []uuid.UUID{successor})
	require.NoError(t, err)
	assert.Zero(t, n, "an existing membership does not count")
	assert.Equal(t, []uuid.UUID{successor}, storedGroupMembers(ctx, t, database, group))
	assertGroupCounts(ctx, t, groups, group, 1)
}

// testCurrentGroupPaging stores a retired member that sorts before every
// current one, so filtering after LIMIT/OFFSET would show as a short page or
// a wrong total.
func testCurrentGroupPaging(
	ctx context.Context, t *testing.T, database *DB, groups *GroupRepository, retired uuid.UUID,
) {
	t.Helper()
	group := createMembersGroup(ctx, t, groups, "paging")
	storeGroupMembership(ctx, t, database, group, retired)
	current := make([]uuid.UUID, 0, 3)
	for _, ip := range []string{"192.0.2.90", "192.0.2.91", "192.0.2.92"} {
		id := insertCurrentEditHost(t, database, ip)
		storeGroupMembership(ctx, t, database, group, id)
		current = append(current, id)
	}
	assertGroupCounts(ctx, t, groups, group, len(current))

	for _, tc := range []struct {
		offset int
		want   []uuid.UUID
	}{{0, current[:2]}, {2, current[2:]}, {4, []uuid.UUID{}}} {
		page, total, err := groups.GetGroupMembers(ctx, group, tc.offset, 2)
		require.NoError(t, err)
		assert.Equal(t, int64(len(current)), total, "offset %d", tc.offset)
		require.NotNil(t, page)
		got := make([]uuid.UUID, 0, len(page))
		for _, h := range page {
			got = append(got, h.ID)
		}
		assert.Equal(t, tc.want, got, "offset %d", tc.offset)
	}
}

// assertGroupCounts checks the member count GetGroup and ListGroups report.
func assertGroupCounts(ctx context.Context, t *testing.T, groups *GroupRepository, id uuid.UUID, want int) {
	t.Helper()
	g, err := groups.GetGroup(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, want, g.MemberCount, "GetGroup")
	all, err := groups.ListGroups(ctx)
	require.NoError(t, err)
	for _, listed := range all {
		if listed.ID == id {
			assert.Equal(t, want, listed.MemberCount, "ListGroups")
			return
		}
	}
	t.Errorf("ListGroups omits group %s", id)
}

func createMembersGroup(ctx context.Context, t *testing.T, groups *GroupRepository, name string) uuid.UUID {
	t.Helper()
	g, err := groups.CreateGroup(ctx, CreateGroupInput{Name: name})
	require.NoError(t, err)
	return g.ID
}

// storeGroupMembership writes a membership row directly, as earlier versions
// did before the host was retired.
func storeGroupMembership(ctx context.Context, t *testing.T, database *DB, group, host uuid.UUID) {
	t.Helper()
	_, err := database.ExecContext(ctx,
		"INSERT INTO host_group_members (host_id, group_id) VALUES ($1, $2)", host, group)
	require.NoError(t, err)
}

// storedGroupMembers lists every stored membership row, retired hosts included.
func storedGroupMembers(ctx context.Context, t *testing.T, database *DB, group uuid.UUID) []uuid.UUID {
	t.Helper()
	ids := make([]uuid.UUID, 0)
	require.NoError(t, database.SelectContext(ctx, &ids,
		"SELECT host_id FROM host_group_members WHERE group_id = $1 ORDER BY host_id", group))
	return ids
}

// Hold retirement open until PostgreSQL confirms that each membership
// edit is waiting for it. Neither edit may change the former host's groups.
func TestGroupEditsWaitForRetirement(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	groups := NewGroupRepository(database)
	group := createMembersGroup(ctx, t, groups, "retiring")
	add := insertCurrentEditHost(t, database, "192.0.2.30")
	remove := insertCurrentEditHost(t, database, "192.0.2.31")
	storeGroupMembership(ctx, t, database, group, remove)

	for _, tc := range []struct {
		name string
		id   uuid.UUID
		edit func(context.Context, uuid.UUID, []uuid.UUID) (int64, error)
	}{
		{"add", add, groups.AddHostsToGroup},
		{"remove", remove, groups.RemoveHostsFromGroup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			var worker sync.WaitGroup
			defer func() {
				_ = tx.Rollback()
				worker.Wait()
			}()
			var blocker int
			require.NoError(t, tx.GetContext(ctx, &blocker,
				"UPDATE hosts SET retired_at=now() WHERE id=$1 RETURNING pg_backend_pid()", tc.id))
			var changed int64
			var editErr error
			worker.Go(func() {
				changed, editErr = tc.edit(ctx, group, []uuid.UUID{tc.id})
			})
			require.Eventually(t, func() bool {
				var blocked bool
				return database.GetContext(ctx, &blocked, recountRaceWaitingQuery, blocker) == nil && blocked
			}, 5*time.Second, 10*time.Millisecond)
			require.NoError(t, tx.Commit())
			worker.Wait()
			if tc.id == add {
				require.True(t, errors.IsNotFound(editErr), "got %v", editErr)
			} else {
				require.NoError(t, editErr)
			}
			assert.Zero(t, changed)
			assert.Equal(t, []uuid.UUID{remove}, storedGroupMembers(ctx, t, database, group))
		})
	}
}
