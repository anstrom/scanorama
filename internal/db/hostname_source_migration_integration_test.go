//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestResetPTRHostnameSourceMigration pins migration 083 (#1915): only the
// source ptr is dropped, and no hostname changes.
func TestResetPTRHostnameSourceMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up a clean migration database: %v", err)
	}
	t.Cleanup(cleanup)
	const file = "083_reset_ptr_hostname_source.sql"
	migrator := applyMigrationsBefore(ctx, t, database, file)

	const name = "host.example.com"
	hosts := []struct {
		ip           string
		before, want nameAndSource
	}{
		{"192.0.2.10", nameAndSource{name, "ptr"}, nameAndSource{name, ""}},
		{"192.0.2.11", nameAndSource{"", "ptr"}, nameAndSource{}},
		{"192.0.2.12", nameAndSource{name, "manual"}, nameAndSource{name, "manual"}},
		{"192.0.2.13", nameAndSource{name, "mdns"}, nameAndSource{name, "mdns"}},
		{"192.0.2.14", nameAndSource{name, "snmp"}, nameAndSource{name, "snmp"}},
		{"192.0.2.15", nameAndSource{name, "cert"}, nameAndSource{name, "cert"}},
		{"192.0.2.16", nameAndSource{name, ""}, nameAndSource{name, ""}},
		{"192.0.2.17", nameAndSource{}, nameAndSource{}},
	}
	for _, h := range hosts {
		_, err := database.ExecContext(ctx, `
			INSERT INTO hosts (id, ip_address, status, hostname, hostname_source)
			VALUES ($1, $2, 'up', NULLIF($3, ''), NULLIF($4, ''))`, uuid.New(), h.ip, h.before.name, h.before.source)
		require.NoError(t, err)
	}
	check := func(when string) {
		t.Helper()
		for _, h := range hosts {
			var got nameAndSource
			require.NoError(t, database.QueryRowContext(ctx, `
				SELECT COALESCE(hostname, ''), COALESCE(hostname_source, '') FROM hosts WHERE ip_address = $1::inet`,
				h.ip).Scan(&got.name, &got.source))
			assert.Equal(t, h.want, got, "%s, %+v", when, h.before)
		}
	}

	require.NoError(t, migrator.executeMigration(ctx, database.DB, file))
	check("after the migration")

	migration, err := migrationFiles.ReadFile(file)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, string(migration))
	require.NoError(t, err)
	check("applied again")
}
