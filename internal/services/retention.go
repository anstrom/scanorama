package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// Settings that limit how much scan history is kept. Zero disables each.
const (
	SettingAutoPurgeDays  = "retention.auto_purge_days"
	SettingMaxScanHistory = "retention.max_scan_history"
)

const (
	// maxRetentionDays caps the age limit. No scan is that old, and a larger
	// number of days could overflow a timestamp.
	maxRetentionDays = 36500
	// retentionRunLimit bounds one cleanup. The next one goes on after the last
	// host this one started on.
	retentionRunLimit = 10 * time.Minute
	// retentionHostShare splits a cleanup's time: all but one part in this many
	// is for the hosts' results, and the rest, at least, for emptied scans.
	retentionHostShare = 5
	// retentionHostPage is how many hosts are listed at a time.
	retentionHostPage = 200
	// maxRetentionHostFailures ends a cleanup in which this many hosts failed.
	maxRetentionHostFailures = 10
)

type retentionRepository interface {
	ScannedHosts(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error)
	PurgeHost(ctx context.Context, hostID uuid.UUID, limits db.RetentionLimits) (int, bool, error)
	DeleteEmptiedJobs(ctx context.Context, limits db.RetentionLimits) (int, bool, error)
}

type retentionSettings interface {
	GetSetting(ctx context.Context, key string) (*db.Setting, error)
}

// RetentionService deletes scan history that is past the limits in the
// settings. The hosts' current ports and timing are kept. Runs must not overlap.
type RetentionService struct {
	repo     retentionRepository
	settings retentionSettings
	logger   *slog.Logger
	runLimit time.Duration
	// cursor is the last host a run started on. The next run goes on after it.
	cursor uuid.UUID
}

// NewRetentionService creates a RetentionService. Its first run starts at a
// random host: a server that restarts often would otherwise reach only the
// first ones.
func NewRetentionService(
	repo retentionRepository, settings retentionSettings, logger *slog.Logger,
) *RetentionService {
	return &RetentionService{
		repo: repo, settings: settings, logger: logger, runLimit: retentionRunLimit, cursor: uuid.New(),
	}
}

// retentionResult counts what a cleanup deleted.
type retentionResult struct {
	hostScans int // results of one scan for one host
	jobs      int
}

// Purge runs one cleanup. It deletes nothing when both limits are 0 or when
// either cannot be read. The limits are read again for every batch, so clearing
// them stops a cleanup under way.
//
// Every run is fair to what the one before did not reach: it goes on after the
// host that one stopped at, and deletes emptied scans in time of its own, also
// when the hosts used up theirs or failed. Running out of time is no error.
func (s *RetentionService) Purge(ctx context.Context) error {
	runCtx, cancel := context.WithTimeout(ctx, s.runLimit)
	defer cancel()
	if limits, err := s.limits(runCtx); err != nil || !limits.Enabled() {
		return err
	}

	var done retentionResult
	hostCtx, cancelHosts := context.WithTimeout(runCtx, s.runLimit/retentionHostShare*(retentionHostShare-1))
	defer cancelHosts()
	hostErr := s.purgeHosts(hostCtx, &done)
	outOfTime := hostCtx.Err() != nil
	jobErr := s.deleteJobs(runCtx, &done)
	outOfTime = outOfTime || runCtx.Err() != nil

	if done.hostScans > 0 || done.jobs > 0 {
		s.logger.Info("Purged expired scan history", "host_scans", done.hostScans, "scans_deleted", done.jobs)
	}
	if ctx.Err() == nil && outOfTime {
		s.logger.Info("Scan history cleanup reached its time limit; the next run continues", "limit", s.runLimit)
	}
	return errors.Join(hostErr, jobErr, ctx.Err())
}

// purgeHosts goes through the hosts once, from the one after the cursor to the
// last and then from the first to the cursor. It moves the cursor before it
// starts on a host, so that one that fails or takes all the time does not come
// first again. An error caused by the end of ctx is not returned.
func (s *RetentionService) purgeHosts(ctx context.Context, done *retentionResult) error {
	var failures []error
	start, after, wrapped := s.cursor, s.cursor, false
	for {
		hosts, err := s.repo.ScannedHosts(ctx, after, retentionHostPage)
		if ctx.Err() != nil {
			return errors.Join(failures...)
		}
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		for _, id := range hosts {
			if wrapped && bytes.Compare(id[:], start[:]) > 0 {
				return errors.Join(failures...)
			}
			s.cursor = id
			err := s.purgeHost(ctx, id, done)
			if ctx.Err() != nil {
				return errors.Join(failures...)
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("purge scan history of host %s: %w", id, err))
			}
			if len(failures) >= maxRetentionHostFailures {
				return errors.Join(failures...)
			}
		}
		switch {
		case len(hosts) == retentionHostPage:
			after = hosts[len(hosts)-1]
		case wrapped:
			return errors.Join(failures...)
		default:
			after, wrapped = uuid.Nil, true
		}
	}
}

func (s *RetentionService) purgeHost(ctx context.Context, id uuid.UUID, done *retentionResult) error {
	for {
		limits, err := s.limits(ctx)
		if err != nil {
			return err
		}
		n, more, err := s.repo.PurgeHost(ctx, id, limits)
		if err != nil {
			return err
		}
		done.hostScans += n
		if !more {
			return nil
		}
	}
}

// deleteJobs deletes the emptied scans. An error caused by the end of ctx is
// not returned.
func (s *RetentionService) deleteJobs(ctx context.Context, done *retentionResult) error {
	for {
		limits, err := s.limits(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		n, more, err := s.repo.DeleteEmptiedJobs(ctx, limits)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		done.jobs += n
		if !more {
			return nil
		}
	}
}

// limits reads the retention settings. It returns an error, and no limits, when
// any of them is missing or not a whole number of at least 0: what cannot be
// read must not decide what is deleted.
func (s *RetentionService) limits(ctx context.Context) (db.RetentionLimits, error) {
	days, err := s.readLimit(ctx, SettingAutoPurgeDays)
	if err != nil {
		return db.RetentionLimits{}, err
	}
	scans, err := s.readLimit(ctx, SettingMaxScanHistory)
	if err != nil {
		return db.RetentionLimits{}, err
	}
	limits := db.RetentionLimits{MaxAgeDays: min(days, maxRetentionDays), MaxScansPerHost: scans}
	if !limits.Enabled() {
		return limits, nil
	}
	cooldown, err := s.readLimit(ctx, SettingFullTCPCooldownDays)
	if err != nil {
		return db.RetentionLimits{}, err
	}
	if cooldown == 0 {
		cooldown = DefaultFullTCPCooldownDays // as fullTCPCooldown reads it
	}
	limits.FullTCPCooldownDays = min(cooldown, MaxFullTCPCooldownDays)
	return limits, nil
}

func (s *RetentionService) readLimit(ctx context.Context, key string) (int, error) {
	setting, err := s.settings.GetSetting(ctx, key)
	if err != nil {
		return 0, fmt.Errorf("read setting %s: %w", key, err)
	}
	// A pointer tells null from 0.
	var n *int
	if err := json.Unmarshal([]byte(setting.Value), &n); err != nil || n == nil || *n < 0 {
		return 0, fmt.Errorf("setting %s is %s, not a whole number of at least 0; no scan history is deleted",
			key, setting.Value)
	}
	return *n, nil
}
