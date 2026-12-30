//go:build integration

package db

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const schemaCleanupMigration = "015_schema_cleanup.sql"

func preSchemaCleanupMigration(t *testing.T, database *DB) {
	t.Helper()
	migrator := NewMigrator(database.DB)
	files := make(fstest.MapFS)
	names, err := fs.Glob(migrator.files, "*.sql")
	require.NoError(t, err)
	for _, name := range names {
		if name >= schemaCleanupMigration {
			continue
		}
		data, err := fs.ReadFile(migrator.files, name)
		require.NoError(t, err)
		files[name] = &fstest.MapFile{Data: data}
	}
	migrator.files = files
	require.NoError(t, migrator.Up(t.Context()))
}

func requireCheckViolation(t *testing.T, err error, constraint string) {
	t.Helper()
	require.Error(t, err)
	var pqErr *pq.Error
	require.True(t, errors.As(err, &pqErr), "expected *pq.Error, got %T: %v", err, err)
	assert.Equal(t, "23514", string(pqErr.Code), "expected check_violation for %s", constraint)
	assert.Equal(t, constraint, pqErr.Constraint)
}

func TestSchemaCleanupUpgrade(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)
	preSchemaCleanupMigration(t, database)

	// Seed pre-015 legacy rows: NULLs in newly NOT NULL columns, legacy
	// tcp_connect spelling, empty strings, and rows in soon-to-be-dropped tables.
	netID := uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr, host_count, active_host_count)
		VALUES ($1, 'legacy-net', '198.51.100.0/24'::cidr, NULL, NULL)`, netID)
	require.NoError(t, err)

	hostLegacyID := uuid.New()
	hostEmptyMethodID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, status, ignore_scanning, discovery_method)
		VALUES
			($1, '198.51.100.10'::inet, NULL, NULL, 'tcp_connect'),
			($2, '198.51.100.11'::inet, 'up', false, '')`,
		hostLegacyID, hostEmptyMethodID)
	require.NoError(t, err)

	discID := uuid.New()
	startedAt := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	_, err = database.ExecContext(ctx, `
		INSERT INTO discovery_jobs (id, network, method, status, created_at, started_at)
		VALUES ($1, '198.51.100.0/24'::cidr, 'tcp_connect', NULL, NULL, $2)`,
		discID, startedAt)
	require.NoError(t, err)

	unspecifiedID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO discovery_jobs (id, network, method, status)
		VALUES ($1, '192.0.2.0/24', '', 'failed')`, unspecifiedID)
	require.NoError(t, err)

	scanPendingID := uuid.New()
	scanCompletedID := uuid.New()
	scanFailedID := uuid.New()
	completedAt := startedAt.Add(5 * time.Minute)
	_, err = database.ExecContext(ctx, `
		INSERT INTO scan_jobs (id, status, created_at, started_at, completed_at, source, smart_stage)
		VALUES
			($1, NULL, NULL, NULL, NULL, '', ''),
			($2, NULL, NULL, $4, $5, '', ''),
			($3, NULL, NULL, $4, NULL, '', '')`,
		scanPendingID, scanCompletedID, scanFailedID, startedAt, completedAt)
	require.NoError(t, err)

	schedID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO scheduled_jobs (id, name, type, cron_expression, config, enabled)
		VALUES ($1, 'legacy-sched', 'scan', '0 3 * * *', '{}'::jsonb, NULL)`, schedID)
	require.NoError(t, err)

	portScanID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO port_scans (id, job_id, host_id, port, protocol, state)
		VALUES ($1, $2, $3, 443, 'tcp', 'open')`,
		portScanID, scanPendingID, hostLegacyID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx,
		`INSERT INTO host_history (host_id, job_id, event_type) VALUES ($1, $2, 'discovered')`,
		hostLegacyID, scanPendingID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx,
		`INSERT INTO services (port_scan_id, service_type) VALUES ($1, 'https')`, portScanID)
	require.NoError(t, err)

	// Insert the network last so host writes cannot repair its missing count.
	_, err = database.ExecContext(ctx, `
		INSERT INTO hosts (ip_address, status, ip_vacated) VALUES
			('203.0.113.1', 'up', false), ('203.0.113.2', 'down', false),
			('203.0.113.3', 'up', true);
		INSERT INTO networks (name, cidr, host_count, active_host_count)
		VALUES ('partial', '203.0.113.0/24', NULL, 1)`)
	require.NoError(t, err)

	// Apply migration 015 and check idempotency.
	migrator := NewMigrator(database.DB)
	require.NoError(t, migrator.Up(ctx))
	require.NoError(t, migrator.Up(ctx))
	require.NoError(t, migrator.Status(ctx))

	// Verify backfills on existing rows.
	var (
		hostStatus      string
		ignoreScanning  bool
		discoveryMethod *string
	)
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT status, ignore_scanning, discovery_method FROM hosts WHERE id = $1`,
		hostLegacyID).Scan(&hostStatus, &ignoreScanning, &discoveryMethod))
	assert.Equal(t, HostStatusUnknown, hostStatus)
	assert.False(t, ignoreScanning)
	require.NotNil(t, discoveryMethod)
	assert.Equal(t, DiscoveryMethodTCP, *discoveryMethod)

	var emptyMethod *string
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT discovery_method FROM hosts WHERE id = $1`, hostEmptyMethodID).Scan(&emptyMethod))
	assert.Nil(t, emptyMethod)

	var statusEventCount int
	require.NoError(t, database.GetContext(ctx, &statusEventCount,
		`SELECT count(*) FROM host_status_events WHERE host_id = $1`, hostLegacyID))
	assert.Zero(t, statusEventCount, "backfilling NULL host status must not emit a status event")

	var discStatus, discMethod string
	var discCreatedAt time.Time
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT status, method, created_at FROM discovery_jobs WHERE id = $1`,
		discID).Scan(&discStatus, &discMethod, &discCreatedAt))
	assert.Equal(t, DiscoveryJobStatusPending, discStatus)
	assert.Equal(t, DiscoveryMethodTCP, discMethod)
	assert.True(t, discCreatedAt.Equal(startedAt))
	require.NoError(t, database.GetContext(ctx, &discMethod,
		`SELECT method FROM discovery_jobs WHERE id = $1`, unspecifiedID))
	assert.Empty(t, discMethod, "an unspecified historical probe must stay unspecified")

	for id, wantStatus := range map[uuid.UUID]string{
		scanPendingID:   ScanJobStatusPending,
		scanCompletedID: ScanJobStatusCompleted,
		scanFailedID:    ScanJobStatusFailed,
	} {
		var status string
		var createdAt time.Time
		var source, stage *string
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT status, created_at, source, smart_stage FROM scan_jobs WHERE id = $1`,
			id).Scan(&status, &createdAt, &source, &stage))
		assert.Equal(t, wantStatus, status)
		assert.False(t, createdAt.IsZero())
		assert.Nil(t, source)
		assert.Nil(t, stage)
	}

	var schedEnabled bool
	require.NoError(t, database.GetContext(ctx, &schedEnabled,
		`SELECT enabled FROM scheduled_jobs WHERE id = $1`, schedID))
	assert.False(t, schedEnabled)

	var hostCount, activeCount int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT host_count, active_host_count FROM networks WHERE id = $1`,
		netID).Scan(&hostCount, &activeCount))
	assert.Equal(t, 2, hostCount)
	assert.Equal(t, 1, activeCount)

	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT host_count, active_host_count FROM networks WHERE name = 'partial'`).Scan(&hostCount, &activeCount))
	assert.Equal(t, 2, hostCount)
	assert.Equal(t, 1, activeCount)

	var portIndex bool
	require.NoError(t, database.GetContext(ctx, &portIndex, `SELECT to_regclass('idx_port_scans_port') IS NOT NULL`))
	assert.True(t, portIndex)

	// Verify dropped tables, views, functions, and indexes.
	for _, rel := range []string{
		"services", "api_key_roles", "roles", "host_history",
		"scan_performance_stats", "scan_type_usage_stats",
		"idx_api_keys_last_used", "idx_api_keys_active_valid", "idx_api_keys_key_hash", "idx_api_keys_active",
		"idx_port_scans_job_id", "idx_port_scans_job_host", "idx_port_scans_service_name",
		"idx_port_scans_service_detection", "idx_port_scans_state", "idx_port_scans_scanned_at",
		"idx_port_scans_latest_state",
		"idx_hosts_discovery_method", "idx_hosts_discovery_status", "idx_hosts_os_family",
		"idx_hosts_os_family_status", "idx_hosts_ignore_scanning", "idx_hosts_status_last_seen",
		"idx_hosts_gone", "idx_hosts_last_seen",
		"idx_networks_active", "idx_networks_scan_enabled", "idx_networks_discovery_method",
		"idx_networks_last_discovery", "idx_networks_last_scan",
		"idx_scan_jobs_status", "idx_dns_cache_lookup", "idx_dns_cache_resolved_at",
		"idx_certificates_host", "idx_port_banners_host",
		"idx_scheduled_jobs_next_run_enabled", "idx_scheduled_jobs_enabled",
		"idx_scan_profiles_udp_type",
	} {
		var present bool
		require.NoError(t, database.GetContext(ctx, &present, `SELECT to_regclass($1) IS NOT NULL`, rel))
		assert.False(t, present, "expected %s to be dropped", rel)
	}

	for _, fn := range []string{
		"generate_host_ips(cidr, integer)",
		"generate_host_ips_with_exclusions(cidr, uuid, integer)",
		"get_network_info(cidr)",
		"is_ip_excluded(inet, uuid)",
		"cleanup_expired_api_keys()",
		"get_recommended_udp_ports(text)",
		"is_valid_scan_type(text)",
		"update_modified_by()",
		"update_api_keys_updated_at()",
		"update_network_exclusions_updated_at()",
		"update_networks_updated_at()",
	} {
		var present bool
		require.NoError(t, database.GetContext(ctx, &present, `SELECT to_regprocedure($1) IS NOT NULL`, fn))
		assert.False(t, present, "expected function %s to be dropped", fn)
	}

	// Verify added FK indexes exist.
	for _, idx := range []string{
		"idx_scan_jobs_network_id",
		"idx_host_dismissed_duplicates_host_high",
		"idx_ui_sessions_api_key_id",
	} {
		var present bool
		require.NoError(t, database.GetContext(ctx, &present, `SELECT to_regclass($1) IS NOT NULL`, idx))
		assert.True(t, present, "expected index %s to exist", idx)
	}

	// Verify no column default still uses uuid_generate_v4().
	var legacyDefaults int
	require.NoError(t, database.GetContext(ctx, &legacyDefaults, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'public' AND column_default LIKE '%uuid_generate_v4%'`))
	assert.Zero(t, legacyDefaults)

	// Verify consolidated updated_at triggers still fire.
	var updatedBefore time.Time
	require.NoError(t, database.GetContext(ctx, &updatedBefore,
		`SELECT updated_at FROM networks WHERE id = $1`, netID))
	time.Sleep(10 * time.Millisecond)
	_, err = database.ExecContext(ctx,
		`UPDATE networks SET description = 'touched' WHERE id = $1`, netID)
	require.NoError(t, err)
	var updatedAt time.Time
	require.NoError(t, database.GetContext(ctx, &updatedAt,
		`SELECT updated_at FROM networks WHERE id = $1`, netID))
	assert.True(t, updatedAt.After(updatedBefore), "trigger_networks_updated_at should advance updated_at")

	// When connected as superuser, both unused extensions should be dropped.
	var isSuper bool
	require.NoError(t, database.GetContext(ctx, &isSuper,
		`SELECT rolsuper FROM pg_roles WHERE rolname = current_user`))
	if isSuper {
		var extCount int
		require.NoError(t, database.GetContext(ctx, &extCount,
			`SELECT count(*) FROM pg_extension WHERE extname IN ('btree_gist', 'uuid-ossp')`))
		assert.Zero(t, extCount)
	}
}

