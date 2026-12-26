package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// healthServer returns a Server whose database is a sqlmock that reports
// pings, so a test can make the health check's Ping succeed or fail.
func healthServer(t *testing.T) (*Server, sqlmock.Sqlmock) {
	t.Helper()
	mockDB, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	return &Server{database: &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")}}, mock
}

func getHealth(t *testing.T, s *Server) (code int, body map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.healthHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", http.NoBody))
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return rec.Code, body
}

func TestHealthHandler_DatabaseUp(t *testing.T) {
	s, mock := healthServer(t)
	mock.ExpectPing()

	code, body := getHealth(t, s)

	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "healthy", body["status"])
	assert.Equal(t, "ok", body["checks"].(map[string]any)["database"])
	assert.NotEmpty(t, body["timestamp"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestHealthHandler_LogsAFailureOnce(t *testing.T) {
	s, mock := healthServer(t)
	var logged bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&logged, nil))
	mock.ExpectPing().WillReturnError(errors.New("first outage"))
	mock.ExpectPing().WillReturnError(errors.New("still down"))
	mock.ExpectPing()
	mock.ExpectPing().WillReturnError(errors.New("second outage"))

	for _, want := range []int{
		http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusOK, http.StatusServiceUnavailable,
	} {
		code, _ := getHealth(t, s)
		assert.Equal(t, want, code)
	}

	assert.Contains(t, logged.String(), "first outage")
	assert.NotContains(t, logged.String(), "still down")
	assert.Contains(t, logged.String(), "second outage")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestHealthHandler_ResultDoesNotDependOnTheClientStaying(t *testing.T) {
	for name, pingErr := range map[string]error{"database up": nil, "database down": errors.New("no answer")} {
		t.Run(name, func(t *testing.T) {
			s, mock := healthServer(t)
			var logged bytes.Buffer
			s.logger = slog.New(slog.NewTextHandler(&logged, nil))
			mock.ExpectPing().WillReturnError(pingErr)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			w := httptest.NewRecorder()

			s.healthHandler(w, httptest.NewRequest(http.MethodGet, "/api/v1/health", http.NoBody).WithContext(ctx))

			if pingErr == nil {
				assert.Equal(t, http.StatusOK, w.Code)
				assert.Empty(t, logged.String())
			} else {
				assert.Equal(t, http.StatusServiceUnavailable, w.Code)
				assert.Contains(t, logged.String(), "no answer")
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestCheckDatabase_TimeoutIsAFailure(t *testing.T) {
	s, mock := healthServer(t)
	var logged bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&logged, nil))
	mock.ExpectPing().WillDelayFor(time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	assert.Equal(t, databaseCheckFailed, s.checkDatabase(ctx))
	assert.Contains(t, logged.String(), "Health check could not reach the database")
}

func TestHealthHandler_DatabaseDown(t *testing.T) {
	s, mock := healthServer(t)
	var logged bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&logged, nil))
	mock.ExpectPing().WillReturnError(errors.New("connection refused"))

	code, body := getHealth(t, s)

	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Equal(t, "unhealthy", body["status"])
	assert.Equal(t, map[string]any{"database": "failed"}, body["checks"])
	assert.Contains(t, logged.String(), "connection refused")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestHealthHandler_NoDatabase(t *testing.T) {
	code, body := getHealth(t, &Server{})

	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "healthy", body["status"])
	assert.Equal(t, "not configured", body["checks"].(map[string]any)["database"])
}

func getAdminStatusDatabase(t *testing.T, s *Server) map[string]any {
	t.Helper()
	s.httpServer = &http.Server{Addr: "127.0.0.1:8080"}
	rec := httptest.NewRecorder()
	s.adminStatusHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/status", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	database, ok := body["database"].(map[string]any)
	require.True(t, ok, "admin status must carry a database object")
	return database
}

func TestAdminStatus_DatabaseUp(t *testing.T) {
	s, mock := healthServer(t)
	mock.ExpectPing()

	database := getAdminStatusDatabase(t, s)

	assert.Equal(t, true, database["configured"])
	assert.Equal(t, true, database["connected"])
	assert.NotContains(t, database, "error")
	assert.Contains(t, database, "open_connections")
	assert.Contains(t, database, "in_use")
	assert.Contains(t, database, "idle")
	assert.Contains(t, database, "max_open_connections")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAdminStatus_DatabaseUnreachable(t *testing.T) {
	s, mock := healthServer(t)
	mock.ExpectPing().WillReturnError(errors.New("connection refused"))

	database := getAdminStatusDatabase(t, s)

	assert.Equal(t, true, database["configured"])
	assert.Equal(t, false, database["connected"])
	assert.Equal(t, "connection refused", database["error"])
	assert.NoError(t, mock.ExpectationsWereMet())
}
