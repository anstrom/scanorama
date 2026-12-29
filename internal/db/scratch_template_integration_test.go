//go:build integration

package db

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// migratedTemplate is a database with every migration applied. Most tests want
// the current schema and data of their own. Copying this one takes a fraction of
// the time that replaying the whole history for each test would.
var migratedTemplate struct {
	once sync.Once
	name string
	err  error
	drop func() error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if drop := migratedTemplate.drop; drop != nil {
		if err := drop(); err != nil {
			fmt.Fprintln(os.Stderr, "drop the migrated template database:", err)
		}
	}
	os.Exit(code)
}

// newMigratedDatabase returns a database of its own with the current schema.
func newMigratedDatabase(t *testing.T) *DB {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	migratedTemplate.once.Do(func() { migratedTemplate.err = createMigratedTemplate() })
	require.NoError(t, migratedTemplate.err)
	database, cleanup, err := setupMigrationDatabaseFrom(t.Context(), testDBConfig(), t, migratedTemplate.name)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	return database
}

// createMigratedTemplate leaves no connection to the template open: PostgreSQL
// refuses to copy a database that is in use.
func createMigratedTemplate() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg := testDBConfig()
	admin, err := Connect(ctx, migrationAdminConfig(cfg))
	if err != nil {
		return err
	}
	defer admin.Close()
	name := scratchDatabaseName() + "_template"
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		return err
	}
	migratedTemplate.name = name
	migratedTemplate.drop = func() error { return dropTemplate(cfg, name) }

	templateConfig := *cfg
	templateConfig.Database = name
	template, err := Connect(ctx, &templateConfig)
	if err != nil {
		return err
	}
	defer template.Close()
	return NewMigrator(template.DB).Up(ctx)
}

func dropTemplate(cfg *Config, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := Connect(ctx, migrationAdminConfig(cfg))
	if err != nil {
		return err
	}
	defer admin.Close()
	_, err = admin.ExecContext(ctx, "DROP DATABASE IF EXISTS "+name)
	return err
}