func TestSchemaCleanupNonSuperuserOwner(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	cfg := *testDBConfig()

	// CI's test user is no superuser, so CI names one here.
	cfg.Username = dbEnvOrDefault("TEST_DB_SUPERUSER", cfg.Username)
	cfg.Password = dbEnvOrDefault("TEST_DB_SUPERUSER_PASSWORD", cfg.Password)
	adminCfg := cfg
	adminCfg.Database = "postgres"
	adminDB, err := Connect(ctx, &adminCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = adminDB.Close() })

	var isSuper bool
	require.NoError(t, adminDB.GetContext(ctx, &isSuper,
		`SELECT rolsuper FROM pg_roles WHERE rolname = current_user`))
	if !isSuper {
		t.Skip("requires a superuser: set TEST_DB_SUPERUSER and TEST_DB_SUPERUSER_PASSWORD")
	}

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	roleName := "scanorama_owner_" + suffix
	rolePass := "pass_" + suffix
	dbName := "scanorama_nonsuper_" + suffix

	_, err = adminDB.ExecContext(ctx, fmt.Sprintf(
		"CREATE ROLE %s LOGIN PASSWORD %s NOSUPERUSER NOCREATEDB NOCREATEROLE",
		pq.QuoteIdentifier(roleName), pq.QuoteLiteral(rolePass)))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(
			"DROP ROLE IF EXISTS %s", pq.QuoteIdentifier(roleName)))
	})

	_, err = adminDB.ExecContext(ctx, fmt.Sprintf(
		"CREATE DATABASE %s OWNER %s",
		pq.QuoteIdentifier(dbName), pq.QuoteIdentifier(roleName)))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(),
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()",
			dbName)
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(
			"DROP DATABASE IF EXISTS %s", pq.QuoteIdentifier(dbName)))
	})

	// Install extensions as superuser into the new DB so the non-superuser
	// database owner cannot DROP EXTENSION (matching staging/production).
	superDBCfg := cfg
	superDBCfg.Database = dbName
	superDB, err := Connect(ctx, &superDBCfg)
	require.NoError(t, err)
	_, err = superDB.ExecContext(ctx, `
		CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA public;
		CREATE EXTENSION IF NOT EXISTS "uuid-ossp" WITH SCHEMA public;`)
	require.NoError(t, err)
	require.NoError(t, superDB.Close())

	ownerCfg := cfg
	ownerCfg.Database = dbName
	ownerCfg.Username = roleName
	ownerCfg.Password = rolePass
	ownerDB, err := Connect(ctx, &ownerCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ownerDB.Close() })

	preSchemaCleanupMigration(t, ownerDB)
	_, err = ownerDB.ExecContext(ctx,
		`INSERT INTO hosts (ip_address, status) VALUES ('198.51.100.20'::inet, NULL)`)
	require.NoError(t, err)

	// Migration 015 must succeed even though DROP EXTENSION raises insufficient_privilege.
	require.NoError(t, NewMigrator(ownerDB.DB).Up(ctx))

	var status string
	require.NoError(t, ownerDB.GetContext(ctx, &status,
		`SELECT status FROM hosts WHERE ip_address = '198.51.100.20'::inet`))
	assert.Equal(t, HostStatusUnknown, status)

	// Even with btree_gist still installed, the repaired GiST indexes must bind pg_catalog.inet_ops.
	assertInetOpsIndexes(t, ownerDB)
}

