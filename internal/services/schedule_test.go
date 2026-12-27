// Package services contains same-package unit tests for ScheduleService and
// ValidateCronExpression.
package services

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// ---------------------------------------------------------------------------
// Hand-rolled mock for scheduleRepository
// ---------------------------------------------------------------------------

type mockScheduleRepo struct {
	listSchedulesFn func(
		ctx context.Context, filters db.ScheduleFilters, offset, limit int,
	) ([]*db.Schedule, int64, error)
	createScheduleFn  func(ctx context.Context, input db.CreateScheduleInput) (*db.Schedule, error)
	getScheduleFn     func(ctx context.Context, id uuid.UUID) (*db.Schedule, error)
	updateScheduleFn  func(ctx context.Context, id uuid.UUID, input db.UpdateScheduleInput) (*db.Schedule, error)
	deleteScheduleFn  func(ctx context.Context, id uuid.UUID) error
	enableScheduleFn  func(ctx context.Context, id uuid.UUID) error
	disableScheduleFn func(ctx context.Context, id uuid.UUID) error
}

func (m *mockScheduleRepo) ListSchedules(
	ctx context.Context, filters db.ScheduleFilters, offset, limit int,
) ([]*db.Schedule, int64, error) {
	return m.listSchedulesFn(ctx, filters, offset, limit)
}

func (m *mockScheduleRepo) CreateSchedule(ctx context.Context, input db.CreateScheduleInput) (*db.Schedule, error) {
	return m.createScheduleFn(ctx, input)
}

func (m *mockScheduleRepo) GetSchedule(ctx context.Context, id uuid.UUID) (*db.Schedule, error) {
	return m.getScheduleFn(ctx, id)
}

func (m *mockScheduleRepo) UpdateSchedule(
	ctx context.Context, id uuid.UUID, input db.UpdateScheduleInput,
) (*db.Schedule, error) {
	return m.updateScheduleFn(ctx, id, input)
}

func (m *mockScheduleRepo) DeleteSchedule(ctx context.Context, id uuid.UUID) error {
	return m.deleteScheduleFn(ctx, id)
}

func (m *mockScheduleRepo) EnableSchedule(ctx context.Context, id uuid.UUID) error {
	return m.enableScheduleFn(ctx, id)
}

func (m *mockScheduleRepo) DisableSchedule(ctx context.Context, id uuid.UUID) error {
	return m.disableScheduleFn(ctx, id)
}

// ---------------------------------------------------------------------------
// ValidateCronExpression
// ---------------------------------------------------------------------------

func TestValidateCronExpression_Empty_Error(t *testing.T) {
	err := ValidateCronExpression("")

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "expected CodeValidation, got %v", err)
}

func TestValidateCronExpression_Invalid_Error(t *testing.T) {
	err := ValidateCronExpression("not-a-cron")

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "expected CodeValidation, got %v", err)
}

func TestValidateCronExpression_Valid_Nil(t *testing.T) {
	// "0 * * * *" — fire at minute 0 of every hour, a well-formed 5-field expression.
	err := ValidateCronExpression("0 * * * *")

	assert.NoError(t, err)
}

func TestValidateCronExpression_NeverFires_Error(t *testing.T) {
	for _, expr := range []string{"0 0 30 2 *", "0 0 31 4 *"} { // February 30, April 31
		err := ValidateCronExpression(expr)
		require.Error(t, err, expr)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
		assert.Contains(t, err.Error(), "never fires")
	}
}

func TestValidateCronExpression_LeapDay_Nil(t *testing.T) {
	// February 29 fires only in leap years, within the cron library's horizon.
	assert.NoError(t, ValidateCronExpression("0 0 29 2 *"))
}

// ---------------------------------------------------------------------------
// NewScheduleService
// ---------------------------------------------------------------------------

func TestNewScheduleService(t *testing.T) {
	repo := &mockScheduleRepo{}
	svc := NewScheduleService(repo, slog.Default())
	require.NotNil(t, svc)
}

// ---------------------------------------------------------------------------
// ListSchedules
// ---------------------------------------------------------------------------

