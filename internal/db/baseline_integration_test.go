//go:build integration

package db

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

var writeBaseline = flag.Bool("write-baseline", false, "regenerate the draft with scripts/generate-baseline.sh")

const baselinePath = "migrations/001_baseline.sql"

// pg_dump emits functions before the tables they reference. Limit restore
// settings to the enclosing migration transaction.
const restoreSettings = "SET LOCAL check_function_bodies = false;\nSET LOCAL standard_conforming_strings = on;\n\n"

// Executed only in a newly created database, after replay. RESTRICT makes
// an unexpected dependency a generation error. Extend after #2166.
// Recheck active_hosts (GetActiveHosts), network_summary (CIDR test) and
// host_summary (refresh_summary_views) at the freeze.
const retiredObjects = `
	ALTER TABLE public.hosts DROP COLUMN device_id;
	DROP TABLE public.device_known_names, public.device_known_macs, public.device_suggestions, public.devices;
`

func baselineDatabase(t *testing.T) *DB {
	t.Helper()
	db, cleanup, err := setupCleanMigrationDatabase(t.Context(), testDBConfig(), t)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	return db
}

func replayHistory(t *testing.T) *DB {
	t.Helper()
	db := baselineDatabase(t)
	require.NoError(t, newHistoryMigrator(db.DB).Up(t.Context()))
	return db
}

// Use pg_dump for dependencies and ordering. No data ever enters a schema
// dump. Only refusal tests request the full dump, including the ledger.
func databaseDump(t *testing.T, db *DB, schemaOnly bool) string {
	t.Helper()
	var name string
	require.NoError(t, db.GetContext(t.Context(), &name, "SELECT current_database()"))
	cfg := testDBConfig()
	// A host client older than the server cannot dump it. Compose jobs
	// already have a matching client in the postgres service.
	program := "pg_dump"
	args := []string{"--host", cfg.Host, "--port", strconv.Itoa(cfg.Port)}
	if compose := os.Getenv("TEST_DB_COMPOSE"); compose != "" && !*writeBaseline {
		program = "docker"
		args = []string{"compose", "-f", compose, "exec", "-T", "-e", "PGPASSWORD",
			"postgres", "pg_dump", "--host", "localhost", "--port", "5432"}
	}
	args = append(args, "--username", cfg.Username, "--dbname", name, "--no-password")
	if schemaOnly {
		args = append(args, "--schema-only", "--no-owner", "--no-privileges", "--no-tablespaces",
			"--no-security-labels", "--no-publications", "--no-subscriptions",
			"--exclude-table=public.schema_migrations", "--exclude-table=public.schema_migrations_id_seq")
	}
	cmd := exec.CommandContext(t.Context(), program, args...)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+cfg.Password, "PGSSLMODE=disable", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "pg_dump (use a client at least as new as the server): %s", stderr.String())

	// Discard only the pg_dump envelope, including versions, session
	// settings and the random psql \restrict / \unrestrict key.
	dump := string(out)
	start := strings.Index(dump, "--\n-- Name: ")
	end := strings.LastIndex(dump, "--\n-- PostgreSQL database dump complete")
	require.Positive(t, end)
	if start < 0 { // empty database
		require.NotContains(t, dump, "CREATE ")
		return ""
	}
	body := dump[start:end]
	body = strings.ReplaceAll(body, "\nSET default_tablespace = '';\n", "\n")
	body = strings.ReplaceAll(body, "\nSET default_table_access_method = heap;\n", "\n")
	return strings.TrimSpace(body) + "\n"
}

// Derive literals from the four seed tables only. Let PostgreSQL supply
// installation-time UUIDs and timestamps. Sort the literal tuples by bytes
// independently of heap order, locale and random role IDs.
var seedColumns = []struct{ table, columns string }{
	{"roles", "name description permissions is_active is_system created_by"},
	{"scan_profiles",
		"id name description os_family os_pattern ports scan_type timing scripts options priority built_in"},
	{"settings", "key value description type"},
	{"port_definitions", "port protocol service description category os_families is_standard"},
}

