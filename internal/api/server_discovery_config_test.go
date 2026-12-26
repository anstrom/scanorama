package api

import (
	"context"
	"errors"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// Building the server leaves the database alone: the caller stores the section
// once the server has its port.
func TestServer_ApplyDiscoveryConfig(t *testing.T) {
	const ensureExclusion = `INSERT INTO network_exclusions`
	cfg := createTestConfig()
	cfg.Discovery.GlobalExclusions = []string{"192.0.2.1"}

	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	server, err := New(cfg, &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")})
	require.NoError(t, err)

	mock.ExpectBegin()
	mock.ExpectExec(ensureExclusion).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, server.ApplyDiscoveryConfig(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec(ensureExclusion).WillReturnError(errors.New("connection lost"))
	mock.ExpectRollback()
	require.ErrorContains(t, server.ApplyDiscoveryConfig(context.Background()), "discovery.global_exclusions")

	server, err = New(cfg, nil)
	require.NoError(t, err)
	require.NoError(t, server.ApplyDiscoveryConfig(context.Background()), "without a database nothing is scanned")
}
