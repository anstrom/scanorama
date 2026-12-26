//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createTaggedHost creates a host at a fixed address and removes it when the
// test ends.
func createTaggedHost(t *testing.T, database *DB, ip string, tags ...string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	_, err := database.ExecContext(ctx, "DELETE FROM hosts WHERE ip_address = $1::inet", ip)
	require.NoError(t, err)
	host, err := NewHostRepository(database).CreateHost(ctx, CreateHostInput{
		IPAddress: ip, Status: HostStatusUp, Tags: tags,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", host.ID) })
	return host.ID
}

// storedHostTags reads the tags column itself, in stored order.
func storedHostTags(t *testing.T, database *DB, id uuid.UUID) []string {
	t.Helper()
	var tags pq.StringArray
	require.NoError(t, database.QueryRowContext(context.Background(),
		"SELECT tags FROM hosts WHERE id = $1", id).Scan(&tags))
	return tags
}

// Every write path stores host tags trimmed, in lowercase and once (#1954).
func TestHostTags_WritesFoldCase(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	const ip = "198.51.100.210"
	mixed := []string{" Web ", "web", "ÆØÅ", "WEB", " "}
	folded := []string{"web", "æøå"}

	tests := []struct {
		name  string
		start []string
		write func(id uuid.UUID) error
		want  []string
	}{
		{"create", mixed, func(uuid.UUID) error { return nil }, folded},
		{"update host", []string{"old"}, func(id uuid.UUID) error {
			_, err := repo.UpdateHost(ctx, id, UpdateHostInput{Tags: &mixed})
			return err
		}, folded},
		{"replace", []string{"old"}, func(id uuid.UUID) error {
			return repo.UpdateHostTags(ctx, id, mixed)
		}, folded},
		{"add", []string{"web", "old"}, func(id uuid.UUID) error {
			return repo.AddHostTags(ctx, id, mixed)
		}, []string{"old", "web", "æøå"}},
		{"remove", []string{"web", "old", "æøå"}, func(id uuid.UUID) error {
			return repo.RemoveHostTags(ctx, id, mixed)
		}, []string{"old"}},
		{"bulk set", []string{"old"}, func(id uuid.UUID) error {
			_, err := repo.BulkUpdateTags(ctx, []uuid.UUID{id}, mixed, "set")
			return err
		}, folded},
		{"bulk add", []string{"web", "old"}, func(id uuid.UUID) error {
			_, err := repo.BulkUpdateTags(ctx, []uuid.UUID{id}, mixed, "add")
			return err
		}, []string{"old", "web", "æøå"}},
		{"bulk remove", []string{"web", "old", "æøå"}, func(id uuid.UUID) error {
			_, err := repo.BulkUpdateTags(ctx, []uuid.UUID{id}, mixed, "remove")
			return err
		}, []string{"old"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := createTaggedHost(t, database, ip, tt.start...)
			require.NoError(t, tt.write(id))
			assert.ElementsMatch(t, tt.want, storedHostTags(t, database, id))
		})
	}
}

func TestHostTags_MergeFoldsCase(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	target := createTaggedHost(t, database, "198.51.100.212", "Web", "db", "É")
	source := createTaggedHost(t, database, "198.51.100.213", "\u00a0web\u00a0", "DB", "é", "Backup")

	_, err := repo.MergeHosts(ctx, target, source)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"backup", "db", "web", "é"}, storedHostTags(t, database, target))
}

func TestHostTags_FilterIgnoresCase(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	// A tag of its own, so hosts of other tests do not match.
	tag := "Cased-" + uuid.NewString()
	id := createTaggedHost(t, database, "198.51.100.214", tag)

	for _, value := range []string{tag, "CASED-" + tag[len("Cased-"):], " cased-" + tag[len("Cased-"):] + " "} {
		hosts, _, err := repo.ListHosts(ctx, &HostFilters{
			Expr: &FilterExpr{Field: "tags", Cmp: "contains", Value: value}}, 0, 10)
		require.NoError(t, err)
		require.Len(t, hosts, 1, "contains %q", value)
		assert.Equal(t, id, hosts[0].ID)

		hosts, _, err = repo.ListHosts(ctx, &HostFilters{Expr: &FilterExpr{Op: "AND", Conditions: []FilterExpr{
			{Field: "tags", Cmp: "is_not", Value: value},
			{Field: "tags", Cmp: "contains", Value: tag},
		}}}, 0, 10)
		require.NoError(t, err)
		assert.Empty(t, hosts, "is_not %q", value)
	}
}