func assertInetOpsIndexes(t *testing.T, database *DB) {
	t.Helper()
	for _, idxName := range []string{
		"idx_hosts_ip_address",
		"idx_networks_cidr",
		"idx_network_exclusions_cidr",
	} {
		var nsName, opcName string
		require.NoError(t, database.QueryRowContext(t.Context(), `
			SELECT n.nspname, oc.opcname
			FROM pg_class c
			JOIN pg_index i ON i.indexrelid = c.oid
			JOIN pg_opclass oc ON oc.oid = i.indclass[0]
			JOIN pg_namespace n ON n.oid = oc.opcnamespace
			WHERE c.relname = $1`, idxName).Scan(&nsName, &opcName))
		assert.Equal(t, "pg_catalog", nsName, idxName)
		assert.Equal(t, "inet_ops", opcName, idxName)
	}
}

func explainPlan(t *testing.T, database *DB, query string) string {
	t.Helper()
	rows, err := database.QueryContext(t.Context(), "EXPLAIN (FORMAT TEXT) "+query)
	require.NoError(t, err)
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		lines = append(lines, line)
	}
	require.NoError(t, rows.Err())
	return strings.Join(lines, "\n")
}

func TestSchemaCleanupRangeLookupIndexes(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	assertInetOpsIndexes(t, database)

	// Seed enough documentation-range rows (198.18.0.0/15) so the planner
	// picks the repaired GiST inet_ops indexes naturally without forcing flags.
	_, err := database.ExecContext(ctx, `
		INSERT INTO networks (name, cidr)
		SELECT 'bench-net-' || g, ('198.18.' || g || '.0/24')::cidr
		FROM generate_series(0, 254) AS g;

		INSERT INTO network_exclusions (excluded_cidr, reason)
		SELECT ('198.19.' || (g / 4) || '.' || ((g % 4) * 64) || '/26')::cidr, 'doc-fixture'
		FROM generate_series(0, 1019) AS g;

		INSERT INTO hosts (ip_address, status)
		SELECT ('198.18.' || (g / 20) || '.' || ((g % 20) + 1))::inet, 'up'
		FROM generate_series(0, 999) AS g;

		ANALYZE hosts, networks, network_exclusions;`)
	require.NoError(t, err)

	cases := []struct {
		name      string
		query     string
		wantIndex string
	}{
		{
			name:      "hosts in subnet",
			query:     `SELECT id FROM hosts WHERE ip_address <<= '198.18.5.0/24'::cidr`,
			wantIndex: "idx_hosts_ip_address",
		},
		{
			name:      "networks containing ip",
			query:     `SELECT id FROM networks WHERE '198.18.5.10'::inet <<= cidr`,
			wantIndex: "idx_networks_cidr",
		},
		{
			name:      "network exclusions containing ip",
			query:     `SELECT id FROM network_exclusions WHERE '198.19.5.10'::inet <<= excluded_cidr`,
			wantIndex: "idx_network_exclusions_cidr",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := explainPlan(t, database, tc.query)
			assert.Contains(t, plan, tc.wantIndex, "plan did not use %s:\n%s", tc.wantIndex, plan)
		})
	}
}

