package services

import (
	"context"
	stderrors "errors"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// runningScheduler reloads like the real scheduler and records RunNow.
type runningScheduler struct {
	mockScheduleReloader
	ran []uuid.UUID
	err error
}

func (r *runningScheduler) RunNow(id uuid.UUID) error {
	r.ran = append(r.ran, id)
	return r.err
}

func scheduleRepoWith(schedule *db.Schedule, err error) *mockScheduleRepo {
	return &mockScheduleRepo{
		getScheduleFn: func(context.Context, uuid.UUID) (*db.Schedule, error) { return schedule, err },
	}
}

func TestScheduleService_RunSchedule(t *testing.T) {
	id := uuid.New()
	enabled := &db.Schedule{ID: id, Enabled: true}

	t.Run("starts an enabled schedule", func(t *testing.T) {
		sched := &runningScheduler{}
		svc := NewScheduleService(scheduleRepoWith(enabled, nil), slog.Default()).WithScheduler(sched)

		require.NoError(t, svc.RunSchedule(context.Background(), id))
		assert.Equal(t, []uuid.UUID{id}, sched.ran)
	})

	t.Run("unknown schedule is not found", func(t *testing.T) {
		sched := &runningScheduler{}
		notFound := errors.NewScanError(errors.CodeNotFound, "schedule not found")
		svc := NewScheduleService(scheduleRepoWith(nil, notFound), slog.Default()).WithScheduler(sched)

		err := svc.RunSchedule(context.Background(), id)
		assert.True(t, errors.IsNotFound(err))
		assert.Empty(t, sched.ran)
	})

	t.Run("disabled schedule is a conflict", func(t *testing.T) {
		sched := &runningScheduler{}
		svc := NewScheduleService(scheduleRepoWith(&db.Schedule{ID: id}, nil), slog.Default()).WithScheduler(sched)

		err := svc.RunSchedule(context.Background(), id)
		assert.True(t, errors.IsConflict(err))
		assert.Contains(t, err.Error(), "schedule is disabled; enable it to run it")
		assert.Empty(t, sched.ran)
	})

	t.Run("a refusal from the scheduler keeps its code", func(t *testing.T) {
		sched := &runningScheduler{err: errors.NewScanError(errors.CodeConflict, "schedule is already running")}
		svc := NewScheduleService(scheduleRepoWith(enabled, nil), slog.Default()).WithScheduler(sched)

		assert.True(t, errors.IsConflict(svc.RunSchedule(context.Background(), id)))
	})

	t.Run("no scheduler", func(t *testing.T) {
		svc := NewScheduleService(scheduleRepoWith(enabled, nil), slog.Default())

		assert.True(t, stderrors.Is(svc.RunSchedule(context.Background(), id), ErrSchedulerUnavailable))
	})

	t.Run("a scheduler that only reloads", func(t *testing.T) {
		svc := NewScheduleService(scheduleRepoWith(enabled, nil), slog.Default()).
			WithScheduler(&mockScheduleReloader{})

		assert.True(t, stderrors.Is(svc.RunSchedule(context.Background(), id), ErrSchedulerUnavailable))
	})
}
