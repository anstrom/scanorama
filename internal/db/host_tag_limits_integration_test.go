//go:build integration

package db

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// storeHostTags writes the column itself, as a host from before the limits
// were enforced can have it.
func storeHostTags(t *testing.T, database *DB, id uuid.UUID, tags []string) {
	t.Helper()
	_, err := database.ExecContext(context.Background(),
		"UPDATE hosts SET tags = $1 WHERE id = $2", pq.Array(tags), id)
	require.NoError(t, err)
}

func requireTagsRefused(t *testing.T, err error, message string) {
	t.Helper()
	require.ErrorContains(t, err, message)
	require.True(t, errors.IsCode(err, errors.CodeValidation), "want a validation error, got %v", err)
}

// hostTagWrites are the ways to replace a host's tags and to add to them.
func hostTagWrites(repo *HostRepository) (replace, add map[string]func(uuid.UUID, []string) error) {
	ctx := context.Background()
	bulk := func(action string) func(uuid.UUID, []string) error {
		return func(id uuid.UUID, tags []string) error {
			_, err := repo.BulkUpdateTags(ctx, []uuid.UUID{id}, tags, action)
			return err
		}
	}
	replace = map[string]func(uuid.UUID, []string) error{
		"update host": func(id uuid.UUID, tags []string) error {
			_, err := repo.UpdateHost(ctx, id, UpdateHostInput{Tags: &tags})
			return err
		},
		"replace":  func(id uuid.UUID, tags []string) error { return repo.UpdateHostTags(ctx, id, tags) },
		"bulk set": bulk("set"),
	}
	add = map[string]func(uuid.UUID, []string) error{
		"add":      func(id uuid.UUID, tags []string) error { return repo.AddHostTags(ctx, id, tags) },
		"bulk add": bulk("add"),
	}
	return replace, add
}

