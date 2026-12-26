//go:build integration

package helpers

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// scratchTestDB connects to the test server, creates an empty database on it
// and returns the connection and a config for the new database.
func scratchTestDB(t *testing.T) (*db.DB, *db.Config) {
	t.Helper()
	server, err := GetAvailableDatabase()
	if err != nil {
		t.Skipf("skipping: %v", err)
	}
	cfg := db.Config{
		Host: server.Host, Port: server.Port, Database: server.Database, Username: server.Username,
		Password: server.Password, SSLMode: server.SSLMode, MaxOpenConns: 2, MaxIdleConns: 2,
		ConnMaxLifetime: time.Minute, ConnMaxIdleTime: time.Minute,
	}
	admin, err := db.Connect(context.Background(), &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	cfg.Database = fmt.Sprintf("scanorama_test_drop_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(context.Background(), "CREATE DATABASE "+pq.QuoteIdentifier(cfg.Database))
	require.NoError(t, err)
	t.Cleanup(func() { DropScratchDatabase(admin, cfg.Database, t.Logf) })
	return admin, &cfg
}

func databaseExists(t *testing.T, admin *db.DB, name string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, admin.QueryRowContext(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists))
	return exists
}

// A forced drop would end the session, or fail when the role may not end it.
func TestDropScratchDatabase_WaitsForSessionToEnd(t *testing.T) {
	admin, cfg := scratchTestDB(t)
	ctx := context.Background()
	session, err := db.Connect(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	conn, err := session.Connx(ctx)
	require.NoError(t, err)

	dropped := make(chan struct{})
	go func() {
		defer close(dropped)
		DropScratchDatabase(admin, cfg.Database, t.Errorf)
	}()

	// Not a pool query: the pool would replace an ended session.
	_, err = conn.ExecContext(ctx, `SELECT pg_sleep(0.5)`)
	assert.NoError(t, err, "the drop ended the session")
	require.NoError(t, conn.Close())
	require.NoError(t, session.Close())

	<-dropped
	assert.False(t, databaseExists(t, admin, cfg.Database))
}

func TestDropScratchDatabase_LogsFailure(t *testing.T) {
	admin, cfg := scratchTestDB(t)
	closed, err := db.Connect(context.Background(), cfg)
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	var logged []string
	DropScratchDatabase(closed, cfg.Database, func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	})

	require.Len(t, logged, 1)
	assert.Contains(t, logged[0], cfg.Database)
	assert.Contains(t, logged[0], "database is closed")
	assert.True(t, databaseExists(t, admin, cfg.Database))
}
