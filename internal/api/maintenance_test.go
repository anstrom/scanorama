package api

import (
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
	s.stopMaintenance()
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
	s.stopMaintenance()
}

func TestRunNamedDevicesOnStartup(t *testing.T) {
	conn, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer conn.Close()
	mock.ExpectQuery("SELECT h.id,host").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunNamedDevices(ctx, &db.DB{DB: sqlx.NewDb(conn, "sqlmock")}, slog.Default())
	}()
	require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 2*time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("inventory worker did not stop")
	}
}
