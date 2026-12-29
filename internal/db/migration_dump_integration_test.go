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

// Compare the whole database, including ownership, data and the migration ledger.
func databaseDump(t *testing.T, db *DB) string {
	t.Helper()
	var name string
	require.NoError(t, db.GetContext(t.Context(), &name, "SELECT current_database()"))
	cfg := testDBConfig()
	// A host client older than the server cannot dump it. Compose jobs
	// already have a matching client in the postgres service.
	program := "pg_dump"
	args := make([]string, 0, 9)
	compose := os.Getenv("TEST_DB_COMPOSE")
	if compose == "" && os.Getenv("GITHUB_ACTIONS") == "true" {
		compose = "../../docker/docker-compose.ci.yml"
	}
	if compose != "" {
		program = "docker"
		args = []string{"compose", "-f", compose, "exec", "-T", "-e", "PGPASSWORD",
			"postgres", "pg_dump", "--host", "localhost", "--port", "5432"}
	} else {
		args = append(args, "--host", cfg.Host, "--port", strconv.Itoa(cfg.Port))
	}
	args = append(args, "--username", cfg.Username, "--dbname", name, "--no-password")
	cmd := exec.CommandContext(t.Context(), program, args...)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+cfg.Password, "PGSSLMODE=disable", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "pg_dump (use a client at least as new as the server): %s", stderr.String())

	// Recent pg_dump versions generate a random key on each invocation.
	var dump strings.Builder
	for line := range strings.SplitSeq(string(out), "\n") {
		if !strings.HasPrefix(line, "\\restrict ") && !strings.HasPrefix(line, "\\unrestrict ") {
			dump.WriteString(line)
			dump.WriteByte('\n')
		}
	}
	return dump.String()
}