func TestHostTagLimits_Create(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	const ip = "198.51.100.220"

	// 101 tags that are 100 once folded.
	id := createTaggedHost(t, database, ip, append(numberedTags(MaxHostTagCount), " TAG000 ")...)
	assert.Len(t, storedHostTags(t, database, id), MaxHostTagCount)

	const refusedIP = "198.51.100.221"
	_, err := repo.CreateHost(ctx, CreateHostInput{IPAddress: refusedIP, Tags: numberedTags(MaxHostTagCount + 1)})
	requireTagsRefused(t, err, "too many tags")
	var count int
	require.NoError(t, database.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM hosts WHERE ip_address = $1::inet", refusedIP).Scan(&count))
	assert.Zero(t, count)
}

func TestHostTagLimits_Replace(t *testing.T) {
	database := connectTestDB(t)
	id := createTaggedHost(t, database, "198.51.100.222")
	over := numberedTags(MaxHostTagCount + 5)
	replace, _ := hostTagWrites(NewHostRepository(database))

	for name, write := range replace {
		t.Run(name, func(t *testing.T) {
			storeHostTags(t, database, id, []string{"old"})
			requireTagsRefused(t, write(id, over), "too many tags")
			requireTagsRefused(t, write(id, []string{strings.Repeat("x", MaxHostTagLength+1)}), "maximum length")
			assert.Equal(t, []string{"old"}, storedHostTags(t, database, id))

			folded := append(numberedTags(MaxHostTagCount), "TAG000", " ")
			require.NoError(t, write(id, folded))
			assert.Equal(t, numberedTags(MaxHostTagCount), storedHostTags(t, database, id))

			storeHostTags(t, database, id, over)
			requireTagsRefused(t, write(id, append([]string{"new"}, over[1:]...)), "too many tags")
			assert.Equal(t, over, storedHostTags(t, database, id))
			require.NoError(t, write(id, over[1:]), "a list that only removes tags")
			assert.Equal(t, over[1:], storedHostTags(t, database, id))
		})
	}
}

func TestHostTagLimits_Add(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	id := createTaggedHost(t, database, "198.51.100.223")
	full := numberedTags(MaxHostTagCount)
	over := numberedTags(MaxHostTagCount + 5)
	_, add := hostTagWrites(repo)

	for name, write := range add {
		t.Run(name, func(t *testing.T) {
			storeHostTags(t, database, id, full[1:])
			requireTagsRefused(t, write(id, []string{"new-1", "new-2"}), "would have 101")
			assert.Equal(t, full[1:], storedHostTags(t, database, id))
			require.NoError(t, write(id, []string{"TAG001", " Tag000 "}), "one of them is new")
			assert.ElementsMatch(t, full, storedHostTags(t, database, id))
			require.NoError(t, write(id, full), "nothing new")

			storeHostTags(t, database, id, over)
			requireTagsRefused(t, write(id, []string{"new"}), "too many tags")
			assert.Equal(t, over, storedHostTags(t, database, id))
		})
	}

	storeHostTags(t, database, id, over)
	require.NoError(t, repo.RemoveHostTags(ctx, id, over[:1]))
	_, err := repo.BulkUpdateTags(ctx, []uuid.UUID{id}, over[1:2], "remove")
	require.NoError(t, err)
	assert.ElementsMatch(t, over[2:], storedHostTags(t, database, id))
}

// A stored tag that is too long can be kept only by a write that adds none.
func TestHostTagLimits_StoredLongTag(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	id := createTaggedHost(t, database, "198.51.100.229")
	long := strings.Repeat("é", MaxHostTagLength+1)
	stored := []string{"a", "b", long}
	replace, add := hostTagWrites(repo)

	for name, write := range replace {
		t.Run(name, func(t *testing.T) {
			storeHostTags(t, database, id, stored)
			requireTagsRefused(t, write(id, []string{"a", "b", long, "new"}), "maximum length")
			assert.Equal(t, stored, storedHostTags(t, database, id))
			for _, tags := range [][]string{stored, {"a", long}, {"a", "new"}} {
				require.NoError(t, write(id, tags))
				assert.Equal(t, tags, storedHostTags(t, database, id))
			}
		})
	}
	for name, write := range add {
		t.Run(name, func(t *testing.T) {
			storeHostTags(t, database, id, stored)
			requireTagsRefused(t, write(id, []string{"new"}), "maximum length")
			assert.Equal(t, stored, storedHostTags(t, database, id))
			require.NoError(t, write(id, []string{"A"}), "nothing new")
			assert.ElementsMatch(t, stored, storedHostTags(t, database, id))
			require.NoError(t, repo.RemoveHostTags(ctx, id, []string{long}))
			require.NoError(t, write(id, []string{"new"}))
			assert.ElementsMatch(t, []string{"a", "b", "new"}, storedHostTags(t, database, id))
		})
	}

	storeHostTags(t, database, id, stored)
	hostname := "renamed"
	_, err := repo.UpdateHost(ctx, id, UpdateHostInput{Hostname: &hostname})
	require.NoError(t, err, "an edit of another field")
	assert.Equal(t, stored, storedHostTags(t, database, id))

	// One such host stops a bulk change of others.
	free := createTaggedHost(t, database, "198.51.100.230", "old")
	for action, tags := range map[string][]string{"add": {"new"}, "set": {long, "a"}} {
		n, err := repo.BulkUpdateTags(ctx, []uuid.UUID{free, id}, tags, action)
		requireTagsRefused(t, err, "maximum length")
		assert.Zero(t, n)
		assert.Equal(t, []string{"old"}, storedHostTags(t, database, free), action)
		assert.Equal(t, stored, storedHostTags(t, database, id), action)
	}
}

// One host over the limit stops the whole bulk change.
func TestHostTagLimits_BulkIsAllOrNothing(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	full := createTaggedHost(t, database, "198.51.100.224", numberedTags(MaxHostTagCount)...)
	free := createTaggedHost(t, database, "198.51.100.225", "old")

	n, err := repo.BulkUpdateTags(ctx, []uuid.UUID{free, full, uuid.New()}, []string{"new"}, "add")
	requireTagsRefused(t, err, full.String())
	assert.Zero(t, n)
	assert.Equal(t, []string{"old"}, storedHostTags(t, database, free))
	assert.Len(t, storedHostTags(t, database, full), MaxHostTagCount)
}

// A refused tag list leaves the other fields of the update alone too.
func TestHostTagLimits_UpdateHostChangesNothing(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	id := createTaggedHost(t, database, "198.51.100.226", "old")
	hostname, tags := "renamed", numberedTags(MaxHostTagCount+1)

	_, err := repo.UpdateHost(ctx, id, UpdateHostInput{Hostname: &hostname, Tags: &tags})
	requireTagsRefused(t, err, "too many tags")
	host, err := repo.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, host.Hostname)
	assert.Equal(t, []string{"old"}, []string(host.Tags))
}

