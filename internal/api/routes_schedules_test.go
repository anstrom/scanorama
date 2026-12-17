package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// With a database, New attaches the scheduler to the schedule service: a
// schedule changed through the API makes the running scheduler read its jobs
// again.
func TestNew_ScheduleChangeReloadsTheScheduler(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	mock.MatchExpectationsInOrder(false)

	jobCols := []string{
		"id", "name", "type", "cron_expression",
		"config", "enabled", "last_run", "next_run", "created_at",
	}
	enabledJobs := `FROM scheduled_jobs\s+WHERE enabled = true`
	// Once for Start, once for the reload that follows the write.
	mock.ExpectQuery(enabledJobs).WillReturnRows(sqlmock.NewRows(jobCols))
	mock.ExpectQuery(enabledJobs).WillReturnRows(sqlmock.NewRows(jobCols))
	id := uuid.New()
	mock.ExpectExec(`UPDATE scheduled_jobs SET enabled = false, updated_at = NOW\(\) WHERE id = \$1`).
		WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))

	srv, err := New(createTestConfig(), &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")})
	require.NoError(t, err)
	require.NotNil(t, srv.scheduler)
	require.NoError(t, srv.scheduler.Start())
	t.Cleanup(srv.scheduler.Stop)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/"+id.String()+"/disable", http.NoBody)
	srv.GetRouter().ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NoError(t, mock.ExpectationsWereMet(), "the scheduler must reload after the write")
}

// New wires the network lookup into the schedule service: a schedule for a
// network that does not exist is rejected when it is created.
func TestNew_CreateScheduleRejectsUnknownNetwork(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })

	networkID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	mock.ExpectQuery(`FROM networks\s+WHERE id = \$1`).
		WithArgs(networkID).WillReturnError(sql.ErrNoRows)

	srv, err := New(createTestConfig(), &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")})
	require.NoError(t, err)

	body := `{"name":"n","cron_expr":"0 2 * * *","type":"scan","network_id":"` + networkID.String() + `"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	srv.GetRouter().ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Contains(t, raw["message"], "does not exist")
	assert.NoError(t, mock.ExpectationsWereMet(), "no schedule may be inserted")
}
