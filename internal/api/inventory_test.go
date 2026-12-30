package api

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

type inventorySink struct {
	*httptest.ResponseRecorder
	beforeWrite func()
	deadline    time.Time
}

func (w *inventorySink) WriteHeader(status int) {
	w.beforeWrite()
	w.ResponseRecorder.WriteHeader(status)
}

func (w *inventorySink) SetWriteDeadline(at time.Time) error {
	w.deadline = at
	return nil
}

func TestInventoryResponseReleasesConnection(t *testing.T) {
	server, _, mock := catalogRouteServer(t, false, false)
	at := time.Now().UTC()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT transaction_timestamp").
		WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(at))
	mock.ExpectRollback()
	w := &inventorySink{ResponseRecorder: httptest.NewRecorder(), beforeWrite: func() {
		require.NoError(t, mock.ExpectationsWereMet(), "release the transaction before sending headers")
	}}
	req := httptest.NewRequest(http.MethodGet, "/hosts", http.NoBody)
	server.deferredInventory(func(out http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		assert.Nil(t, db.InventoryFrom(ctx))
		require.NoError(t, db.StartInventory(ctx))
		require.NoError(t, db.StartInventory(ctx))
		assert.Equal(t, at, db.InventoryTime(ctx))
		require.NoError(t, http.NewResponseController(out).SetWriteDeadline(at))
		out.WriteHeader(http.StatusOK)
		assert.Nil(t, db.InventoryFrom(ctx))
	})(w, req)
	assert.Equal(t, at, w.deadline)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInventoryReadFailure(t *testing.T) {
	server, _, mock := catalogRouteServer(t, false, false)
	mock.ExpectBegin().WillReturnError(sql.ErrConnDone)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT transaction_timestamp").WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()
	for range 2 {
		w := httptest.NewRecorder()
		server.inventory(func(http.ResponseWriter, *http.Request) {
			t.Fatal("handler ran without a snapshot")
		})(w, httptest.NewRequest(http.MethodGet, "/hosts", http.NoBody))
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.NotContains(t, w.Body.String(), sql.ErrConnDone.Error())
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCanceledInventoryOpen(t *testing.T) {
	server, _, _ := catalogRouteServer(t, false, false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	server.inventory(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler ran after cancellation")
	})(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/hosts", http.NoBody))
	assert.Equal(t, 499, w.Code)
	assert.Empty(t, w.Body.String())
}

func TestExportBudget(t *testing.T) {
	for _, configured := range []time.Duration{10 * time.Second, 5 * time.Minute} {
		server, _, mock := catalogRouteServer(t, false, false)
		server.config.API.WriteTimeout = configured
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT transaction_timestamp").
			WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(time.Now()))
		mock.ExpectRollback()
		sink := &inventorySink{ResponseRecorder: httptest.NewRecorder()}
		start := time.Now()
		called := false
		server.inventoryExport(func(_ http.ResponseWriter, r *http.Request) {
			called = true
			require.NotNil(t, db.InventoryFrom(r.Context()))
			deadline, ok := r.Context().Deadline()
			require.True(t, ok)
			assert.Equal(t, sink.deadline, deadline)
			budget := max(configured, 2*time.Minute)
			assert.False(t, deadline.Before(start.Add(budget)))
			assert.False(t, deadline.After(time.Now().Add(budget)))
		})(sink, httptest.NewRequest(http.MethodGet, "/hosts/export", http.NoBody))
		assert.True(t, called)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
