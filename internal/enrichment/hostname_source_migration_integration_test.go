//go:build integration

package enrichment

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/test/helpers"
)

// scratchDatabase returns a migrated database of its own, for a test that
// writes to every host.
func scratchDatabase(t *testing.T) *db.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	shared, config, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = shared.Close() })

	name := "scanorama_hostname_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = shared.ExecContext(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := shared.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+name)
		assert.NoError(t, err)
	})
	database, err := db.ConnectAndMigrate(ctx, &db.Config{
		Host: config.Host, Port: config.Port, Database: name, Username: config.Username, Password: config.Password,
		SSLMode: config.SSLMode, MaxOpenConns: 5, MaxIdleConns: 2,
		ConnMaxLifetime: time.Minute, ConnMaxIdleTime: time.Minute,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// TestEnrichHost_TypedNameLabeledPTRBeforeUpgrade pins migration 083 (#1915):
// migration 027 labeled hostnames that users had typed as ptr. After the
// upgrade enrichment leaves them alone, whatever the PTR record says.
func TestEnrichHost_TypedNameLabeledPTRBeforeUpgrade(t *testing.T) {
	database := scratchDatabase(t)
	migration, err := os.ReadFile("../db/083_reset_ptr_hostname_source.sql")
	require.NoError(t, err)

	for name, answer := range map[string][]string{"no PTR record": nil, "another PTR record": {newPTRName}} {
		t.Run(name, func(t *testing.T) {
			typed := fmt.Sprintf("typed-%s.example.com", uuid.NewString()[:8])
			h := newPTRHostIn(t, database, typed, "ptr")
			_, err := database.ExecContext(context.Background(), string(migration))
			require.NoError(t, err)
			h.assertName(typed, "")

			h.names = answer
			if answer == nil {
				h.err = internaldns.ErrNoRecords
			}
			h.enrich(h.load())
			h.assertName(typed, "")
			h.assertPTRRecords(answer...)

			// A scan that finds a PTR name replaces it, as it always did.
			h.scan(newPTRName)
			h.assertName(newPTRName, "ptr")
		})
	}
}