func TestHostCountTriggerGuard(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	netA := uuid.New()
	netB := uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr) VALUES
			($1, 'guard-net-a', '198.51.100.0/24'::cidr),
			($2, 'guard-net-b', '203.0.113.0/24'::cidr)`, netA, netB)
	require.NoError(t, err)

	hostID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
		VALUES ($1, '198.51.100.5'::inet, $2, $3, NOW(), NOW())`,
		hostID, HostStatusUp, DiscoveryMethodTCP)
	require.NoError(t, err)

	readNet := func(t *testing.T, id uuid.UUID) (total, active int, xmin string) {
		t.Helper()
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT host_count, active_host_count, xmin::text FROM networks WHERE id = $1`, id,
		).Scan(&total, &active, &xmin))
		return total, active, xmin
	}

	t.Run("unchanged update skips recount", func(t *testing.T) {
		_, _, beforeXmin := readNet(t, netA)
		_, err := database.ExecContext(ctx, `
			UPDATE hosts
			SET last_seen = NOW(), status = status, ip_address = ip_address, ip_vacated = ip_vacated
			WHERE id = $1`, hostID)
		require.NoError(t, err)

		total, active, afterXmin := readNet(t, netA)
		assert.Equal(t, 1, total)
		assert.Equal(t, 1, active)
		assert.Equal(t, beforeXmin, afterXmin, "unchanged host update must not fire network recount")
	})

	t.Run("status change recounts", func(t *testing.T) {
		_, _, beforeXmin := readNet(t, netA)
		_, err := database.ExecContext(ctx,
			`UPDATE hosts SET status = $1 WHERE id = $2`, HostStatusDown, hostID)
		require.NoError(t, err)

		total, active, afterXmin := readNet(t, netA)
		assert.Equal(t, 1, total)
		assert.Equal(t, 0, active)
		assert.NotEqual(t, beforeXmin, afterXmin)
	})

	t.Run("ip_vacated change recounts", func(t *testing.T) {
		_, err := database.ExecContext(ctx,
			`UPDATE hosts SET status = $1 WHERE id = $2`, HostStatusUp, hostID)
		require.NoError(t, err)
		_, _, beforeXmin := readNet(t, netA)

		_, err = database.ExecContext(ctx,
			`UPDATE hosts SET ip_vacated = true WHERE id = $1`, hostID)
		require.NoError(t, err)

		total, active, afterXmin := readNet(t, netA)
		assert.Equal(t, 0, total)
		assert.Equal(t, 0, active)
		assert.NotEqual(t, beforeXmin, afterXmin)

		beforeXmin = afterXmin
		_, err = database.ExecContext(ctx,
			`UPDATE hosts SET ip_vacated = false WHERE id = $1`, hostID)
		require.NoError(t, err)

		total, active, afterXmin = readNet(t, netA)
		assert.Equal(t, 1, total)
		assert.Equal(t, 1, active)
		assert.NotEqual(t, beforeXmin, afterXmin)
	})

	t.Run("ip_address change recounts both networks", func(t *testing.T) {
		_, _, beforeA := readNet(t, netA)
		_, _, beforeB := readNet(t, netB)
		_, err := database.ExecContext(ctx,
			`UPDATE hosts SET ip_address = '203.0.113.5'::inet WHERE id = $1`, hostID)
		require.NoError(t, err)

		totalA, activeA, afterA := readNet(t, netA)
		assert.Equal(t, 0, totalA)
		assert.Equal(t, 0, activeA)
		assert.NotEqual(t, beforeA, afterA)

		totalB, activeB, afterB := readNet(t, netB)
		assert.Equal(t, 1, totalB)
		assert.Equal(t, 1, activeB)
		assert.NotEqual(t, beforeB, afterB)
	})
}

func TestSchemaCleanupConstraintsMatchGoConstants(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database := baselineDatabase(t)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	hostID := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '192.0.2.10'::inet, $2)`,
		hostID, HostStatusUp)
	require.NoError(t, err)

	t.Run("hosts discovery_method", func(t *testing.T) {
		for _, method := range DiscoveryMethods {
			_, err := database.ExecContext(ctx,
				`UPDATE hosts SET discovery_method = $1 WHERE id = $2`, method, hostID)
			require.NoError(t, err, "method=%s", method)
		}
		_, err := database.ExecContext(ctx,
			`UPDATE hosts SET discovery_method = NULL WHERE id = $1`, hostID)
		require.NoError(t, err)

		_, err = database.ExecContext(ctx,
			`UPDATE hosts SET discovery_method = 'tcp_connect' WHERE id = $1`, hostID)
		requireCheckViolation(t, err, "hosts_discovery_method_check")
	})

	t.Run("discovery_jobs method", func(t *testing.T) {
		for _, method := range DiscoveryMethods {
			_, err := database.ExecContext(ctx,
				`INSERT INTO discovery_jobs (network, method) VALUES ('192.0.2.0/24'::cidr, $1)`, method)
			require.NoError(t, err, "method=%s", method)
		}
		_, err := database.ExecContext(ctx,
			`INSERT INTO discovery_jobs (network, method) VALUES ('192.0.2.0/24'::cidr, 'tcp_connect')`)
		requireCheckViolation(t, err, "discovery_jobs_method_check")
	})

	t.Run("scan_jobs source and smart_stage", func(t *testing.T) {
		for _, src := range []string{ScanSourceAPI, ScanSourceAuto, ScanSourceScheduled, ScanSourceRemote} {
			_, err := database.ExecContext(ctx,
				`INSERT INTO scan_jobs (source) VALUES ($1)`, src)
			require.NoError(t, err, "source=%s", src)
		}
		_, err := database.ExecContext(ctx, `INSERT INTO scan_jobs (source) VALUES ('cli')`)
		requireCheckViolation(t, err, "scan_jobs_source_check")

		stages := []string{
			StageOS, StageIdentity, StagePorts, StageServices,
			StageIdentify, StageRefresh, StageFullTCP, StageSample,
		}
		for _, stage := range stages {
			_, err := database.ExecContext(ctx,
				`INSERT INTO scan_jobs (smart_stage) VALUES ($1)`, stage)
			require.NoError(t, err, "smart_stage=%s", stage)
		}
		_, err = database.ExecContext(ctx,
			`INSERT INTO scan_jobs (smart_stage) VALUES ($1)`, StageSkip)
		requireCheckViolation(t, err, "scan_jobs_smart_stage_check")
	})

	t.Run("address_ports and retained_port_states", func(t *testing.T) {
		protocols := []string{ProtocolTCP, ProtocolUDP}
		states := []string{PortStateOpen, PortStateClosed, PortStateFiltered, PortStateUnknown}
		portNum := 1
		for _, proto := range protocols {
			for _, state := range states {
				_, err := database.ExecContext(ctx, `
					INSERT INTO address_ports (ip_address, port, transport, period, state, observed_at, report_id)
					VALUES ('192.0.2.10'::inet, $1, $2, 1, $3, NOW(), $4)`,
					portNum, proto, state, uuid.New())
				require.NoError(t, err, "address_ports proto=%s state=%s", proto, state)

				_, err = database.ExecContext(ctx, `
					INSERT INTO retained_port_states (host_id, port, protocol, id, state)
					VALUES ($1, $2, $3, $4, $5)`,
					hostID, portNum, proto, uuid.New(), state)
				require.NoError(t, err, "retained_port_states proto=%s state=%s", proto, state)
				portNum++
			}
		}

		_, err := database.ExecContext(ctx, `
			INSERT INTO address_ports (ip_address, port, transport, period, state, observed_at, report_id)
			VALUES ('192.0.2.10'::inet, 0, 'tcp', 1, 'open', NOW(), $1)`, uuid.New())
		requireCheckViolation(t, err, "address_ports_port_check")

		_, err = database.ExecContext(ctx, `
			INSERT INTO address_ports (ip_address, port, transport, period, state, observed_at, report_id)
			VALUES ('192.0.2.10'::inet, 80, 'sctp', 1, 'open', NOW(), $1)`, uuid.New())
		requireCheckViolation(t, err, "address_ports_transport_check")

		_, err = database.ExecContext(ctx, `
			INSERT INTO address_ports (ip_address, port, transport, period, state, observed_at, report_id)
			VALUES ('192.0.2.10'::inet, 80, 'tcp', 1, 'open|filtered', NOW(), $1)`, uuid.New())
		requireCheckViolation(t, err, "address_ports_state_check")

		_, err = database.ExecContext(ctx, `
			INSERT INTO retained_port_states (host_id, port, protocol, id, state)
			VALUES ($1, 70000, 'tcp', $2, 'open')`, hostID, uuid.New())
		requireCheckViolation(t, err, "retained_port_states_port_check")

		_, err = database.ExecContext(ctx, `
			INSERT INTO retained_port_states (host_id, port, protocol, id, state)
			VALUES ($1, 80, 'icmp', $2, 'open')`, hostID, uuid.New())
		requireCheckViolation(t, err, "retained_port_states_protocol_check")

		_, err = database.ExecContext(ctx, `
			INSERT INTO retained_port_states (host_id, port, protocol, id, state)
			VALUES ($1, 80, 'tcp', $2, 'unfiltered')`, hostID, uuid.New())
		requireCheckViolation(t, err, "retained_port_states_state_check")
	})

	t.Run("host_status_events statuses", func(t *testing.T) {
		for _, status := range HostStatuses {
			_, err := database.ExecContext(ctx, `
				INSERT INTO host_status_events (host_id, from_status, to_status)
				VALUES ($1, $2, $2)`, hostID, status)
			require.NoError(t, err, "status=%s", status)
		}
		_, err := database.ExecContext(ctx, `
			INSERT INTO host_status_events (host_id, from_status, to_status)
			VALUES ($1, 'stale', 'up')`, hostID)
		requireCheckViolation(t, err, "host_status_events_from_status_check")

		_, err = database.ExecContext(ctx, `
			INSERT INTO host_status_events (host_id, from_status, to_status)
			VALUES ($1, 'up', 'stale')`, hostID)
		requireCheckViolation(t, err, "host_status_events_to_status_check")
	})

	t.Run("alert_rules channel_type", func(t *testing.T) {
		_, err := database.ExecContext(ctx, `
			INSERT INTO alert_rules (host_id, trigger, channel_type, channel_url)
			VALUES ($1, $2, $3, 'https://alerts.example.test/hook')`,
			hostID, AlertTriggerOffline, AlertChannelTypeWebhook)
		require.NoError(t, err)

		_, err = database.ExecContext(ctx, `
			INSERT INTO alert_rules (host_id, trigger, channel_type, channel_url)
			VALUES ($1, $2, 'email', 'https://alerts.example.test/hook')`,
			hostID, AlertTriggerOffline)
		requireCheckViolation(t, err, "alert_rules_channel_type_check")
	})
}
