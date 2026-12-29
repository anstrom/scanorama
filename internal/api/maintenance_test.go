package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/dnszone"
	"github.com/anstrom/scanorama/internal/services"
)

func TestRunPeriodic_RunsImmediatelyThenOnEveryTick(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		runPeriodic(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", 5*time.Millisecond,
			func(context.Context) error {
				calls.Add(1)
				return nil
			})
	}()

	require.Eventually(t, func() bool { return calls.Load() >= 3 }, 2*time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runPeriodic did not stop after cancel")
	}
}

func TestRunPeriodic_KeepsRunningAfterAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	go runPeriodic(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", 5*time.Millisecond,
		func(context.Context) error {
			calls.Add(1)
			return errors.New("boom")
		})

	assert.Eventually(t, func() bool { return calls.Load() >= 2 }, 2*time.Second, time.Millisecond)
}

func TestStopMaintenance_WithoutStartIsNoop(t *testing.T) {
	s := &Server{}
	s.stopMaintenance(context.Background())
}

func TestStartMaintenance_DeactivatesExpiredKeysAndStops(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	mock.ExpectExec(`UPDATE api_keys`).WillReturnResult(sqlmock.NewResult(0, 2))

	s := &Server{
		database: &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")},
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	s.startMaintenance(context.Background())
	assert.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 2*time.Second, time.Millisecond)
	s.stopMaintenance(context.Background())
}

func TestStartMaintenance_SyncsDueDNSZones(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	mock.MatchExpectationsInOrder(false)
	mock.ExpectExec(`UPDATE api_keys`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT id FROM dns_zones\s+WHERE enabled AND sync_interval_minutes > 0`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	database := &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{
		database: database,
		logger:   logger,
		dnsZones: services.NewDNSZoneService(db.NewDNSZoneRepository(database), dnszone.DefaultRegistry(), logger),
	}
	s.startMaintenance(context.Background())
	assert.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 2*time.Second, time.Millisecond)
	s.stopMaintenance(context.Background())
}

// The first pass of the device type refresh runs at the start.
func TestStartMaintenance_RefreshesDeviceTypes(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	mock.MatchExpectationsInOrder(false)
	mock.ExpectExec(`UPDATE api_keys`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`vendor IS NULL OR vendor = ''`).WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address"}))
	expectKubernetesRefresh(mock)
	mock.ExpectQuery(`SELECT id FROM hosts WHERE .*device_type_source.* ORDER BY id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	database := &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")}
	logger := slog.New(slog.DiscardHandler)
	s := &Server{
		database: database, logger: logger,
		deps:         &wiring{hostRepo: db.NewHostRepository(database)},
		reclassifier: services.NewDeviceTypeReclassifier(db.NewHostRepository(database), logger),
	}
	s.startMaintenance(context.Background())
	assert.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 2*time.Second, time.Millisecond)
	s.stopMaintenance(context.Background())
}

func expectKubernetesRefresh(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectQuery("WITH certs AS MATERIALIZED").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
}

func TestRefreshInventory_RolesBeforeSupport(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	database := &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")}
	s := &Server{
		config: createTestConfig(), database: database,
		reclassifier: services.NewDeviceTypeReclassifier(db.NewHostRepository(database), slog.Default()),
	}
	for _, fail := range []bool{false, true} {
		expectKubernetesRefresh(mock)
		roles := mock.ExpectQuery("SELECT id FROM hosts WHERE .*device_type_source.* ORDER BY id")
		if fail {
			roles.WillReturnError(errors.New("role read failed"))
		} else {
			roles.WillReturnRows(sqlmock.NewRows([]string{"id"}))
		}
		mock.ExpectQuery("SELECT DISTINCT host_id FROM identity_observations").
			WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
		err := s.refreshInventory(t.Context())
		require.Equal(t, fail, err != nil, "refresh error: %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

// TestStartMaintenance_ReadsRetentionLimits checks that the scan history
// cleanup runs at the start and deletes nothing with the default limits.
func TestStartMaintenance_ReadsRetentionLimits(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	mock.MatchExpectationsInOrder(false)
	mock.ExpectExec(`UPDATE api_keys`).WillReturnResult(sqlmock.NewResult(0, 0))
	for _, key := range []string{services.SettingAutoPurgeDays, services.SettingMaxScanHistory} {
		mock.ExpectQuery(`FROM settings WHERE key = \$1`).WithArgs(key).WillReturnRows(
			sqlmock.NewRows([]string{"key", "value", "description", "type", "updated_at"}).
				AddRow(key, "0", "", "int", time.Now()))
	}

	var log bytes.Buffer
	s := &Server{
		database: &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")},
		logger:   slog.New(slog.NewTextHandler(&log, nil)),
	}
	s.startMaintenance(context.Background())
	assert.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 2*time.Second, time.Millisecond)
	s.stopMaintenance(context.Background())
	assert.Empty(t, log.String(), "no other query was made")
}
