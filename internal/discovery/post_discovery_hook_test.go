package discovery

import (
	"context"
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
	expectRecordUpdate(mock, "10.1.0.1", uuid.New(), false)

	// Host 2: brand new -> insert succeeds -> returned in newIPs.
	expectRecordInsert(mock, "10.1.0.2", false)

	// Host 3: brand new -> insert fails -> NOT returned in newIPs.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
		WithArgs("10.1.0.3").
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}))
	mock.ExpectQuery(`INSERT INTO hosts`).WillReturnError(errors.New("duplicate"))
	mock.ExpectRollback()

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

	expectRecordInsert(mock, "10.2.0.5", false)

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

func TestRecordResults_InvokesSweepHookForRange(t *testing.T) {
	database, mock := newDiscoveryMockDB(t)
	engine := NewEngine(database)

	swept := make(chan string, 1)
	SetSweepHook(func(cidr string) { swept <- cidr })
	t.Cleanup(func() { SetSweepHook(nil) })

	// An existing host: no new IPs, yet the sweep hook still fires.
	expectRecordUpdate(mock, "10.4.0.5", uuid.New(), false)

	_, ipnet, err := net.ParseCIDR("10.4.0.0/24")
	require.NoError(t, err)
	engine.recordResults(context.Background(), *ipnet, methodDNS, sweep{
		hosts: []Result{{IPAddress: net.ParseIP("10.4.0.5"), Status: "up", Method: methodDNS}},
	}, uuid.New())

	select {
	case got := <-swept:
		assert.Equal(t, "10.4.0.0/24", got)
	case <-time.After(2 * time.Second):
		t.Fatal("sweep hook was not called")
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDispatchSweepHook_RecoversPanicAndSkipsEmptyRange(t *testing.T) {
	called := make(chan struct{}, 1)
	SetSweepHook(func(string) {
		called <- struct{}{}
		panic("boom")
	})
	t.Cleanup(func() { SetSweepHook(nil) })

	dispatchSweepHook("")
	dispatchSweepHook("10.5.0.0/24")

	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("sweep hook was not called")
	}
	assert.Len(t, called, 0, "an empty range dispatches nothing")
}
