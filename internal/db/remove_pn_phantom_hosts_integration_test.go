//go:build integration

package db

import (
	"context"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMigration044_RemovesPnPhantomHosts applies migrations 001-043 to a
// scratch database, seeds hosts, applies 044 through the migrator and checks
// that it removes only phantom rows left by -Pn scans (down, only filtered
// port results, nothing else ever answered, nothing attached) and recounts
// the networks.
func TestMigration044_RemovesPnPhantomHosts(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()

	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)

	const migration044 = "044_remove_pn_phantom_hosts.sql"
	migrator := newHistoryMigrator(database.DB)
	require.NoError(t, migrator.ensureMigrationsTable(ctx, database.DB))
	files, err := migrator.getMigrationFiles()
	require.NoError(t, err)
	for _, f := range files {
		if f >= migration044 {
			break
		}
		require.NoError(t, migrator.executeMigration(ctx, database.DB, f))
	}

	const cidr = "10.44.0.0/24"
	const cidr6 = "2001:db8:44::/64"
	networkID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr, discovery_method, is_active, scan_enabled)
		VALUES ($1, 'pn-phantom-hosts-test', $2, 'ping', true, true)`, networkID, cidr)
	require.NoError(t, err)
	network6ID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr, discovery_method, is_active, scan_enabled)
		VALUES ($1, 'pn-phantom-hosts-test-v6', $2, 'ping', true, true)`, network6ID, cidr6)
	require.NoError(t, err)

	jobID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO scan_jobs (id, network_id, status, started_at, completed_at)
		VALUES ($1, $2, 'completed', NOW(), NOW())`, jobID, networkID)
	require.NoError(t, err)

	var groupID, deviceID uuid.UUID
	require.NoError(t, database.GetContext(ctx, &groupID,
		`INSERT INTO host_groups (name) VALUES ('pn-phantom-hosts-test') RETURNING id`))
	require.NoError(t, database.GetContext(ctx, &deviceID,
		`INSERT INTO devices (name) VALUES ('pn-phantom-hosts-test') RETURNING id`))

	// Each case is a host at its own address with a filtered port result
	// (unless noPorts), plus optional SQL run with $1 = host id (and $2 =
	// job, group or device id).
	type seed struct {
		name    string
		status  string
		set     string // extra "col = value" assignments on the hosts row
		attach  string // statement attaching a row to the host
		arg     any
		noPorts bool // no port results at all
		v6      bool // seed at an IPv6 address in cidr6
	}
	const upDownEvents = `INSERT INTO host_status_events (host_id, from_status, to_status)
		VALUES ($1, 'down', 'up'), ($1, 'up', 'down')`
	deleted := []seed{
		{name: "phantom: filtered only", status: "down"},
		{name: "phantom: flipped up and down", status: "down",
			set: "previous_status = 'up'", attach: upDownEvents},
		{name: "phantom: unknown status", status: "unknown"},
		{name: "phantom: went gone then down", status: "down",
			attach: `INSERT INTO host_status_events (host_id, from_status, to_status)
				VALUES ($1, 'down', 'up'), ($1, 'up', 'gone'), ($1, 'gone', 'down')`},
		{name: "phantom: PTR hostname and DNS record", status: "down",
			set: "hostname = 'unused.example', hostname_source = 'ptr'",
			attach: `INSERT INTO host_dns_records (host_id, record_type, value)
				VALUES ($1, 'PTR', 'unused.example')`},
		{name: "phantom: IPv6", status: "down", v6: true},
		{name: "phantom: blank notes", status: "down", set: "notes = '  '"},
		{name: "phantom: inferred unknown device type", status: "down",
			set: "device_type = 'unknown', device_type_source = 'inferred'"},
	}
	kept := []seed{
		{name: "up, filtered only", status: "up"},
		{name: "IPv6 up", status: "up", v6: true},
		{name: "gone, filtered only", status: "gone"},
		{name: "down, no port results (042's domain)", status: "down", noPorts: true},
		{name: "closed port", status: "down",
			attach: `INSERT INTO port_scans (job_id, host_id, port, protocol, state)
				VALUES ($2, $1, 23, 'tcp', 'closed')`, arg: jobID},
		{name: "open port", status: "down",
			attach: `INSERT INTO port_scans (job_id, host_id, port, protocol, state)
				VALUES ($2, $1, 80, 'tcp', 'open')`, arg: jobID},
		{name: "timeout event", status: "down",
			attach: `INSERT INTO host_timeout_events (host_id, source) VALUES ($1, 'discovery')`},
		{name: "timeout count", status: "down", set: "timeout_count = 1"},
		{name: "unfiltered port (stored unknown)", status: "down",
			attach: `INSERT INTO port_scans (job_id, host_id, port, protocol, state)
				VALUES ($2, $1, 443, 'tcp', 'unknown')`, arg: jobID},
		{name: "discovered", status: "down", set: "discovery_method = 'ping', discovery_count = 1"},
		{name: "discovery count only", status: "down", set: "discovery_count = 1"},
		{name: "response time", status: "down", set: "response_time_ms = 3"},
		{name: "response time min", status: "down", set: "response_time_min_ms = 3"},
		{name: "response time max", status: "down", set: "response_time_max_ms = 3"},
		{name: "response time avg", status: "down", set: "response_time_avg_ms = 3"},
		{name: "MAC address", status: "down", set: "mac_address = '02:00:00:00:00:01'"},
		{name: "vendor", status: "down", set: "vendor = 'Acme'"},
		{name: "mDNS name", status: "down", set: "mdns_name = 'printer.local'"},
		{name: "OS data", status: "down", set: "os_family = 'linux'"},
		{name: "OS method only", status: "down", set: "os_method = 'nmap'"},
		{name: "OS name", status: "down", set: "os_name = 'Linux 5.x'"},
		{name: "OS version", status: "down", set: "os_version = '5.4'"},
		{name: "OS detected at", status: "down", set: "os_detected_at = NOW()"},
		{name: "OS details", status: "down", set: `os_details = '{"accuracy": 90}'`},
		{name: "OS confidence", status: "down", set: "os_confidence = 90"},
		{name: "banner", status: "down",
			attach: `INSERT INTO port_banners (host_id, port) VALUES ($1, 22)`},
		{name: "certificate", status: "down",
			attach: `INSERT INTO certificates (host_id, port) VALUES ($1, 443)`},
		{name: "SNMP data", status: "down",
			attach: `INSERT INTO host_snmp_data (host_id) VALUES ($1)`},
		{name: "device suggestion", status: "down",
			attach: `INSERT INTO device_suggestions (host_id, device_id, confidence_score)
				VALUES ($1, $2, 50)`, arg: deviceID},
		{name: "host history", status: "down",
			attach: `INSERT INTO host_history (host_id, job_id, event_type)
				VALUES ($1, $2, 'status_change')`, arg: jobID},
		{name: "alert rule", status: "down",
			attach: `INSERT INTO alert_rules (host_id, trigger, channel_url)
				VALUES ($1, 'online', 'https://hooks.example/alert')`},
		{name: "group member", status: "down",
			attach: `INSERT INTO host_group_members (host_id, group_id) VALUES ($1, $2)`, arg: groupID},
		{name: "tags", status: "down", set: "tags = ARRAY['lab']"},
		{name: "notes", status: "down", set: "notes = 'spare switch port'"},
		{name: "custom name", status: "down", set: "custom_name = 'spare'"},
		{name: "device link", status: "down", set: "device_id = '" + deviceID.String() + "'"},
		{name: "manual device type", status: "down",
			set: "device_type = 'unknown', device_type_source = 'manual'"},
		{name: "inferred device type", status: "down",
			set: "device_type = 'printer', device_type_source = 'inferred'"},
		{name: "ignore scanning", status: "down", set: "ignore_scanning = true"},
		{name: "hostname not from PTR", status: "down", set: "hostname = 'manual-test-host'"},
		{name: "hostname marked ptr but no matching PTR record (user-edited)", status: "down",
			set: "hostname = 'nas.lan', hostname_source = 'ptr'"},
	}

	insert := func(t *testing.T, i int, s seed) uuid.UUID {
		t.Helper()
		ip := "10.44.0." + strconv.Itoa(i+1)
		if s.v6 {
			ip = "2001:db8:44::" + strconv.Itoa(i+1)
		}
		var id uuid.UUID
		require.NoError(t, database.GetContext(ctx, &id,
			`INSERT INTO hosts (ip_address, status) VALUES ($1, $2) RETURNING id`, ip, s.status), s.name)
		if !s.noPorts {
			_, err := database.ExecContext(ctx, `
				INSERT INTO port_scans (job_id, host_id, port, protocol, state)
				VALUES ($1, $2, 22, 'tcp', 'filtered')`, jobID, id)
			require.NoError(t, err, s.name)
		}
		if s.set != "" {
			_, err := database.ExecContext(ctx, `UPDATE hosts SET `+s.set+` WHERE id = $1`, id)
			require.NoError(t, err, s.name)
		}
		if s.attach != "" {
			args := []any{id}
			if s.arg != nil {
				args = append(args, s.arg)
			}
			_, err := database.ExecContext(ctx, s.attach, args...)
			require.NoError(t, err, s.name)
		}
		return id
	}

	deletedIDs := make(map[string]uuid.UUID, len(deleted))
	keptIDs := make(map[string]uuid.UUID, len(kept))
	for i, s := range deleted {
		deletedIDs[s.name] = insert(t, i, s)
	}
	for i, s := range kept {
		keptIDs[s.name] = insert(t, len(deleted)+i, s)
	}

	// Drift the stored counts so the test sees the migration recount them.
	_, err = database.ExecContext(ctx,
		`UPDATE networks SET host_count = 0, active_host_count = 0`)
	require.NoError(t, err)

	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration044))

	exists := func(id uuid.UUID) bool {
		var ok bool
		require.NoError(t, database.GetContext(ctx, &ok, `SELECT EXISTS (SELECT 1 FROM hosts WHERE id = $1)`, id))
		return ok
	}
	for name, id := range deletedIDs {
		assert.False(t, exists(id), "%s: host should be removed", name)
	}
	for name, id := range keptIDs {
		assert.True(t, exists(id), "%s: host should be kept", name)
	}

	var portsLeft, dnsLeft int
	require.NoError(t, database.GetContext(ctx, &portsLeft,
		`SELECT COUNT(*) FROM port_scans WHERE host_id = $1`, deletedIDs["phantom: filtered only"]))
	assert.Zero(t, portsLeft, "filtered port results go with the host")
	require.NoError(t, database.GetContext(ctx, &dnsLeft,
		`SELECT COUNT(*) FROM host_dns_records WHERE host_id = $1`, deletedIDs["phantom: PTR hostname and DNS record"]))
	assert.Zero(t, dnsLeft, "DNS records go with the host")

	counts := func(id uuid.UUID) (total, active int) {
		require.NoError(t, database.QueryRowxContext(ctx,
			`SELECT host_count, active_host_count FROM networks WHERE id = $1`, id).Scan(&total, &active))
		return total, active
	}
	total, active := counts(networkID)
	assert.Equal(t, len(kept)-1, total, "IPv4 network host count is recounted")
	assert.Equal(t, 1, active, "only the up host is active")
	total, active = counts(network6ID)
	assert.Equal(t, 1, total, "IPv6 network keeps only its up host")
	assert.Equal(t, 1, active)

	var triggerEnabled string
	require.NoError(t, database.GetContext(ctx, &triggerEnabled, `
		SELECT tgenabled FROM pg_trigger
		WHERE tgrelid = 'hosts'::regclass AND tgname = 'trigger_update_network_counts_delete'`))
	assert.Equal(t, "O", triggerEnabled, "host count delete trigger is enabled again")
}
