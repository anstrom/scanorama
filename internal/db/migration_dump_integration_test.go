//go:build integration

package db

import (
	"bytes"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func baselineDatabase(t *testing.T) *DB {
	t.Helper()
	db, cleanup, err := setupCleanMigrationDatabase(t.Context(), testDBConfig(), t)
	require.NoError(t, err)
	t.Cleanup(cleanup)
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
