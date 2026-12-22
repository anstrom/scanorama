//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMigration070_IdentityRankCertFirst moves cert to the front of the
// default rank order and leaves an edited order alone.
func TestMigration070_IdentityRankCertFirst(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	tests := map[string]struct{ before, want string }{
		"default order": {
			before: `["mdns","snmp","dns_zone","ptr","cert"]`,
			want:   `["cert", "mdns", "snmp", "dns_zone", "ptr"]`,
		},
		"edited order": {
			before: `["snmp","mdns","dns_zone","ptr","cert"]`,
			want:   `["snmp", "mdns", "dns_zone", "ptr", "cert"]`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
			if err != nil {
				t.Skipf("cannot set up scratch database: %v", err)
			}
			t.Cleanup(cleanup)

			const migration070 = "070_identity_rank_cert_first.sql"
			migrator := applyMigrationsBefore(ctx, t, database, migration070)
			_, err = database.ExecContext(ctx,
				`UPDATE settings SET value = $1::jsonb WHERE key = 'identity.rank_order'`, tc.before)
			require.NoError(t, err)

			require.NoError(t, migrator.executeMigration(ctx, database.DB, migration070))

			var got string
			require.NoError(t, database.QueryRowContext(ctx,
				`SELECT value::text FROM settings WHERE key = 'identity.rank_order'`).Scan(&got))
			assert.Equal(t, tc.want, got)
		})
	}
}
