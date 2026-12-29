//go:build integration

package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

func TestAPIKeysRefuseIncompatibleDatabase(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := context.Background()
	admin, baseCfg, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("database not available: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	dbName := fmt.Sprintf("scanorama_cli_compat_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE template0", dbName))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(ctx,
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()",
			dbName)
		_, _ = admin.ExecContext(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s", dbName))
	})

	scratchCfg := db.Config{
		Host:     baseCfg.Host,
		Port:     baseCfg.Port,
		Database: dbName,
		Username: baseCfg.Username,
		Password: baseCfg.Password,
		SSLMode:  baseCfg.SSLMode,
	}
	scratch, err := db.Connect(ctx, &scratchCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = scratch.Close() })

	// Create a pre-release-style ledger alongside a valid api_keys table so
	// that a write would succeed if the CLI skipped compatibility validation.
	_, err = scratch.ExecContext(ctx, `
		CREATE TABLE public.schema_migrations (
			id SERIAL PRIMARY KEY, name VARCHAR(255) NOT NULL UNIQUE,
			applied_at TIMESTAMPTZ DEFAULT NOW(), checksum VARCHAR(64) NOT NULL
		);
		INSERT INTO public.schema_migrations (name, checksum) VALUES ('001_initial_schema', 'legacy');
		CREATE TABLE public.api_keys (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			name varchar(255) NOT NULL, key_hash varchar(255) NOT NULL UNIQUE,
			key_prefix varchar(20) NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now(), last_used_at timestamptz,
			expires_at timestamptz, is_active boolean NOT NULL DEFAULT true,
			usage_count integer NOT NULL DEFAULT 0, permissions jsonb, created_by uuid,
			notes text, revoked_at timestamptz
		);
	`)
	require.NoError(t, err)

	t.Setenv("SCANORAMA_DB_HOST", scratchCfg.Host)
	t.Setenv("SCANORAMA_DB_PORT", strconv.Itoa(scratchCfg.Port))
	t.Setenv("SCANORAMA_DB_NAME", scratchCfg.Database)
	t.Setenv("SCANORAMA_DB_USER", scratchCfg.Username)
	t.Setenv("SCANORAMA_DB_PASSWORD", scratchCfg.Password)
	t.Setenv("SCANORAMA_DB_SSLMODE", scratchCfg.SSLMode)
	configFile := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte("logging:\n  level: error\n"), 0o600))
	viper.Reset()
	viper.SetConfigFile(configFile)
	t.Cleanup(viper.Reset)

	origName, origNotes, origExpires := apiKeyName, apiKeyNotes, apiKeyExpiresIn
	t.Cleanup(func() { apiKeyName, apiKeyNotes, apiKeyExpiresIn = origName, origNotes, origExpires })
	apiKeyName, apiKeyNotes, apiKeyExpiresIn = "should-be-refused", "", ""

	err = executeCreateAPIKey()
	require.Error(t, err)
	require.ErrorContains(t, err, "001_initial_schema")

	var count int
	require.NoError(t, scratch.GetContext(ctx, &count, "SELECT COUNT(*) FROM public.api_keys"))
	require.Zero(t, count, "CLI must not write to a database the server refuses")
}