// Adds at the same time cannot take a host past the limit together.
func TestHostTagLimits_ConcurrentAdds(t *testing.T) {
	database := connectTestDB(t)
	id := createTaggedHost(t, database, "198.51.100.227")
	_, add := hostTagWrites(NewHostRepository(database))
	const room, writers = 3, 12
	database.SetMaxOpenConns(writers)

	for name, write := range add {
		t.Run(name, func(t *testing.T) {
			storeHostTags(t, database, id, numberedTags(MaxHostTagCount-room))
			errs := make([]error, writers)
			var wg sync.WaitGroup
			for i := range writers {
				wg.Go(func() { errs[i] = write(id, []string{fmt.Sprintf("new-%d", i)}) })
			}
			wg.Wait()

			added := 0
			for _, err := range errs {
				if err == nil {
					added++
					continue
				}
				requireTagsRefused(t, err, "too many tags")
			}
			assert.Equal(t, room, added)
			assert.Len(t, storedHostTags(t, database, id), MaxHostTagCount)
		})
	}
}

// A write that waits for another one is checked against what that one stored.
func TestHostTagLimits_CheckedAfterWaiting(t *testing.T) {
	database := connectTestDB(t)
	database.SetMaxOpenConns(3) // the first write, the waiting one and the check for the lock
	ctx := context.Background()
	id := createTaggedHost(t, database, "198.51.100.228")
	replace, add := hostTagWrites(NewHostRepository(database))
	full := numberedTags(MaxHostTagCount)
	over := numberedTags(MaxHostTagCount + 5)

	run := func(write func(uuid.UUID, []string) error, before, during, tags []string) func(*testing.T) {
		return func(t *testing.T) {
			storeHostTags(t, database, id, before)
			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			var pid int
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid))
			_, err = tx.ExecContext(ctx, "UPDATE hosts SET tags = $1 WHERE id = $2", pq.Array(during), id)
			require.NoError(t, err)

			done := make(chan error, 1)
			go func() { done <- write(id, tags) }()
			require.Eventually(t, func() bool {
				var waiting bool
				err := database.QueryRowContext(ctx, `SELECT EXISTS (
					SELECT FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting)
				return err == nil && waiting
			}, 10*time.Second, 10*time.Millisecond, "the write does not wait for the other one")
			require.NoError(t, tx.Commit())

			requireTagsRefused(t, <-done, "too many tags")
			assert.Equal(t, during, storedHostTags(t, database, id))
		}
	}
	source := createTaggedHost(t, database, "198.51.100.229", "new")
	merge := func(target uuid.UUID, _ []string) error {
		_, err := NewHostRepository(database).MergeHosts(ctx, target, source)
		return err
	}
	t.Run("merge", run(merge, full[1:], full, nil))
	assert.Equal(t, []string{"new"}, storedHostTags(t, database, source))
	for name, write := range add {
		t.Run(name, run(write, full[1:], full, []string{"new"}))
	}
	// The list only removed tags when it was sent, but would now bring one back.
	for name, write := range replace {
		t.Run(name, run(write, over, over[2:], over[1:]))
	}
}

func TestHostTagLimits_Merge(t *testing.T) {
	f := newDuplicateFixture(t)
	ctx := t.Context()
	target := f.discover(dupIP1, "")
	f.sight(dupIP1, "")
	source := f.discover(dupIP2, "")
	all := numberedTags(120)
	storeHostTags(t, f.database, target, all[:60])
	storeHostTags(t, f.database, source, all[60:])
	f.sight(dupIP2, "")
	f.assertPair(target, source, "name")

	history, err := f.hosts.GetHostIPHistory(ctx, source)
	require.NoError(t, err)
	require.NotEmpty(t, history)
	_, err = f.hosts.MergeHosts(ctx, target, source)
	requireTagsRefused(t, err, "the host would have 120, maximum is 100")
	assert.Equal(t, all[:60], storedHostTags(t, f.database, target))
	assert.Equal(t, all[60:], storedHostTags(t, f.database, source))
	after, err := f.hosts.GetHostIPHistory(ctx, source)
	require.NoError(t, err)
	assert.Equal(t, history, after)
	f.assertPair(target, source, "name")

	storeHostTags(t, f.database, source, []string{strings.Repeat("x", MaxHostTagLength+1)})
	_, err = f.hosts.MergeHosts(ctx, target, source)
	requireTagsRefused(t, err, "maximum length")

	// At the limit after folding case, trimming and removing overlap.
	storeHostTags(t, f.database, source, append([]string{" TAG000 ", " "}, all[40:100]...))
	_, err = f.hosts.MergeHosts(ctx, target, source)
	require.NoError(t, err)
	assert.Equal(t, all[:100], storedHostTags(t, f.database, target))
}