func seedSQL(t *testing.T, db *DB) string {
	t.Helper()
	var sql strings.Builder
	for _, seed := range seedColumns {
		columns := strings.Fields(seed.columns)
		values := make([]string, len(columns))
		for i, column := range columns {
			values[i] = "quote_nullable(" + pq.QuoteIdentifier(column) + ")"
		}
		query := "SELECT '(' || " + strings.Join(values, " || ', ' || ") + " || ')' FROM public." + seed.table
		var rows []string
		require.NoError(t, db.SelectContext(t.Context(), &rows, query))
		require.NotEmpty(t, rows, seed.table)
		sort.Strings(rows)
		fmt.Fprintf(&sql, "\nINSERT INTO public.%s (%s) VALUES\n%s;\n",
			seed.table, strings.Join(columns, ", "), strings.Join(rows, ",\n"))
	}
	return sql.String()
}

// Fail closed on new seed tables. Never silently copy or omit their contents.
func checkSeedTables(t *testing.T, db *DB) {
	t.Helper()
	var tables []string
	require.NoError(t, db.SelectContext(t.Context(), &tables,
		"SELECT tablename FROM pg_tables WHERE schemaname='public' AND tablename <> 'schema_migrations'"))
	var populated []string
	for _, table := range tables {
		var found bool
		query := "SELECT EXISTS (SELECT FROM public." + pq.QuoteIdentifier(table) + ")"
		require.NoError(t, db.GetContext(t.Context(), &found, query))
		if found {
			populated = append(populated, table)
		}
	}
	require.ElementsMatch(t, []string{"roles", "scan_profiles", "settings", "port_definitions"}, populated)
}

func populatedViews(t *testing.T, db *DB) string {
	t.Helper()
	var refresh []string
	require.NoError(t, db.SelectContext(t.Context(), &refresh, `
		SELECT format('REFRESH MATERIALIZED VIEW public.%I;', matviewname)
		FROM pg_matviews WHERE schemaname='public' AND ispopulated ORDER BY matviewname COLLATE "C"`))
	return strings.Join(refresh, "\n") + "\n"
}

// stripExtensionComments removes pg_dump's redundant COMMENT ON EXTENSION blocks.
// CREATE EXTENSION already sets the description from the extension's control file,
// whereas COMMENT ON EXTENSION fails for a non-superuser role when a superuser
// or managed database pre-installed the extension.
func stripExtensionComments(dump string) string {
	const sep = "--\n-- Name: "
	parts := strings.Split(dump, sep)
	kept := make([]string, 0, len(parts))
	kept = append(kept, parts[0])
	for _, part := range parts[1:] {
		if strings.HasPrefix(part, "EXTENSION ") && strings.Contains(part, "; Type: COMMENT;") {
			continue
		}
		kept = append(kept, part)
	}
	return strings.TrimSpace(strings.Join(kept, sep)) + "\n"
}

func TestBaselineFromHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	source := replayHistory(t)
	_, err := source.ExecContext(t.Context(), retiredObjects)
	require.NoError(t, err)
	checkSeedTables(t, source)
	schema := databaseDump(t, source, true)
	seeds := seedSQL(t, source)
	views := populatedViews(t, source)
	if *writeBaseline {
		sql := "-- Generated by scripts/generate-baseline.sh. Regenerate after #2166 before release.\n" +
			restoreSettings +
			stripExtensionComments(schema) + seeds + "\n" + views
		require.NoError(t, os.WriteFile(baselinePath, []byte(sql), 0o600))
		return
	}

	// Restore the checked-in file, never the candidate we just generated.
	checkedIn, err := os.ReadFile(baselinePath)
	require.NoError(t, err)
	require.NotContains(t, string(checkedIn), "COMMENT ON EXTENSION")
	target := baselineDatabase(t)
	require.NoError(t, NewMigrator(target.DB).executeMigration(t.Context(), target.DB, baselineFile))
	// PostgreSQL rewrites some array casts in CHECK constraints on
	// restore. Round-trip the reference DDL once through the same server
	// so both sides have the same representation, without ignoring casts.
	reference := baselineDatabase(t)
	_, err = reference.ExecContext(t.Context(), restoreSettings+schema)
	require.NoError(t, err)
	require.Equal(t, databaseDump(t, reference, true), databaseDump(t, target, true))
	checkSeedTables(t, target)
	require.Equal(t, seeds, seedSQL(t, target))
	require.Equal(t, views, populatedViews(t, target))
}
