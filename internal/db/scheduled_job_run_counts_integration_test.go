//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateScheduledJobRun_Counts covers #1461: every recorded run updates
// the schedule's status, duration, error and counters.
func TestUpdateScheduledJobRun_Counts(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewSchedulerRepository(database)

	id := uuid.New()
	require.NoError(t, repo.InsertScheduledJob(ctx, &ScheduledJob{
		ID: id, Name: "counted", Type: ScheduledJobTypeScan, CronExpression: "0 2 * * *",
		Config: JSONB(`{}`), Enabled: true, CreatedAt: time.Now(),
	}))

	type state struct {
		status                        *string
		durationMs                    *int
		lastError                     *string
		runs, successes, errors, fail int
	}
	read := func() state {
		var s state
		require.NoError(t, database.QueryRowContext(ctx, `
			SELECT last_run_status, last_run_duration_ms, last_error,
			       run_count, success_count, error_count, consecutive_failures
			FROM scheduled_jobs WHERE id = $1`, id).Scan(
			&s.status, &s.durationMs, &s.lastError, &s.runs, &s.successes, &s.errors, &s.fail))
		return s
	}
	record := func(status, errMsg string) {
		require.NoError(t, repo.UpdateScheduledJobRun(ctx, id, ScheduledJobRun{
			LastRun: time.Now(), NextRun: time.Now().Add(time.Hour), Status: status,
			Duration: 2500 * time.Millisecond, Error: errMsg,
		}))
	}

	fresh := read()
	assert.Equal(t, 0, fresh.runs)
	assert.Nil(t, fresh.status)

	record(ScheduledRunFailed, "boom")
	record(ScheduledRunFailed, "boom again")
	s := read()
	require.NotNil(t, s.status)
	assert.Equal(t, ScheduledRunFailed, *s.status)
	require.NotNil(t, s.lastError)
	assert.Equal(t, "boom again", *s.lastError)
	require.NotNil(t, s.durationMs)
	assert.Equal(t, 2500, *s.durationMs)
	assert.Equal(t, state{status: s.status, durationMs: s.durationMs, lastError: s.lastError,
		runs: 2, successes: 0, errors: 2, fail: 2}, s)

	// A skipped run counts as a run but keeps the failure streak.
	record(ScheduledRunSkipped, "")
	s = read()
	assert.Equal(t, ScheduledRunSkipped, *s.status)
	assert.Nil(t, s.lastError)
	assert.Equal(t, 3, s.runs)
	assert.Equal(t, 2, s.fail)

	record(ScheduledRunSuccess, "")
	s = read()
	assert.Equal(t, ScheduledRunSuccess, *s.status)
	assert.Equal(t, 4, s.runs)
	assert.Equal(t, 1, s.successes)
	assert.Equal(t, 2, s.errors)
	assert.Equal(t, 0, s.fail, "a success ends the failure streak")
}

// TestGetSchedule_ReturnsRunCounts: a schedule read back carries the counts,
// duration and error its runs recorded.
func TestGetSchedule_ReturnsRunCounts(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	id := uuid.New()
	require.NoError(t, NewSchedulerRepository(database).InsertScheduledJob(ctx, &ScheduledJob{
		ID: id, Name: "read-back", Type: ScheduledJobTypeScan, CronExpression: "0 2 * * *",
		Config: JSONB(`{}`), Enabled: true, CreatedAt: time.Now(),
	}))

	schedules := NewScheduleRepository(database)
	fresh, err := schedules.GetSchedule(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 0, fresh.RunCount)
	assert.Nil(t, fresh.LastRunDurationMs)
	assert.Empty(t, fresh.LastError)

	require.NoError(t, NewSchedulerRepository(database).UpdateScheduledJobRun(ctx, id, ScheduledJobRun{
		LastRun: time.Now(), Status: ScheduledRunFailed, Duration: 1200 * time.Millisecond, Error: "boom",
	}))
	got, err := schedules.GetSchedule(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 1, got.RunCount)
	assert.Equal(t, 0, got.SuccessCount)
	assert.Equal(t, 1, got.ErrorCount)
	require.NotNil(t, got.LastRunDurationMs)
	assert.Equal(t, 1200, *got.LastRunDurationMs)
	assert.Equal(t, "boom", got.LastError)
}
