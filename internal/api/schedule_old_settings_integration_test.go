//go:build integration

package api

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A schedule stored by an older version has settings that did nothing. It can
// still be read and edited, and an edit drops them.
func TestScheduleWithOldSettingsIsEditable(t *testing.T) {
	a := newIdentityAPI(t)
	network, id := uuid.New(), uuid.New()
	a.exec(t, `INSERT INTO networks (id, name, cidr, discovery_method) VALUES ($1, 'office', '192.0.2.0/24', 'tcp')`,
		network)
	a.exec(t, `INSERT INTO scheduled_jobs (id, name, type, cron_expression, config) VALUES ($1, 'old', 'discovery',
		'0 2 * * *', jsonb_build_object('network_id', $2::text, 'method', 'arp', 'detect_os', true,
			'retry_on_error', true, 'max_retries', 3, 'notify_on_fail', true,
			'notify_emails', jsonb_build_array('admin@example.com'),
			'options', jsonb_build_object('unused', 'value')))`, id, network)
	path := "/schedules/" + id.String()
	unused := []string{"detect_os", "retry_on_error", "max_retries", "notify_on_fail", "notify_emails", "options"}

	got := routeObject(t, a.serve(http.MethodGet, path, identityTestKey, nil))
	assert.Equal(t, "arp", got["method"])
	for _, field := range unused {
		assert.NotContains(t, got, field)
	}

	updated := routeObject(t, a.serve(http.MethodPut, path, identityTestKey, map[string]any{
		"name": "renamed", "cron_expr": "0 3 * * *", "type": "discovery", "network_id": network.String(),
		"method": "arp", "enabled": true,
	}))
	assert.Equal(t, "renamed", updated["name"])
	var keys []string
	require.NoError(t, a.database.SelectContext(t.Context(), &keys,
		`SELECT jsonb_object_keys(config) FROM scheduled_jobs WHERE id = $1`, id))
	assert.Contains(t, keys, "method")
	for _, field := range unused {
		assert.NotContains(t, keys, field)
	}
}
