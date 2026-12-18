// Package db provides unit tests for scheduled_jobs database operations.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// scheduleColumns are the columns returned by scheduled_jobs queries.
var scheduleColumns = []string{
	"id", "name", "type", "cron_expression", "config",
	"enabled", "last_run", "next_run", "created_at", "updated_at", "network_name",
	"run_count", "success_count", "error_count", "last_run_duration_ms", "last_error",
}

// ── GetSchedule ───────────────────────────────────────────────────────────────

func TestGetSchedule_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT").WillReturnError(sql.ErrNoRows)

		_, err := NewScheduleRepository(db).GetSchedule(context.Background(), id)

		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound),
			"expected CodeNotFound, got: %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT").WillReturnError(fmt.Errorf("db error"))

		_, err := NewScheduleRepository(db).GetSchedule(context.Background(), id)

		require.Error(t, err)
		assert.False(t, errors.IsCode(err, errors.CodeNotFound))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		now := time.Now()

		mock.ExpectQuery("SELECT").WillReturnRows(
			sqlmock.NewRows(scheduleColumns).AddRow(
				id, "Daily Scan", "scan", "0 0 * * *", []byte("{}"),
				true, nil, nil, now, now.Add(time.Minute), "Office LAN",
				5, 3, 1, 2500, "1 of 4 host scans failed",
			),
		)

		s, err := NewScheduleRepository(db).GetSchedule(context.Background(), id)

		require.NoError(t, err)
		require.NotNil(t, s)
		assert.Equal(t, "scan", s.JobType)
		assert.Equal(t, now.Add(time.Minute), s.UpdatedAt, "updated_at is read from its column")
		assert.Equal(t, "Office LAN", s.NetworkName, "the network's name is read")
		assert.Equal(t, 5, s.RunCount)
		assert.Equal(t, 3, s.SuccessCount)
		assert.Equal(t, 1, s.ErrorCount)
		require.NotNil(t, s.LastRunDurationMs)
		assert.Equal(t, 2500, *s.LastRunDurationMs)
		assert.Equal(t, "1 of 4 host scans failed", s.LastError)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── DeleteSchedule ────────────────────────────────────────────────────────────

func TestDeleteSchedule_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec("DELETE").WillReturnResult(sqlmock.NewResult(1, 1))

		err := NewScheduleRepository(db).DeleteSchedule(context.Background(), id)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec("DELETE").WillReturnResult(sqlmock.NewResult(0, 0))

		err := NewScheduleRepository(db).DeleteSchedule(context.Background(), id)

		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound),
			"expected CodeNotFound, got: %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec("DELETE").WillReturnError(fmt.Errorf("connection refused"))

		err := NewScheduleRepository(db).DeleteSchedule(context.Background(), id)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── EnableSchedule ────────────────────────────────────────────────────────────

func TestEnableSchedule_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scheduled_jobs SET enabled = true, updated_at = NOW\(\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := NewScheduleRepository(db).EnableSchedule(context.Background(), id)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec("UPDATE scheduled_jobs").WillReturnResult(sqlmock.NewResult(0, 0))

		err := NewScheduleRepository(db).EnableSchedule(context.Background(), id)

		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound),
			"expected CodeNotFound, got: %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec("UPDATE scheduled_jobs").WillReturnError(fmt.Errorf("update failed"))

		err := NewScheduleRepository(db).EnableSchedule(context.Background(), id)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── DisableSchedule ───────────────────────────────────────────────────────────

func TestDisableSchedule_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scheduled_jobs SET enabled = false, updated_at = NOW\(\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := NewScheduleRepository(db).DisableSchedule(context.Background(), id)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec("UPDATE scheduled_jobs").WillReturnResult(sqlmock.NewResult(0, 0))

		err := NewScheduleRepository(db).DisableSchedule(context.Background(), id)

		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound),
			"expected CodeNotFound, got: %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec("UPDATE scheduled_jobs").WillReturnError(fmt.Errorf("update failed"))

		err := NewScheduleRepository(db).DisableSchedule(context.Background(), id)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── CreateSchedule ────────────────────────────────────────────────────────────

