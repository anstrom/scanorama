//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigration021_RecountsAfterUpgrade(t *testing.T) {
	database := baselineDatabase(t)
	ctx := t.Context()
	require.NoError(t, migratorBefore(t, database, "021_").Up(ctx))
	f := &retentionFixture{t: t, ctx: ctx, db: database}
	f.exec(`INSERT INTO networks (name, cidr) VALUES
		('parent', '192.0.2.0/24'), ('child', '192.0.2.0/25'), ('other', '198.51.100.0/24')`)
	f.exec(`INSERT INTO hosts (ip_address, status) VALUES
		('192.0.2.10', 'up'), ('192.0.2.140', 'gone'), ('198.51.100.10', 'up')`)
	checkNetworkCounts(t, f)
	f.exec(`UPDATE networks SET host_count = 7, active_host_count = 5 WHERE name = 'parent'`)

	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	checkNetworkCounts(t, f)

	f.exec(`UPDATE hosts
		SET ip_address = '198.51.100.20', status = 'up' WHERE ip_address = '192.0.2.140'`)
	checkNetworkCounts(t, f)
	f.exec(`UPDATE hosts SET status = 'gone'`)
	checkNetworkCounts(t, f)
	f.exec(`DELETE FROM hosts WHERE status = 'gone'`)
	checkNetworkCounts(t, f)
	f.exec(`INSERT INTO hosts (ip_address, status) VALUES ('192.0.2.20', 'up'), ('198.51.100.20', 'gone')`)
	checkNetworkCounts(t, f)
}
