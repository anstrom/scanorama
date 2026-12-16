// Package services provides business logic for Scanorama operations.
// This file implements schedule management, including cron-expression
// validation and a NextRun helper.
package services

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/robfig/cron/v3"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// -- Repository interface --

// scheduleRepository is the DB-facing interface consumed by ScheduleService.
//
//nolint:dupl // interface mirrored by mockScheduleRepo in schedule_test.go; duplication is unavoidable
type scheduleRepository interface {
	ListSchedules(ctx context.Context, filters db.ScheduleFilters, offset, limit int) ([]*db.Schedule, int64, error)
	CreateSchedule(ctx context.Context, input db.CreateScheduleInput) (*db.Schedule, error)
	GetSchedule(ctx context.Context, id uuid.UUID) (*db.Schedule, error)
	UpdateSchedule(ctx context.Context, id uuid.UUID, input db.UpdateScheduleInput) (*db.Schedule, error)
	DeleteSchedule(ctx context.Context, id uuid.UUID) error
	EnableSchedule(ctx context.Context, id uuid.UUID) error
	DisableSchedule(ctx context.Context, id uuid.UUID) error
}

// -- Service --

// ScheduleService provides business logic for scheduled-job operations.
type ScheduleService struct {
	repo      scheduleRepository
	scheduler ScheduleReloader
	logger    *slog.Logger
}

// schedulerReloadTimeout bounds the scheduler reload that follows a write.
const schedulerReloadTimeout = 10 * time.Second

// ScheduleReloader is told when the stored schedules change. The running
// scheduler implements it.
type ScheduleReloader interface {
	Reload(ctx context.Context) error
}

// NewScheduleService creates a new ScheduleService backed by the given repository.
func NewScheduleService(repo scheduleRepository, logger *slog.Logger) *ScheduleService {
	return &ScheduleService{
		repo:   repo,
		logger: logger,
	}
}

// WithScheduler makes the service reload scheduler after every change to a
// schedule, so the change takes effect without a restart.
func (s *ScheduleService) WithScheduler(scheduler ScheduleReloader) *ScheduleService {
	s.scheduler = scheduler
	return s
}

// reloadScheduler asks the scheduler to pick up a change that has already
// been stored. A failure is logged and not returned: the change itself
// succeeded, and the next reload or restart applies it.
func (s *ScheduleService) reloadScheduler(ctx context.Context, id uuid.UUID) {
	if s.scheduler == nil {
		return
	}
	// The change is committed; a client that hangs up must not cancel the
	// reload. It is still bounded, so a stalled query cannot hold the request.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), schedulerReloadTimeout)
	defer cancel()
	if err := s.scheduler.Reload(ctx); err != nil {
		s.logger.Error("Failed to reload the scheduler after a schedule change",
			"schedule_id", id, "error", err)
	}
}

// -- Methods --

// ListSchedules retrieves schedules with optional filtering and pagination.
func (s *ScheduleService) ListSchedules(
	ctx context.Context,
	filters db.ScheduleFilters,
	offset, limit int,
) ([]*db.Schedule, int64, error) {
	return s.repo.ListSchedules(ctx, filters, offset, limit)
}

// CreateSchedule validates the cron expression and delegates creation to the
// repository.
func (s *ScheduleService) CreateSchedule(
	ctx context.Context,
	input db.CreateScheduleInput,
) (*db.Schedule, error) {
	if err := ValidateCronExpression(input.CronExpression); err != nil {
		return nil, err
	}
	schedule, err := s.repo.CreateSchedule(ctx, input)
	if err != nil {
		return nil, err
	}
	s.reloadScheduler(ctx, schedule.ID)
	return schedule, nil
}

// GetSchedule retrieves a single schedule by its ID.
func (s *ScheduleService) GetSchedule(ctx context.Context, id uuid.UUID) (*db.Schedule, error) {
	return s.repo.GetSchedule(ctx, id)
}

// UpdateSchedule validates the cron expression if it is being changed, then
// delegates the update to the repository.
func (s *ScheduleService) UpdateSchedule(
	ctx context.Context,
	id uuid.UUID,
	input db.UpdateScheduleInput,
) (*db.Schedule, error) {
	if input.CronExpression != nil {
		if err := ValidateCronExpression(*input.CronExpression); err != nil {
			return nil, err
		}
	}
	schedule, err := s.repo.UpdateSchedule(ctx, id, input)
	if err != nil {
		return nil, err
	}
	s.reloadScheduler(ctx, id)
	return schedule, nil
}

// DeleteSchedule removes a schedule by ID.
func (s *ScheduleService) DeleteSchedule(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.DeleteSchedule(ctx, id); err != nil {
		return err
	}
	s.reloadScheduler(ctx, id)
	return nil
}

// EnableSchedule enables a schedule so it will be picked up by the scheduler.
func (s *ScheduleService) EnableSchedule(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.EnableSchedule(ctx, id); err != nil {
		return err
	}
	s.reloadScheduler(ctx, id)
	return nil
}

// DisableSchedule prevents a schedule from being run by the scheduler.
func (s *ScheduleService) DisableSchedule(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.DisableSchedule(ctx, id); err != nil {
		return err
	}
	s.reloadScheduler(ctx, id)
	return nil
}

// NextRun returns the next time the schedule fires after the current UTC
// instant. It returns nil when the schedule is disabled, or when its cron
// expression has no next fire time.
func (s *ScheduleService) NextRun(ctx context.Context, id uuid.UUID) (*time.Time, error) {
	schedule, err := s.repo.GetSchedule(ctx, id)
	if err != nil {
		return nil, err
	}
	if !schedule.Enabled {
		return nil, nil
	}

	sched, err := cronParser.Parse(schedule.CronExpression)
	if err != nil {
		return nil, errors.NewScanError(
			errors.CodeValidation,
			fmt.Sprintf("failed to parse cron expression %q: %s", schedule.CronExpression, err.Error()),
		)
	}

	next := sched.Next(time.Now().UTC())
	if next.IsZero() {
		return nil, nil
	}
	return &next, nil
}

// -- Cron-expression validation --

// cronParser parses the standard 5-field cron expressions schedules use.
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// ValidateCronExpression checks that cronExpr is a non-empty, syntactically
// valid standard 5-field cron expression that fires at least once. An
// expression such as "0 0 30 2 *" (February 30) parses but never fires: the
// cron library gives up after five years and returns the zero time.
func ValidateCronExpression(cronExpr string) error {
	if cronExpr == "" {
		return errors.NewScanError(errors.CodeValidation, "cron expression is required")
	}
	sched, err := cronParser.Parse(cronExpr)
	if err != nil {
		return errors.NewScanError(
			errors.CodeValidation,
			fmt.Sprintf("invalid cron expression %q: %s", cronExpr, err.Error()),
		)
	}
	if sched.Next(time.Now().UTC()).IsZero() {
		return errors.NewScanError(
			errors.CodeValidation,
			fmt.Sprintf("cron expression %q never fires", cronExpr),
		)
	}
	return nil
}
