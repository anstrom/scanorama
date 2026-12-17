package services

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// next_run is stored on every write that changes when a schedule fires, so
// sorting the list by next_run matches what each row shows.

func assertTopOfNextHour(t *testing.T, next *time.Time) {
	t.Helper()
	require.NotNil(t, next, "next_run is stored")
	assert.Zero(t, next.Minute())
	assert.True(t, next.After(time.Now()))
	assert.False(t, next.After(time.Now().Add(time.Hour)))
}

func TestCreateSchedule_StoresNextRun(t *testing.T) {
	var stored db.CreateScheduleInput
	repo := &mockScheduleRepo{
		createScheduleFn: func(_ context.Context, in db.CreateScheduleInput) (*db.Schedule, error) {
			stored = in
			return &db.Schedule{ID: uuid.New()}, nil
		},
	}
	svc := NewScheduleService(repo, slog.Default())

	_, err := svc.CreateSchedule(context.Background(),
		db.CreateScheduleInput{Name: "s", CronExpression: "0 * * * *", Enabled: true})
	require.NoError(t, err)
	assertTopOfNextHour(t, stored.NextRun)

	_, err = svc.CreateSchedule(context.Background(),
		db.CreateScheduleInput{Name: "s", CronExpression: "0 * * * *", Enabled: false})
	require.NoError(t, err)
	assert.Nil(t, stored.NextRun, "a disabled schedule has no next run")
}

func TestUpdateSchedule_StoresNextRunWhenTheCronChanges(t *testing.T) {
	var stored db.UpdateScheduleInput
	repo := &mockScheduleRepo{
		updateScheduleFn: func(_ context.Context, _ uuid.UUID, in db.UpdateScheduleInput) (*db.Schedule, error) {
			stored = in
			return &db.Schedule{}, nil
		},
	}
	svc := NewScheduleService(repo, slog.Default())

	cron := "0 * * * *"
	_, err := svc.UpdateSchedule(context.Background(), uuid.New(), db.UpdateScheduleInput{CronExpression: &cron})
	require.NoError(t, err)
	assertTopOfNextHour(t, stored.NextRun)

	name := "renamed"
	_, err = svc.UpdateSchedule(context.Background(), uuid.New(), db.UpdateScheduleInput{Name: &name})
	require.NoError(t, err)
	assert.Nil(t, stored.NextRun, "a write that leaves the cron alone leaves next_run alone")
}

func TestEnableSchedule_StoresNextRun(t *testing.T) {
	id := uuid.New()
	var stored *time.Time
	repo := &mockScheduleRepo{
		enableScheduleFn: func(context.Context, uuid.UUID) error { return nil },
		getScheduleFn: func(context.Context, uuid.UUID) (*db.Schedule, error) {
			return &db.Schedule{ID: id, Enabled: true, CronExpression: "0 * * * *"}, nil
		},
		updateScheduleFn: func(_ context.Context, got uuid.UUID, in db.UpdateScheduleInput) (*db.Schedule, error) {
			assert.Equal(t, id, got)
			stored = in.NextRun
			return &db.Schedule{}, nil
		},
	}
	svc := NewScheduleService(repo, slog.Default())

	require.NoError(t, svc.EnableSchedule(context.Background(), id))
	assertTopOfNextHour(t, stored)
}
