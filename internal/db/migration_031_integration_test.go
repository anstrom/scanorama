//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration031_NormalizesScheduleDiscoveryMethod(t *testing.T) {
	database := baselineDatabase(t)
	ctx := t.Context()
	require.NoError(t, migratorBefore(t, database, "031_").Up(ctx))
	f := &retentionFixture{t: t, ctx: ctx, db: database}

	_, err := database.ExecContext(ctx, `INSERT INTO networks (name, cidr, discovery_method)
		VALUES ('example', '192.0.2.0/24', 'tcp_connect')`)
	require.ErrorContains(t, err, "networks_discovery_method_check")
	_, err = database.ExecContext(ctx, `INSERT INTO discovery_jobs (network, method)
		VALUES ('192.0.2.0/24', 'tcp_connect')`)
	require.ErrorContains(t, err, "discovery_jobs_method_check")

	const oldConfig = `{"method":"tcp_connect","network":"192.0.2.0/24","tags":["example"]}`
	const currentConfig = `{"method":"arp","network":"192.0.2.0/24"}`
	const defaultConfig = `{"network":"192.0.2.0/24"}`
	f.exec(`INSERT INTO scheduled_jobs (name, type, cron_expression, config) VALUES
		('old', 'discovery', '0 2 * * *', $1),
		('current', 'discovery', '0 2 * * *', $2),
		('default', 'discovery', '0 2 * * *', $3),
		('scan', 'scan', '0 2 * * *', $1)`, oldConfig, currentConfig, defaultConfig)

	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	for name, want := range map[string]string{
		"old":     `{"method":"tcp","network":"192.0.2.0/24","tags":["example"]}`,
		"current": currentConfig,
		"default": defaultConfig,
		"scan":    oldConfig,
	} {
		var config string
		require.NoError(t, database.GetContext(ctx, &config,
			"SELECT config::text FROM scheduled_jobs WHERE name = $1", name))
		assert.JSONEq(t, want, config, name)
	}
}
