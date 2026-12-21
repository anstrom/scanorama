package api

import (
	"log/slog"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// The sweep hook is the only thing that runs router ARP enrichment: it must
// look up the gateway networks overlapping the swept range.
func TestServer_RouterARPSweepHook(t *testing.T) {
	t.Run("without a database there is no hook", func(t *testing.T) {
		assert.Nil(t, (&Server{}).routerARPSweepHook())
	})

	t.Run("the hook reads the gateways of the swept range", func(t *testing.T) {
		mockDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = mockDB.Close() })
		s := &Server{database: &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")}, logger: slog.Default()}
		mock.ExpectQuery(`SELECT id, cidr::text, host\(gateway_ip\)\s+FROM networks`).
			WithArgs("192.168.0.0/24").
			WillReturnRows(sqlmock.NewRows([]string{"id", "cidr", "gateway"}))

		hook := s.routerARPSweepHook()
		require.NotNil(t, hook)
		hook("192.168.0.0/24")

		require.NoError(t, mock.ExpectationsWereMet())
	})
}
