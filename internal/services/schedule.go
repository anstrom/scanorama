// Package services provides business logic for Scanorama operations.
// This file implements schedule management, including cron-expression
// validation and a NextRun helper.
package services

import (
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"strings"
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

// ScheduleNetworkLookup finds the network a schedule targets.
type ScheduleNetworkLookup interface {
	GetNetwork(ctx context.Context, id uuid.UUID) (*db.Network, error)
}

// ScheduleProfileLookup finds the scan profile a schedule uses.
type ScheduleProfileLookup interface {
	GetProfile(ctx context.Context, id string) (*db.ScanProfile, error)
}

// ScheduleService provides business logic for scheduled-job operations.
type ScheduleService struct {
	repo      scheduleRepository
	scheduler ScheduleReloader
	networks  ScheduleNetworkLookup
	profiles  ScheduleProfileLookup
	logger    *slog.Logger
}

// schedulerReloadTimeout bounds the scheduler reload that follows a write.
const schedulerReloadTimeout = 10 * time.Second

// ScheduleReloader is told when the stored schedules change. The running
// scheduler implements it.
type ScheduleReloader interface {
	Reload(ctx context.Context) error
}

// ScheduleRunner starts one run of a schedule's job right away. The running
// scheduler implements it; its refusals carry CodeConflict.
type ScheduleRunner interface {
	RunNow(id uuid.UUID) error
}

// ErrSchedulerUnavailable means no running scheduler can start a schedule.
var ErrSchedulerUnavailable = stderrors.New("the scheduler is not running")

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

// WithReferences makes ValidateReferences check that the network and profile
// a schedule names exist.
func (s *ScheduleService) WithReferences(
	networks ScheduleNetworkLookup, profiles ScheduleProfileLookup,
) *ScheduleService {
	s.networks = networks
	s.profiles = profiles
	return s
}

// AutoProfileID is the profile_id that has the scheduler pick a profile for
// each host, as an empty one does.
const AutoProfileID = "auto"

// ValidateReferences checks that the network and the scan profile a schedule
// names exist. A missing one is a validation error, so the schedule is
// rejected when it is written rather than failing each time it fires. The
// network is not checked when networkID is uuid.Nil, nor the profile when
// profileID is empty or AutoProfileID.
func (s *ScheduleService) ValidateReferences(ctx context.Context, networkID uuid.UUID, profileID string) error {
	if networkID != uuid.Nil && s.networks != nil {
		if _, err := s.networks.GetNetwork(ctx, networkID); err != nil {
			if errors.IsNotFound(err) {
				return errors.NewScanError(errors.CodeValidation,
					fmt.Sprintf("network %s does not exist", networkID))
			}
			return fmt.Errorf("failed to look up network %s: %w", networkID, err)
		}
	}
	if profileID != "" && profileID != AutoProfileID && s.profiles != nil {
		if _, err := s.profiles.GetProfile(ctx, profileID); err != nil {
			if errors.IsNotFound(err) {
				return errors.NewScanError(errors.CodeValidation,
					fmt.Sprintf("profile %q does not exist", profileID))
			}
			return fmt.Errorf("failed to look up profile %q: %w", profileID, err)
		}
	}
	return nil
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
	if input.Enabled {
		input.NextRun = nextRunFrom(input.CronExpression)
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

// RunSchedule starts one run of an enabled schedule right away, outside its
// cron schedule, with its stored settings. It returns once the run has
// started. A disabled schedule is a conflict, as is one the scheduler refuses
// (already running, or not loaded yet).
func (s *ScheduleService) RunSchedule(ctx context.Context, id uuid.UUID) error {
	schedule, err := s.repo.GetSchedule(ctx, id)
	if err != nil {
		return err
	}
	if !schedule.Enabled {
		return errors.NewScanError(errors.CodeConflict, "schedule is disabled; enable it to run it")
	}
	runner, ok := s.scheduler.(ScheduleRunner)
	if !ok {
		return ErrSchedulerUnavailable
	}
	if err := runner.RunNow(id); err != nil {
		return fmt.Errorf("failed to run schedule %s: %w", id, err)
	}
	return nil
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
		input.NextRun = nextRunFrom(*input.CronExpression)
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
	s.storeNextRun(ctx, id)
	s.reloadScheduler(ctx, id)
	return nil
}

// storeNextRun stores when a just-enabled schedule fires next: the value kept
// while it was disabled is stale. A failure is logged and not returned: the
// schedule is enabled, and its response computes next_run anyway.
func (s *ScheduleService) storeNextRun(ctx context.Context, id uuid.UUID) {
	schedule, err := s.repo.GetSchedule(ctx, id)
	if err != nil {
		s.logger.Warn("Failed to read schedule to store its next run", "schedule_id", id, "error", err)
		return
	}
	next := nextRunFrom(schedule.CronExpression)
	if next == nil {
		return
	}
	if _, err := s.repo.UpdateSchedule(ctx, id, db.UpdateScheduleInput{NextRun: next}); err != nil {
		s.logger.Warn("Failed to store schedule's next run", "schedule_id", id, "error", err)
	}
}

// nextRunFrom is when cronExpr next fires from now, in UTC, or nil when it
// cannot be parsed or never fires.
func nextRunFrom(cronExpr string) *time.Time {
	next, err := NextRunAfter(cronExpr, time.Now())
	if err != nil || next == nil {
		return nil
	}
	utc := next.UTC()
	return &utc
}

// DisableSchedule prevents a schedule from being run by the scheduler.
func (s *ScheduleService) DisableSchedule(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.DisableSchedule(ctx, id); err != nil {
		return err
	}
	s.reloadScheduler(ctx, id)
	return nil
}

// NextRun returns the next time the schedule fires in the scheduler timezone.
// It returns nil when the schedule is disabled, or when its cron
// expression has no next fire time.
func (s *ScheduleService) NextRun(ctx context.Context, id uuid.UUID) (*time.Time, error) {
	schedule, err := s.repo.GetSchedule(ctx, id)
	if err != nil {
		return nil, err
	}
	if !schedule.Enabled {
		return nil, nil
	}

	next, err := NextRunAfter(schedule.CronExpression, time.Now())
	if err != nil {
		return nil, errors.NewScanError(
			errors.CodeValidation,
			fmt.Sprintf("failed to parse cron expression %q: %s", schedule.CronExpression, err.Error()),
		)
	}
	return next, nil
}

// NextRunAfter returns when cronExpr next fires after t, or nil when it never
// does.
func NextRunAfter(cronExpr string, t time.Time) (*time.Time, error) {
	sched, err := parseSchedule(cronExpr)
	if err != nil {
		return nil, err
	}
	next := sched.Next(t)
	if next.IsZero() {
		return nil, nil
	}
	return &next, nil
}

// -- Cron-expression validation --

// cronParser parses the standard 5-field cron expressions schedules use.
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// parseSchedule guards incomplete timezone prefixes while a user is typing.
// robfig/cron slices up to the first space before validating the field count.
func parseSchedule(expr string) (cron.Schedule, error) {
	if strings.HasPrefix(expr, "TZ=") || strings.HasPrefix(expr, "CRON_TZ=") {
		prefix, _, ok := strings.Cut(expr, " ")
		if !ok || strings.HasSuffix(prefix, "=") {
			return nil, fmt.Errorf("expected a timezone followed by a cron expression")
		}
	}
	return cronParser.Parse(expr)
}

// ValidateCronExpression checks that cronExpr is a non-empty, syntactically
// valid standard 5-field cron expression that fires at least once. An
// expression such as "0 0 30 2 *" (February 30) parses but never fires: the
// cron library gives up after five years and returns the zero time.
func ValidateCronExpression(cronExpr string) error {
	_, err := PreviewCronExpression(cronExpr, time.Now())
	return err
}

// PreviewCronExpression validates a schedule and returns its next execution.
func PreviewCronExpression(cronExpr string, after time.Time) (time.Time, error) {
	if cronExpr == "" {
		return time.Time{}, errors.NewScanError(errors.CodeValidation, "cron expression is required")
	}
	sched, err := parseSchedule(cronExpr)
	if err != nil {
		return time.Time{}, errors.NewScanError(
			errors.CodeValidation,
			fmt.Sprintf("invalid cron expression %q: %s", cronExpr, err.Error()),
		)
	}
	next := sched.Next(after)
	if next.IsZero() {
		return time.Time{}, errors.NewScanError(
			errors.CodeValidation,
			fmt.Sprintf("cron expression %q never fires", cronExpr),
		)
	}
	return next, nil
}
