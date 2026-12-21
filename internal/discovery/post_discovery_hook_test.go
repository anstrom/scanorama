package discovery

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func newDiscoveryMockDB(t *testing.T) (*db.DB, sqlmock.Sqlmock) {
	t.Helper()
	rawDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawDB.Close() })
	return &db.DB{DB: sqlx.NewDb(rawDB, "sqlmock")}, mock
}

func TestSaveDiscoveredHosts_ReturnsOnlyNewlyInsertedIPs(t *testing.T) {
	database, mock := newDiscoveryMockDB(t)
	engine := NewEngine(database)

	// Host 1: already exists -> update, NOT returned in newIPs.
	mock.ExpectQuery(`SELECT id FROM hosts WHERE ip_address = \$1`).
		WithArgs("10.1.0.1").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New().String()))
	mock.ExpectExec(`UPDATE hosts SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	// Host 2: brand new -> insert succeeds -> returned in newIPs.
	mock.ExpectQuery(`SELECT id FROM hosts WHERE ip_address = \$1`).
		WithArgs("10.1.0.2").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`INSERT INTO hosts`).WillReturnResult(sqlmock.NewResult(1, 1))

	// Host 3: brand new -> insert fails -> NOT returned in newIPs.
	mock.ExpectQuery(`SELECT id FROM hosts WHERE ip_address = \$1`).
		WithArgs("10.1.0.3").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`INSERT INTO hosts`).WillReturnError(errors.New("duplicate"))

	results := []Result{
		{IPAddress: net.ParseIP("10.1.0.1"), Status: "up", Method: methodPing},
		{IPAddress: net.ParseIP("10.1.0.2"), Status: "up", Method: methodPing},
		{IPAddress: net.ParseIP("10.1.0.3"), Status: "up", Method: methodPing},
	}

	newIPs, err := engine.saveDiscoveredHostsTrackNew(context.Background(), results)
	require.Error(t, err)
	require.Len(t, newIPs, 1)
	assert.Equal(t, "10.1.0.2", newIPs[0].String())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRecordResults_InvokesPostDiscoveryHookForNewHosts(t *testing.T) {
	database, mock := newDiscoveryMockDB(t)
	engine := NewEngine(database)

	called := make(chan []net.IP, 1)
	SetPostDiscoveryHook(func(_ *db.DB, ips []net.IP) {
		called <- ips
	})
	t.Cleanup(func() { SetPostDiscoveryHook(nil) })

	mock.ExpectQuery(`SELECT id FROM hosts WHERE ip_address = \$1`).
		WithArgs("10.2.0.5").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`INSERT INTO hosts`).WillReturnResult(sqlmock.NewResult(1, 1))

	// DNS method skips MarkGoneHosts so no extra DB query is expected.
	_, ipnet, err := net.ParseCIDR("10.2.0.0/24")
	require.NoError(t, err)
	engine.recordResults(context.Background(), *ipnet, methodDNS, sweep{
		hosts: []Result{{IPAddress: net.ParseIP("10.2.0.5"), Status: "up", Method: methodDNS}},
	}, uuid.New())

	select {
	case got := <-called:
		require.Len(t, got, 1)
		assert.Equal(t, "10.2.0.5", got[0].String())
	case <-time.After(2 * time.Second):
		t.Fatal("post-discovery hook was not called")
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunPostDiscoveryHook_RecoversPanicAndNilSafe(t *testing.T) {
	SetPostDiscoveryHook(nil)
	dispatchPostDiscoveryHook(nil, []net.IP{net.ParseIP("10.3.0.1")})

	assert.NotPanics(t, func() {
		runPostDiscoveryHook(func(_ *db.DB, _ []net.IP) {
			panic("boom")
		}, nil, []net.IP{net.ParseIP("10.3.0.1")})
	})
}