func TestCreateSchedule_Unit(t *testing.T) {
	id := uuid.New()

	validInput := CreateScheduleInput{
		Name:           "S",
		JobType:        "scan",
		CronExpression: "* * * * *",
		Enabled:        true,
	}

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("INSERT INTO scheduled_jobs").
			WillReturnError(fmt.Errorf("insert failed"))

		_, err := NewScheduleRepository(db).CreateSchedule(context.Background(), validInput)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		now := time.Now()

		mock.ExpectQuery("INSERT INTO scheduled_jobs").WillReturnRows(
			sqlmock.NewRows(scheduleColumns).AddRow(
				id, "S", "scan", "* * * * *", []byte("{}"),
				true, nil, nil, now, now.Add(time.Minute), "Office LAN", 0, 0, 0, nil, "",
			),
		)

		s, err := NewScheduleRepository(db).CreateSchedule(context.Background(), validInput)

		require.NoError(t, err)
		require.NotNil(t, s)
		assert.Equal(t, "scan", s.JobType)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── ListSchedules sorting ─────────────────────────────────────────────────────

func TestListSchedules_Sorting(t *testing.T) {
	t.Run("sorts by name asc by default", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY name ASC`).
			WillReturnRows(sqlmock.NewRows(scheduleColumns))

		_, _, err := NewScheduleRepository(db).ListSchedules(context.Background(), ScheduleFilters{}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("filters on enabled when set", func(t *testing.T) {
		for _, want := range []bool{true, false} {
			db, mock := newMockDB(t)
			mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_jobs WHERE type = \$1 AND enabled = \$2`).
				WithArgs("scan", want).
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			mock.ExpectQuery(`WHERE type = \$1 AND enabled = \$2`).
				WithArgs("scan", want, 10, 0).
				WillReturnRows(sqlmock.NewRows(scheduleColumns))

			enabled := want
			_, _, err := NewScheduleRepository(db).ListSchedules(context.Background(),
				ScheduleFilters{JobType: "scan", Enabled: &enabled}, 0, 10)
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		}
	})

	t.Run("applies no enabled filter when unset", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_jobs$`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`FROM scheduled_jobs ORDER BY`).
			WillReturnRows(sqlmock.NewRows(scheduleColumns))

		_, _, err := NewScheduleRepository(db).ListSchedules(context.Background(), ScheduleFilters{}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sorts by enabled desc when requested", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY enabled DESC`).
			WillReturnRows(sqlmock.NewRows(scheduleColumns))

		_, _, err := NewScheduleRepository(db).ListSchedules(context.Background(), ScheduleFilters{
			SortBy: "enabled", SortOrder: "desc",
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ignores invalid sort column", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY name ASC`).
			WillReturnRows(sqlmock.NewRows(scheduleColumns))

		_, _, err := NewScheduleRepository(db).ListSchedules(context.Background(), ScheduleFilters{
			SortBy: "'; DROP TABLE--",
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sorts by next_run asc when requested", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY next_run ASC`).
			WillReturnRows(sqlmock.NewRows(scheduleColumns))

		_, _, err := NewScheduleRepository(db).ListSchedules(context.Background(), ScheduleFilters{
			SortBy: "next_run", SortOrder: "asc",
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sorts by created_at desc when requested", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY created_at DESC`).
			WillReturnRows(sqlmock.NewRows(scheduleColumns))

		_, _, err := NewScheduleRepository(db).ListSchedules(context.Background(), ScheduleFilters{
			SortBy: "created_at", SortOrder: "desc",
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── UpdateSchedule ────────────────────────────────────────────────────────────

func TestUpdateSchedule_SetsUpdatedAt(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	now := time.Now()
	name := "Weekly"

	mock.ExpectQuery(`SELECT EXISTS`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`UPDATE scheduled_jobs SET name = \$1, updated_at = NOW\(\) WHERE id = \$2`).
		WithArgs(name, id).
		WillReturnRows(sqlmock.NewRows(scheduleColumns).AddRow(
			id, name, "scan", "0 0 * * *", []byte("{}"), true, nil, nil, now, now.Add(time.Minute), "Office LAN",
			0, 0, 0, nil, "",
		))

	s, err := NewScheduleRepository(db).UpdateSchedule(context.Background(), id, UpdateScheduleInput{Name: &name})

	require.NoError(t, err)
	assert.Equal(t, now.Add(time.Minute), s.UpdatedAt)
	require.NoError(t, mock.ExpectationsWereMet())
}
