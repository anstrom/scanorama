//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration030_DropsUnusedGroupSettings(t *testing.T) {
	database := baselineDatabase(t)
	ctx := t.Context()
	require.NoError(t, migratorBefore(t, database, "030_").Up(ctx))
	f := &retentionFixture{t: t, ctx: ctx, db: database}
	host, group := f.host("192.0.2.30"), uuid.New()
	const schedule = `{"network_id": "n", "method": "arp", "detect_os": true, "retry_on_error": true,
		"max_retries": 3, "notify_on_fail": true, "notify_emails": ["admin@example.com"]}`
	f.exec(`INSERT INTO host_groups (id, name, color, filter_rule)
		VALUES ($1, 'servers', '#10b981', '{"field":"status","cmp":"is","value":"up"}')`, group)
	f.exec("INSERT INTO host_group_members (host_id, group_id) VALUES ($1, $2)", host, group)
	f.exec(`INSERT INTO alert_rules (host_id, group_id, tag, trigger, channel_url) VALUES
		($1, NULL, NULL, 'online', 'https://example.com/host'),
		(NULL, NULL, 'web', 'offline', 'https://example.com/tag'),
		(NULL, $2, NULL, 'both', 'https://example.com/group')`, host, group)
	f.exec(`INSERT INTO scheduled_jobs (name, type, cron_expression, config)
		VALUES ('old', 'discovery', '0 2 * * *', $1)`, schedule)

	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	require.NoError(t, NewMigrator(database.DB).Up(ctx), "a second start changes nothing")

	rules, err := NewAlertRepository(database).ListAlertRules(ctx)
	require.NoError(t, err)
	urls := make([]string, 0, len(rules))
	for _, rule := range rules {
		urls = append(urls, rule.ChannelURL)
	}
	assert.ElementsMatch(t, []string{"https://example.com/host", "https://example.com/tag"}, urls,
		"a rule that only names a group never sent anything")

	got, err := NewGroupRepository(database).GetGroup(ctx, group)
	require.NoError(t, err)
	assert.Equal(t, "servers", got.Name)
	assert.Equal(t, "#10b981", got.Color)
	assert.Equal(t, 1, got.MemberCount)

	var config string
	require.NoError(t, database.GetContext(ctx, &config, "SELECT config::text FROM scheduled_jobs WHERE name = 'old'"))
	assert.JSONEq(t, schedule, config)

	var columns int
	require.NoError(t, database.GetContext(ctx, &columns, `SELECT count(*) FROM information_schema.columns
		WHERE (table_name, column_name) IN (('alert_rules', 'group_id'), ('host_groups', 'filter_rule'))`))
	assert.Zero(t, columns)

	for name, target := range map[string]struct{ host, tag any }{
		"no target": {nil, nil}, "host and tag": {host, "web"},
	} {
		_, err := database.ExecContext(ctx, `INSERT INTO alert_rules (host_id, tag, trigger, channel_url)
			VALUES ($1, $2, 'online', 'https://example.com')`, target.host, target.tag)
		assert.ErrorContains(t, err, "alert_rules_single_target", name)
	}
}
