// Package db provides network and discovery-related database operations for scanorama.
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

// discoveryJobTestColumns are the columns returned by ListDiscoveryJobs / GetDiscoveryJob queries.
var discoveryJobTestColumns = []string{
	"id", "network_id", "network", "method", "started_at", "completed_at",
	"hosts_discovered", "hosts_responsive", "status", "created_at", "updated_at", "error_message", "unprivileged",
	"remote",
}

// ── ListDiscoveryJobs ─────────────────────────────────────────────────────────

func TestListDiscoveryJobs(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()

	t.Run("count query error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).WillReturnError(fmt.Errorf("count failed"))

		_, _, err := NewDiscoveryRepository(db).ListDiscoveryJobs(context.Background(), DiscoveryFilters{}, 0, 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "count discovery jobs")
	})

	t.Run("list query error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT`).WillReturnError(fmt.Errorf("list failed"))

		_, _, err := NewDiscoveryRepository(db).ListDiscoveryJobs(context.Background(), DiscoveryFilters{}, 0, 10)
		require.Error(t, err)
	})

	t.Run("empty result", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT`).
			WillReturnRows(sqlmock.NewRows(discoveryJobTestColumns))

		jobs, total, err := NewDiscoveryRepository(db).ListDiscoveryJobs(
			context.Background(), DiscoveryFilters{}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(0), total)
		assert.Empty(t, jobs)
	})

	t.Run("returns rows", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(discoveryJobTestColumns).AddRow(
				id, nil, nil, "tcp", nil, nil, 0, 0, "pending", now, now, nil, false, false,
			))

		jobs, total, err := NewDiscoveryRepository(db).ListDiscoveryJobs(
			context.Background(), DiscoveryFilters{}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, jobs, 1)
		assert.Equal(t, id, jobs[0].ID)
		assert.Equal(t, "tcp", jobs[0].Method)
		assert.Equal(t, "pending", jobs[0].Status)
	})
}

// ── CreateDiscoveryJob ────────────────────────────────────────────────────────

func TestCreateDiscoveryJob(t *testing.T) {
	validInput := CreateDiscoveryJobInput{
		Networks: []string{"10.0.0.0/8"},
		Method:   "tcp",
	}

	t.Run("empty networks returns validation error", func(t *testing.T) {
		db, _ := newMockDB(t)
		_, err := NewDiscoveryRepository(db).CreateDiscoveryJob(context.Background(), CreateDiscoveryJobInput{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "networks are required")
	})

	t.Run("db error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`INSERT INTO discovery_jobs`).
			WillReturnError(fmt.Errorf("insert failed"))

		_, err := NewDiscoveryRepository(db).CreateDiscoveryJob(context.Background(), validInput)
		require.Error(t, err)
	})

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		jobID := uuid.New()
		now := time.Now().UTC()
		mock.ExpectQuery(`INSERT INTO discovery_jobs`).
			WillReturnRows(sqlmock.NewRows(discoveryJobTestColumns).AddRow(
				jobID, nil, "10.0.0.0/8", "tcp", nil, nil, 0, 0, "pending", now, now, nil, false, false,
			))

		job, err := NewDiscoveryRepository(db).CreateDiscoveryJob(context.Background(), validInput)
		require.NoError(t, err)
		require.NotNil(t, job)
		assert.Equal(t, "pending", job.Status)
		assert.Equal(t, "tcp", job.Method)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// #1377: a job without a network_id is linked to the saved network with
	// the same CIDR; an explicit network_id wins.
	t.Run("links the saved network with the same CIDR", func(t *testing.T) {
		db, mock := newMockDB(t)
		networkID := uuid.New()
		now := time.Now().UTC()
		mock.ExpectQuery(`COALESCE\(\$2::uuid, \(SELECT id FROM networks WHERE cidr = \$3::cidr\)\)`).
			WithArgs(sqlmock.AnyArg(), nil, "10.0.0.0/8", "tcp", sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows(discoveryJobTestColumns).AddRow(
				uuid.New(), networkID, "10.0.0.0/8", "tcp", nil, nil, 0, 0, "pending", now, now, nil, false, false,
			))

		job, err := NewDiscoveryRepository(db).CreateDiscoveryJob(context.Background(), validInput)
		require.NoError(t, err)
		require.NotNil(t, job.NetworkID)
		assert.Equal(t, networkID, *job.NetworkID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("passes an explicit network_id", func(t *testing.T) {
		db, mock := newMockDB(t)
		networkID := uuid.New()
		now := time.Now().UTC()
		input := validInput
		input.NetworkID = &networkID
		expectJobNetwork(mock, networkID, "10.0.0.0/8", true)
		mock.ExpectQuery(`INSERT INTO discovery_jobs`).
			WithArgs(sqlmock.AnyArg(), &networkID, "10.0.0.0/8", "tcp", sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows(discoveryJobTestColumns).AddRow(
				uuid.New(), networkID, "10.0.0.0/8", "tcp", nil, nil, 0, 0, "pending", now, now, nil, false, false,
			))

		_, err := NewDiscoveryRepository(db).CreateDiscoveryJob(context.Background(), input)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func expectJobNetwork(mock sqlmock.Sqlmock, networkID uuid.UUID, network string, matches bool) {
	mock.ExpectQuery(`SELECT cidr::text, cidr = \$2::cidr FROM networks WHERE id = \$1`).
		WithArgs(networkID, network).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "matches"}).AddRow("10.0.0.0/8", matches))
}

// A client-supplied network_id must name an existing network with the job's
// CIDR (#1377 review).
func TestCreateDiscoveryJob_ChecksNetworkID(t *testing.T) {
	networkID := uuid.New()
	input := CreateDiscoveryJobInput{Networks: []string{"10.1.0.0/16"}, Method: "tcp", NetworkID: &networkID}

	t.Run("missing network is not found", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`FROM networks WHERE id = \$1`).WillReturnError(sql.ErrNoRows)

		_, err := NewDiscoveryRepository(db).CreateDiscoveryJob(context.Background(), input)
		require.Error(t, err)
		assert.True(t, errors.IsNotFound(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("network with another CIDR is a validation error", func(t *testing.T) {
		db, mock := newMockDB(t)
		expectJobNetwork(mock, networkID, "10.1.0.0/16", false)

		_, err := NewDiscoveryRepository(db).CreateDiscoveryJob(context.Background(), input)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeValidation))
		assert.Contains(t, err.Error(), "is network 10.0.0.0/8, not 10.1.0.0/16")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("lookup failure is a database error", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`FROM networks WHERE id = \$1`).WillReturnError(fmt.Errorf("connection reset"))

		_, err := NewDiscoveryRepository(db).CreateDiscoveryJob(context.Background(), input)
		require.Error(t, err)
		assert.False(t, errors.IsNotFound(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── GetDiscoveryJob ───────────────────────────────────────────────────────────

func TestGetDiscoveryJob(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnError(sql.ErrNoRows)

		_, err := NewDiscoveryRepository(db).GetDiscoveryJob(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("db error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnError(fmt.Errorf("db error"))

		_, err := NewDiscoveryRepository(db).GetDiscoveryJob(context.Background(), id)
		require.Error(t, err)
		assert.False(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(discoveryJobTestColumns).AddRow(
				id, nil, "10.0.0.0/8", "tcp", nil, nil, 0, 0, "failed", now, now.Add(time.Minute),
				"network unreachable", false, false,
			))

		job, err := NewDiscoveryRepository(db).GetDiscoveryJob(context.Background(), id)
		require.NoError(t, err)
		require.NotNil(t, job)
		assert.Equal(t, id, job.ID)
		require.NotNil(t, job.ErrorMessage)
		assert.Equal(t, "network unreachable", *job.ErrorMessage)
		assert.Equal(t, now.Add(time.Minute), job.UpdatedAt)
		assert.Equal(t, "tcp", job.Method)
		assert.Equal(t, "failed", job.Status)
	})
}

// ── DeleteDiscoveryJob ────────────────────────────────────────────────────────

func TestDeleteDiscoveryJob(t *testing.T) {
	id := uuid.New()

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`DELETE`).WillReturnResult(sqlmock.NewResult(1, 1))

		err := NewDiscoveryRepository(db).DeleteDiscoveryJob(context.Background(), id)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not found when zero rows affected", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`DELETE`).WillReturnResult(sqlmock.NewResult(0, 0))

		err := NewDiscoveryRepository(db).DeleteDiscoveryJob(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("db error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`DELETE`).WillReturnError(fmt.Errorf("delete failed"))

		err := NewDiscoveryRepository(db).DeleteDiscoveryJob(context.Background(), id)
		require.Error(t, err)
	})
}

// ── StartDiscoveryJob ─────────────────────────────────────────────────────────

func TestStartDiscoveryJob(t *testing.T) {
	id := uuid.New()

	t.Run("success claims the job without recording a start time", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`SET status = 'running'\s+WHERE id = \$1 AND status = 'pending'`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := NewDiscoveryRepository(db).StartDiscoveryJob(context.Background(), id)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not found when the job does not exist", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE discovery_jobs`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT status FROM discovery_jobs`).WillReturnError(sql.ErrNoRows)

		err := NewDiscoveryRepository(db).StartDiscoveryJob(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("conflict names the status of a job that is not pending", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE discovery_jobs`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT status FROM discovery_jobs`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("failed"))

		err := NewDiscoveryRepository(db).StartDiscoveryJob(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsConflict(err))
		assert.Contains(t, err.Error(), `"failed"`)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("status check error is not reported as not found", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE discovery_jobs`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT status FROM discovery_jobs`).WillReturnError(fmt.Errorf("connection reset"))

		err := NewDiscoveryRepository(db).StartDiscoveryJob(context.Background(), id)
		require.Error(t, err)
		assert.False(t, errors.IsNotFound(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE discovery_jobs`).WillReturnError(fmt.Errorf("update failed"))

		err := NewDiscoveryRepository(db).StartDiscoveryJob(context.Background(), id)
		require.Error(t, err)
	})
}

// ── StopDiscoveryJob ──────────────────────────────────────────────────────────

func TestStopDiscoveryJob(t *testing.T) {
	id := uuid.New()

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE discovery_jobs\s+SET status = 'failed', completed_at = NOW\(\), `+
			`error_message = NULLIF\(\$2, ''\)`).
			WithArgs(id, "stopped by user").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := NewDiscoveryRepository(db).StopDiscoveryJob(context.Background(), id, "stopped by user")
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not found when zero rows", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE discovery_jobs`).WillReturnResult(sqlmock.NewResult(0, 0))

		err := NewDiscoveryRepository(db).StopDiscoveryJob(context.Background(), id, "")
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("db error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE discovery_jobs`).WillReturnError(fmt.Errorf("update failed"))

		err := NewDiscoveryRepository(db).StopDiscoveryJob(context.Background(), id, "")
		require.Error(t, err)
	})
}