func TestListSchedules_Delegates(t *testing.T) {
	ctx := context.Background()
	wantSchedules := []*db.Schedule{
		{ID: uuid.New(), Name: "nightly-scan", CronExpression: "0 2 * * *"},
		{ID: uuid.New(), Name: "hourly-discovery", CronExpression: "0 * * * *"},
	}
	wantTotal := int64(2)
	enabledOnly := true
	filters := db.ScheduleFilters{Enabled: &enabledOnly, JobType: db.ScheduledJobTypeScan}

	var gotFilters db.ScheduleFilters
	var gotOffset, gotLimit int

	repo := &mockScheduleRepo{
		listSchedulesFn: func(
			ctx context.Context, f db.ScheduleFilters, offset, limit int,
		) ([]*db.Schedule, int64, error) {
			gotFilters = f
			gotOffset = offset
			gotLimit = limit
			return wantSchedules, wantTotal, nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	got, total, err := svc.ListSchedules(ctx, filters, 0, 10)

	require.NoError(t, err)
	assert.Equal(t, wantSchedules, got)
	assert.Equal(t, wantTotal, total)
	assert.Equal(t, filters, gotFilters)
	assert.Equal(t, 0, gotOffset)
	assert.Equal(t, 10, gotLimit)
}

// ---------------------------------------------------------------------------
// CreateSchedule
// ---------------------------------------------------------------------------

func TestCreateSchedule_InvalidCron_Error(t *testing.T) {
	ctx := context.Background()

	// createScheduleFn intentionally left nil — must not be called.
	repo := &mockScheduleRepo{}
	svc := NewScheduleService(repo, slog.Default())

	input := db.CreateScheduleInput{
		Name:           "bad-schedule",
		CronExpression: "every monday at noon",
	}

	got, err := svc.CreateSchedule(ctx, input)

	require.Error(t, err)
	assert.Nil(t, got)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "expected CodeValidation, got %v", err)
}

func TestCreateSchedule_Valid_DelegatesToRepo(t *testing.T) {
	ctx := context.Background()
	input := db.CreateScheduleInput{
		Name:           "hourly-scan",
		JobType:        db.ScheduledJobTypeScan,
		CronExpression: "0 * * * *",
		Enabled:        true,
	}
	want := &db.Schedule{ID: uuid.New(), Name: "hourly-scan", CronExpression: "0 * * * *"}

	var gotInput db.CreateScheduleInput
	repo := &mockScheduleRepo{
		createScheduleFn: func(ctx context.Context, in db.CreateScheduleInput) (*db.Schedule, error) {
			gotInput = in
			return want, nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	got, err := svc.CreateSchedule(ctx, input)

	require.NoError(t, err)
	assert.Equal(t, want, got)
	// The service adds the first run; the rest is passed through unchanged.
	assert.NotNil(t, gotInput.NextRun)
	gotInput.NextRun = input.NextRun
	assert.Equal(t, input, gotInput)
}

// ---------------------------------------------------------------------------
// GetSchedule
// ---------------------------------------------------------------------------

func TestGetSchedule_Delegates(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	want := &db.Schedule{ID: id, Name: "daily-discovery", CronExpression: "0 3 * * *"}

	var gotID uuid.UUID
	repo := &mockScheduleRepo{
		getScheduleFn: func(ctx context.Context, in uuid.UUID) (*db.Schedule, error) {
			gotID = in
			return want, nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	got, err := svc.GetSchedule(ctx, id)

	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, id, gotID)
}

// ---------------------------------------------------------------------------
// UpdateSchedule
// ---------------------------------------------------------------------------

func TestUpdateSchedule_NilCronExpression_SkipsValidation(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	enabled := false
	// CronExpression is nil — the service must skip cron validation entirely.
	input := db.UpdateScheduleInput{Enabled: &enabled}
	want := &db.Schedule{ID: id, Enabled: false}

	var gotID uuid.UUID
	var gotInput db.UpdateScheduleInput
	repo := &mockScheduleRepo{
		updateScheduleFn: func(ctx context.Context, in uuid.UUID, inp db.UpdateScheduleInput) (*db.Schedule, error) {
			gotID = in
			gotInput = inp
			return want, nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	got, err := svc.UpdateSchedule(ctx, id, input)

	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, id, gotID)
	assert.Equal(t, input, gotInput)
}

func TestUpdateSchedule_NonNilInvalidCron_Error(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	badCron := "every tuesday"
	input := db.UpdateScheduleInput{CronExpression: &badCron}

	// updateScheduleFn intentionally left nil — must not be called.
	repo := &mockScheduleRepo{}
	svc := NewScheduleService(repo, slog.Default())

	got, err := svc.UpdateSchedule(ctx, id, input)

	require.Error(t, err)
	assert.Nil(t, got)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "expected CodeValidation, got %v", err)
}

func TestUpdateSchedule_NonNilValidCron_Delegates(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	newCron := "30 6 * * 1" // every Monday at 06:30
	input := db.UpdateScheduleInput{CronExpression: &newCron}
	want := &db.Schedule{ID: id, CronExpression: newCron}

	var gotID uuid.UUID
	var gotInput db.UpdateScheduleInput
	repo := &mockScheduleRepo{
		updateScheduleFn: func(ctx context.Context, in uuid.UUID, inp db.UpdateScheduleInput) (*db.Schedule, error) {
			gotID = in
			gotInput = inp
			return want, nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	got, err := svc.UpdateSchedule(ctx, id, input)

	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, id, gotID)
	// A new cron expression stores its next run; the rest is passed through.
	assert.NotNil(t, gotInput.NextRun)
	gotInput.NextRun = input.NextRun
	assert.Equal(t, input, gotInput)
}

// ---------------------------------------------------------------------------
// DeleteSchedule
// ---------------------------------------------------------------------------

func TestDeleteSchedule_Delegates(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	called := false

	repo := &mockScheduleRepo{
		deleteScheduleFn: func(ctx context.Context, in uuid.UUID) error {
			called = true
			assert.Equal(t, id, in)
			return nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	err := svc.DeleteSchedule(ctx, id)

	require.NoError(t, err)
	assert.True(t, called, "expected DeleteSchedule to be called on the repository")
}

// ---------------------------------------------------------------------------
// EnableSchedule
// ---------------------------------------------------------------------------

func TestEnableSchedule_Delegates(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	called := false

	repo := &mockScheduleRepo{
		enableScheduleFn: func(ctx context.Context, in uuid.UUID) error {
			called = true
			assert.Equal(t, id, in)
			return nil
		},
		getScheduleFn: func(context.Context, uuid.UUID) (*db.Schedule, error) {
			return &db.Schedule{ID: id, Enabled: true, CronExpression: "0 * * * *"}, nil
		},
		updateScheduleFn: func(context.Context, uuid.UUID, db.UpdateScheduleInput) (*db.Schedule, error) {
			return &db.Schedule{}, nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	err := svc.EnableSchedule(ctx, id)

	require.NoError(t, err)
	assert.True(t, called, "expected EnableSchedule to be called on the repository")
}

// ---------------------------------------------------------------------------
// DisableSchedule
// ---------------------------------------------------------------------------

func TestDisableSchedule_Delegates(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	called := false

	repo := &mockScheduleRepo{
		disableScheduleFn: func(ctx context.Context, in uuid.UUID) error {
			called = true
			assert.Equal(t, id, in)
			return nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	err := svc.DisableSchedule(ctx, id)

	require.NoError(t, err)
	assert.True(t, called, "expected DisableSchedule to be called on the repository")
}

// ---------------------------------------------------------------------------
// NextRun
// ---------------------------------------------------------------------------

func TestNextRun_GetScheduleError_Error(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	repoErr := fmt.Errorf("schedule not found")

	repo := &mockScheduleRepo{
		getScheduleFn: func(ctx context.Context, in uuid.UUID) (*db.Schedule, error) {
			return nil, repoErr
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	got, err := svc.NextRun(ctx, id)

	require.Error(t, err)
	assert.Equal(t, repoErr, err)
	assert.Nil(t, got, "expected no time on error")
}

func TestNextRun_InvalidCronInDB_Error(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()

	// A schedule that somehow ended up in the DB with a malformed cron expression.
	schedule := &db.Schedule{
		ID:             id,
		Name:           "broken-schedule",
		CronExpression: "not valid cron at all",
		Enabled:        true,
	}

	repo := &mockScheduleRepo{
		getScheduleFn: func(ctx context.Context, in uuid.UUID) (*db.Schedule, error) {
			return schedule, nil
		},
	}

	svc := NewScheduleService(repo, slog.Default())
	got, err := svc.NextRun(ctx, id)

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "expected CodeValidation, got %v", err)
	assert.Nil(t, got, "expected no time on error")
}

func TestNextRun_Valid_ReturnsFutureTime(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()

	// "0 * * * *" fires at the top of every hour — always at least a second away.
	schedule := &db.Schedule{
		ID:             id,
		Name:           "hourly-scan",
		CronExpression: "0 * * * *",
		Enabled:        true,
	}

	repo := &mockScheduleRepo{
		getScheduleFn: func(ctx context.Context, in uuid.UUID) (*db.Schedule, error) {
			return schedule, nil
		},
	}

	before := time.Now()

	svc := NewScheduleService(repo, slog.Default())
	got, err := svc.NextRun(ctx, id)

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.After(before), "NextRun result %v should be after the test start time %v", got, before)
}

func TestNextRun_NilWithoutNextFireTime(t *testing.T) {
	tests := []struct {
		name     string
		schedule *db.Schedule
	}{
		{"disabled schedule", &db.Schedule{CronExpression: "0 * * * *", Enabled: false}},
		// February 30 parses but never fires.
		{"cron that never fires", &db.Schedule{CronExpression: "0 0 30 2 *", Enabled: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &mockScheduleRepo{
				getScheduleFn: func(context.Context, uuid.UUID) (*db.Schedule, error) {
					return tt.schedule, nil
				},
			}
			got, err := NewScheduleService(repo, slog.Default()).NextRun(context.Background(), uuid.New())
			require.NoError(t, err)
			assert.Nil(t, got)
		})
	}
}

// ---------------------------------------------------------------------------
// ValidateReferences
// ---------------------------------------------------------------------------

type fakeNetworkLookup struct {
	err  error
	cidr string
}

func (f fakeNetworkLookup) GetNetwork(_ context.Context, id uuid.UUID) (*db.Network, error) {
	if f.err != nil {
		return nil, f.err
	}
	network := &db.Network{ID: id}
	if f.cidr != "" {
		return network, network.CIDR.Scan(f.cidr)
	}
	return network, nil
}

type fakeProfileLookup struct {
	err    error
	called *bool
}

func (f fakeProfileLookup) GetProfile(_ context.Context, id string) (*db.ScanProfile, error) {
	if f.called != nil {
		*f.called = true
	}
	if f.err != nil {
		return nil, f.err
	}
	return &db.ScanProfile{ID: id}, nil
}

func TestValidateReferences(t *testing.T) {
	networkID := uuid.New()
	dbErr := fmt.Errorf("connection refused")
	tests := []struct {
		name        string
		networkErr  error
		profileErr  error
		profileID   string
		skipNetwork bool // pass uuid.Nil
		wantCode    bool // a validation error
		wantErr     error
	}{
		{name: "both exist", profileID: "linux-server"},
		{name: "no profile named"},
		{
			name:       "auto profile is not looked up",
			profileID:  "auto",
			profileErr: errors.ErrNotFoundWithID("profile", "auto"),
		},
		{name: "nil network is not looked up", skipNetwork: true, networkErr: dbErr, profileID: "p"},
		{
			name:       "unknown network",
			networkErr: errors.ErrNotFoundWithID("network", networkID.String()),
			wantCode:   true,
		},
		{
			name:       "unknown profile",
			profileID:  "nope",
			profileErr: errors.ErrNotFoundWithID("profile", "nope"),
			wantCode:   true,
		},
		{name: "network lookup fails", networkErr: dbErr, wantErr: dbErr},
		{name: "profile lookup fails", profileID: "p", profileErr: dbErr, wantErr: dbErr},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewScheduleService(&mockScheduleRepo{}, slog.Default()).WithReferences(
				fakeNetworkLookup{err: tt.networkErr}, fakeProfileLookup{err: tt.profileErr})
			id := networkID
			if tt.skipNetwork {
				id = uuid.Nil
			}
			err := svc.ValidateReferences(context.Background(), id, tt.profileID, true)
			switch {
			case tt.wantCode:
				require.Error(t, err)
				assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
			case tt.wantErr != nil:
				require.ErrorIs(t, err, tt.wantErr)
				assert.False(t, errors.IsCode(err, errors.CodeValidation))
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateReferences_SkipsProfileLookupWhenEmpty(t *testing.T) {
	called := false
	svc := NewScheduleService(&mockScheduleRepo{}, slog.Default()).WithReferences(
		fakeNetworkLookup{}, fakeProfileLookup{called: &called})
	require.NoError(t, svc.ValidateReferences(context.Background(), uuid.New(), "", true))
	assert.False(t, called)
}

// ---------------------------------------------------------------------------
// Scheduler reload
// ---------------------------------------------------------------------------

type mockScheduleReloader struct {
	calls    int
	err      error
	ctx      context.Context
	canceled bool // whether ctx was already canceled when Reload ran
}

func (m *mockScheduleReloader) Reload(ctx context.Context) error {
	m.calls++
	m.ctx = ctx
	m.canceled = ctx.Err() != nil
	return m.err
}

// reloadRepo returns a repository whose every write succeeds, or fails with
// writeErr when it is set.
func reloadRepo(writeErr error) *mockScheduleRepo {
	schedule := &db.Schedule{ID: uuid.New()}
	return &mockScheduleRepo{
		createScheduleFn: func(context.Context, db.CreateScheduleInput) (*db.Schedule, error) {
			if writeErr != nil {
				return nil, writeErr
			}
			return schedule, nil
		},
		updateScheduleFn: func(context.Context, uuid.UUID, db.UpdateScheduleInput) (*db.Schedule, error) {
			if writeErr != nil {
				return nil, writeErr
			}
			return schedule, nil
		},
		getScheduleFn: func(context.Context, uuid.UUID) (*db.Schedule, error) {
			return &db.Schedule{ID: schedule.ID, Enabled: true, CronExpression: "0 * * * *"}, nil
		},
		deleteScheduleFn:  func(context.Context, uuid.UUID) error { return writeErr },
		enableScheduleFn:  func(context.Context, uuid.UUID) error { return writeErr },
		disableScheduleFn: func(context.Context, uuid.UUID) error { return writeErr },
	}
}

// scheduleWrites lists every ScheduleService method that changes a schedule.
func scheduleWrites(svc *ScheduleService) map[string]func(context.Context) error {
	id := uuid.New()
	return map[string]func(context.Context) error{
		"create": func(ctx context.Context) error {
			_, err := svc.CreateSchedule(ctx, db.CreateScheduleInput{Name: "s", CronExpression: "0 * * * *"})
			return err
		},
		"update": func(ctx context.Context) error {
			_, err := svc.UpdateSchedule(ctx, id, db.UpdateScheduleInput{})
			return err
		},
		"delete":  func(ctx context.Context) error { return svc.DeleteSchedule(ctx, id) },
		"enable":  func(ctx context.Context) error { return svc.EnableSchedule(ctx, id) },
		"disable": func(ctx context.Context) error { return svc.DisableSchedule(ctx, id) },
	}
}

func TestScheduleService_ReloadsSchedulerAfterEveryWrite(t *testing.T) {
	for name := range scheduleWrites(nil) {
		t.Run(name, func(t *testing.T) {
			reloader := &mockScheduleReloader{}
			svc := NewScheduleService(reloadRepo(nil), slog.Default()).WithScheduler(reloader)

			// The client has already hung up; the reload must still run.
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.NoError(t, scheduleWrites(svc)[name](ctx))
			require.Equal(t, 1, reloader.calls)
			assert.False(t, reloader.canceled, "the reload must not inherit the request's cancellation")
			deadline, bounded := reloader.ctx.Deadline()
			require.True(t, bounded, "the reload must not be able to hold the request forever")
			assert.WithinDuration(t, time.Now().Add(schedulerReloadTimeout), deadline, time.Second)
		})
	}
}

func TestScheduleService_FailedWriteDoesNotReload(t *testing.T) {
	writeErr := fmt.Errorf("db down")
	for name := range scheduleWrites(nil) {
		t.Run(name, func(t *testing.T) {
			reloader := &mockScheduleReloader{}
			svc := NewScheduleService(reloadRepo(writeErr), slog.Default()).WithScheduler(reloader)

			require.ErrorIs(t, scheduleWrites(svc)[name](context.Background()), writeErr)
			assert.Zero(t, reloader.calls)
		})
	}
}

func TestScheduleService_ReloadFailureDoesNotFailTheWrite(t *testing.T) {
	for name := range scheduleWrites(nil) {
		t.Run(name, func(t *testing.T) {
			reloader := &mockScheduleReloader{err: fmt.Errorf("scheduler unavailable")}
			svc := NewScheduleService(reloadRepo(nil), slog.Default()).WithScheduler(reloader)

			require.NoError(t, scheduleWrites(svc)[name](context.Background()))
			assert.Equal(t, 1, reloader.calls)
		})
	}
}

func TestScheduleService_WithoutSchedulerStillWrites(t *testing.T) {
	svc := NewScheduleService(reloadRepo(nil), slog.Default())
	for name, write := range scheduleWrites(svc) {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, write(context.Background()))
		})
	}
}

func TestPreviewCronExpression(t *testing.T) {
	after := time.Date(2026, time.January, 1, 1, 0, 0, 0, time.FixedZone("UTC+2", 7200))
	next, err := PreviewCronExpression("0 2 * * *", after)
	if err != nil || !next.Equal(after.Add(time.Hour)) {
		t.Fatalf("preview = %v, %v", next, err)
	}
	for _, expr := range []string{"invalid", "0 0 30 2 *"} {
		if _, err := PreviewCronExpression(expr, after); err == nil {
			t.Errorf("accepted %q", expr)
		}
	}
}

func TestPreviewCronSpringForward(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Oslo")
	require.NoError(t, err)
	before := time.Date(2026, time.March, 29, 0, 0, 0, 0, loc)
	next, err := PreviewCronExpression("30 2 * * *", before)
	require.NoError(t, err)
	// The local clock skips 02:30 on the 29th.
	assert.Equal(t, time.Date(2026, time.March, 30, 2, 30, 0, 0, loc), next)
}

func TestPreviewCronRejectsDescriptors(t *testing.T) {
	for _, expr := range []string{"@daily", "@every 5m", " @hourly"} {
		_, err := PreviewCronExpression(expr, time.Now())
		require.Error(t, err, expr)
		assert.Contains(t, err.Error(), "descriptors")
	}
	assert.Error(t, ValidateCronExpression("@daily"))
}

func TestPreviewCronEmptyExpression(t *testing.T) {
	_, err := PreviewCronExpression("", time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "required")
}

func TestUpcomingRuns(t *testing.T) {
	after := time.Date(2026, time.January, 1, 1, 0, 0, 0, time.UTC)
	runs, err := UpcomingRuns("TZ=UTC 0 2 * * *", after, PreviewRunCount)
	require.NoError(t, err)
	require.Len(t, runs, PreviewRunCount)
	for i, run := range runs {
		assert.Equal(t, time.Date(2026, time.January, 1+i, 2, 0, 0, 0, time.UTC), run)
	}
	_, err = UpcomingRuns("invalid", after, PreviewRunCount)
	assert.Error(t, err)
	runs, err = UpcomingRuns("0 0 30 2 *", after, PreviewRunCount)
	require.NoError(t, err)
	assert.Empty(t, runs)
}

func TestUpcomingRunsDSTFallBack(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Oslo")
	require.NoError(t, err)
	// Clocks go back at 03:00 CEST on 2026-10-25, so 02:30 happens twice.
	before := time.Date(2026, time.October, 24, 12, 0, 0, 0, loc)
	runs, err := UpcomingRuns("TZ=Europe/Oslo 30 2 * * *", before, 3)
	require.NoError(t, err)
	require.Len(t, runs, 3)
	// The scheduler's library fires on both 02:30s, an hour apart, then
	// resumes daily. The preview must show what the scheduler will do.
	assert.Equal(t, "2026-10-25 02:30 +0200", runs[0].In(loc).Format("2006-01-02 15:04 -0700"))
	assert.Equal(t, "2026-10-25 02:30 +0100", runs[1].In(loc).Format("2006-01-02 15:04 -0700"))
	assert.Equal(t, time.Hour, runs[1].Sub(runs[0]))
	assert.Equal(t, "2026-10-26 02:30 +0100", runs[2].In(loc).Format("2006-01-02 15:04 -0700"))
	assert.Equal(t, "Europe/Oslo", RunTimezone(runs[0]))

	hourly, err := UpcomingRuns("TZ=Europe/Oslo 0 * * * *", time.Date(2026, time.October, 25, 0, 30, 0, 0, time.UTC), 6)
	require.NoError(t, err)
	for i := 1; i < len(hourly); i++ {
		assert.True(t, hourly[i].After(hourly[i-1]), "runs must strictly increase")
	}
}

func TestResolveSchedulerZone(t *testing.T) {
	oslo, err := time.LoadLocation("Europe/Oslo")
	require.NoError(t, err)
	now := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)
	osloPath := "/usr/share/zoneinfo/Europe/Oslo"
	kolkata := time.FixedZone("IST", 5*3600+1800)
	for name, tc := range map[string]struct {
		tz, link string
		set      bool
		local    *time.Location
		want     string
	}{
		"TZ names a zone":             {tz: "Europe/Oslo", set: true, local: oslo, want: "Europe/Oslo"},
		"TZ with colon":               {tz: ":Europe/Oslo", set: true, local: oslo, want: "Europe/Oslo"},
		"TZ absolute zoneinfo path":   {tz: osloPath, set: true, local: oslo, want: "Europe/Oslo"},
		"TZ set but empty is UTC":     {tz: "", set: true, local: time.UTC, want: "UTC"},
		"TZ unknown is UTC":           {tz: "Not/AZone", set: true, local: time.UTC, want: "UTC"},
		"TZ wins over localtime link": {tz: "", set: true, link: osloPath, local: time.UTC, want: "UTC"},
		"link used when TZ unset":     {link: osloPath, local: oslo, want: "Europe/Oslo"},
		"link disagrees with local":   {link: osloPath, local: time.UTC, want: "UTC"},
		"nothing configured":          {local: time.UTC, want: "UTC"},
		"whole-hour fixed zone":       {local: time.FixedZone("X", 2*3600), want: "Etc/GMT-2"},
		"half-hour fixed zone":        {local: kolkata, want: "+05:30"},
		"negative whole hour":         {local: time.FixedZone("X", -5*3600), want: "Etc/GMT+5"},
		"abbreviation is never sent":  {tz: "CEST", set: true, local: oslo, want: "Etc/GMT-2"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, resolveSchedulerZone(tc.tz, tc.set, tc.link, tc.local, now))
		})
	}
}

func TestExprLocation(t *testing.T) {
	assert.Equal(t, "Europe/Oslo", ExprLocation("TZ=Europe/Oslo 0 2 * * *").String())
	assert.Equal(t, "Asia/Tokyo", ExprLocation("CRON_TZ=Asia/Tokyo 0 2 * * *").String())
	assert.Nil(t, ExprLocation("0 2 * * *"))
}

func TestValidateReferencesIPv6ScanOnly(t *testing.T) {
	const cidr = "2001:db8::/64"
	svc := NewScheduleService(&mockScheduleRepo{}, slog.Default()).WithReferences(fakeNetworkLookup{cidr: cidr}, nil)
	id := uuid.New()
	require.ErrorContains(t, svc.ValidateReferences(t.Context(), id, "", true), cidr)
	require.NoError(t, svc.ValidateReferences(t.Context(), id, "", false))
}
