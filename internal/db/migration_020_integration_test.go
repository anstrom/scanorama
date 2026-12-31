//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration020_CarriesOverOnlyOwnedNames(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)
	require.NoError(t, migratorBefore(t, database, "020_").Up(ctx))
	for _, query := range []string{
		`INSERT INTO hosts (ip_address, status, is_vip) VALUES
			('192.0.2.10', 'up', false), ('192.0.2.11', 'up', false), ('192.0.2.12', 'up', true),
			('192.0.2.13', 'up', false), ('192.0.2.14', 'up', false)`,
		`INSERT INTO host_mac_conflicts (host_id, reported_mac)
			SELECT id, '00:00:5e:00:53:42' FROM hosts WHERE ip_address IN ('192.0.2.11', '192.0.2.12')`,
		`INSERT INTO dns_cache (direction, lookup_key, resolved_value, resolved_at, ttl_seconds) VALUES
			('reverse', '192.0.2.10', 'kept.example', now() + interval '1 second', 3600),
			('reverse', '192.0.2.11', 'conflict.example', now() + interval '1 second', 3600),
			('reverse', '192.0.2.12', 'floating.example', now() + interval '1 second', 3600),
			('reverse', '192.0.2.13', 'earlier-holder.example', now() - interval '1 day', 3600),
			('reverse', '192.0.2.14', '', now() + interval '1 second', 3600)`,
	} {
		_, err := database.ExecContext(ctx, query)
		require.NoError(t, err)
	}

	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	var names []string
	require.NoError(t, database.SelectContext(ctx, &names,
		`SELECT unnest(names) FROM reverse_name_observations ORDER BY 1`))
	assert.Equal(t, []string{"floating.example", "kept.example"}, names)
}
