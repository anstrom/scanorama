package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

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

func TestHealthHandler_DatabaseDown(t *testing.T) {
	s, mock := healthServer(t)
	mock.ExpectPing().WillReturnError(errors.New("connection refused"))

	code, body := getHealth(t, s)

	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Equal(t, "unhealthy", body["status"])
	assert.Equal(t, "failed: connection refused", body["checks"].(map[string]any)["database"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestHealthHandler_NoDatabase(t *testing.T) {
	code, body := getHealth(t, &Server{})

	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "healthy", body["status"])
	assert.Equal(t, "not configured", body["checks"].(map[string]any)["database"])
}
