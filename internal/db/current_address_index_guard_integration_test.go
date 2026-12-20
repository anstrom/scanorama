//go:build integration

package db

import (
	"context"
	"fmt"
	"testing"

	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const currentAddressOwnershipMigration = "070_current_address_ownership.sql"

// TestCurrentAddressOwnershipMigration_RequiresCurrentAddressIndex replaces
// idx_hosts_current_ip_address with a near miss before 070 runs. Dropping
// unique_ip_address is only safe while that exact index guards current
// addresses, so 070 must refuse every variant and leave the old constraint in
// force (#1484). Each successor below collides only with a retired row, which
// none of the variants index together with the successor. Only the global
// constraint can reject that pair.
func TestCurrentAddressOwnershipMigration_RequiresCurrentAddressIndex(t *testing.T) {
	ctx := context.Background()
	database, migrator := newDiscoveryScratchDB(ctx, t, currentAddressOwnershipMigration)

	const (
		ix = "idx_hosts_current_ip_address"
		on = " ON hosts "
	)
	cases := []struct {
		name   string
		create string // empty: the index is missing
	}{
		{name: "missing"},
		{name: "nonunique", create: "CREATE INDEX " + ix + on + "(ip_address) WHERE retired_at IS NULL"},
		{name: "wrong key", create: "CREATE UNIQUE INDEX " + ix + on + "(mac_address) WHERE retired_at IS NULL"},
		{
			name:   "expression key",
			create: "CREATE UNIQUE INDEX " + ix + on + "(host(ip_address)) WHERE retired_at IS NULL",
		},
		{name: "multi key", create: "CREATE UNIQUE INDEX " + ix + on + "(ip_address, status) WHERE retired_at IS NULL"},
		{
			name:   "stronger predicate",
			create: "CREATE UNIQUE INDEX " + ix + on + "(ip_address) WHERE retired_at IS NULL AND status = 'up'",
		},
		{
			name:   "stronger predicate on other column",
			create: "CREATE UNIQUE INDEX " + ix + on + "(ip_address) WHERE retired_at IS NULL AND hostname IS NULL",
		},
		{
			name:   "inverted predicate",
			create: "CREATE UNIQUE INDEX " + ix + on + "(ip_address) WHERE retired_at IS NOT NULL",
		},
		{name: "other predicate", create: "CREATE UNIQUE INDEX " + ix + on + "(ip_address) WHERE status <> 'down'"},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := database.ExecContext(ctx, "DROP INDEX IF EXISTS "+ix)
			require.NoError(t, err)
			wantDef := ""
			if tc.create != "" {
				_, err = database.ExecContext(ctx, tc.create)
				require.NoError(t, err)
				wantDef = currentAddressIndexDef(ctx, t, database)
			}

			address := fmt.Sprintf("192.0.2.%d", 100+i)
			_, err = database.ExecContext(ctx, `INSERT INTO hosts (ip_address, status, retired_at)
				VALUES ($1, 'down', now())`, address)
			require.NoError(t, err)

			err = migrator.executeMigration(ctx, database.DB, currentAddressOwnershipMigration)
			require.NotNil(t, pq.As(err, pqerror.RaiseException), "expected 070 to reject the index, got %v", err)

			assertMigrationNotRecorded(ctx, t, database)
			assert.Equal(t, wantDef, currentAddressIndexDef(ctx, t, database),
				"a failed 070 must leave the index as it found it")
			var constraints int
			require.NoError(t, database.GetContext(ctx, &constraints, `SELECT count(*) FROM pg_constraint
				WHERE conrelid = 'hosts'::regclass AND conname = 'unique_ip_address' AND contype = 'u'`))
			assert.Equal(t, 1, constraints)

			_, err = database.ExecContext(ctx, "INSERT INTO hosts (ip_address) VALUES ($1)", address)
			assertIPConstraint(t, err, "unique_ip_address")
		})
	}
}

func currentAddressIndexDef(ctx context.Context, t *testing.T, database *DB) string {
	t.Helper()
	var defs []string
	require.NoError(t, database.SelectContext(ctx, &defs, `SELECT indexdef FROM pg_indexes
		WHERE schemaname = current_schema() AND indexname = 'idx_hosts_current_ip_address'`))
	if len(defs) == 0 {
		return ""
	}
	return defs[0]
}

func assertMigrationNotRecorded(ctx context.Context, t *testing.T, database *DB) {
	t.Helper()
	var recorded int
	require.NoError(t, database.GetContext(ctx, &recorded,
		"SELECT count(*) FROM schema_migrations WHERE name = '070_current_address_ownership'"))
	assert.Zero(t, recorded)
}
