package services

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

type refreshStep struct {
	host  *db.Host
	stage *ScanStage
}

// refreshPlan reloads the surviving hosts and their exclusions on every pass.
func (s *SmartScanService) refreshPlan(ctx context.Context, ids []uuid.UUID) ([]refreshStep, error) {
	hosts, err := db.NewHostRepository(s.database).ListHostsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	plan, err := s.plan(ctx, hosts)
	if err != nil {
		return nil, err
	}
	excluded, err := s.loadExclusions(ctx, hosts)
	if err != nil {
		return nil, err
	}
	steps := make([]refreshStep, 0, len(hosts))
	for _, host := range hosts {
		stage := plan.evaluate(ctx, host, excluded, db.ScanRequest{Intent: db.IntentRefresh})
		if stage.Stage != stageSkip {
			steps = append(steps, refreshStep{host, stage})
		}
	}
	return steps, nil
}

type refreshAttempt struct {
	host uuid.UUID
	db.StageKey
}

type refreshTarget struct {
	host    uuid.UUID
	address string
	period  int64
}

// joinScans waits for jobs from other producers and their automatic
// follow-ups before evaluating the next stage.
func (s *RefreshService) joinScans(ctx context.Context, ids []uuid.UUID) error {
	for {
		jobs, err := s.store.Jobs(ctx, ids)
		if err != nil || len(jobs) == 0 {
			return err
		}
		if err := s.waitScans(ctx, jobs, false); err != nil {
			return err
		}
	}
}

// Each pass drops hosts without a new stage. The only way back into the
// next pass is to consume a previously untried (host, stage, variant), even on failure.
// A new pass always reloads the evidence after the previous jobs settle.
func (s *RefreshService) scanBatch(ctx context.Context, ids []uuid.UUID, since time.Time) error {
	tried := make(map[refreshAttempt]bool)
	// Everything this refresh scans on a host is one Smart Scan, as long as the
	// host keeps its address.
	smartScans := make(map[refreshTarget]*uuid.UUID)
	for len(ids) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.joinScans(ctx, ids); err != nil {
			return err
		}
		pending := make([]uuid.UUID, 0, len(ids))
		steps, err := s.plan(ctx, ids)
		if err != nil {
			return err
		}
		next := make([]uuid.UUID, 0, len(steps))
		for _, step := range steps {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			key := refreshAttempt{step.host.ID, step.stage.key(step.host.IPAddress.String())}
			if tried[key] {
				continue
			}
			tried[key] = true
			target := refreshTarget{key.host, key.Address, key.Period}
			if smartScans[target] == nil {
				smartScans[target] = new(uuid.New())
			}
			step.stage.smartScan = smartScans[target]
			id, err := s.queue(ctx, step, since)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.recordQueueFailure(key, err)
				continue
			}
			if id != uuid.Nil {
				pending = append(pending, id)
				s.update(func(status *RefreshStatus) { status.ScansQueued++ })
			}
			next = append(next, step.host.ID)
		}
		if err := s.waitScans(ctx, pending, true); err != nil {
			return err
		}
		ids = next
	}
	return nil
}

func (s *RefreshService) recordQueueFailure(key refreshAttempt, err error) {
	// A deleted host is out of scope, just as if it vanished before planning.
	if apierrors.IsNotFound(err) {
		return
	}
	s.logger.Warn("Could not queue refresh scan", "host_id", key.host, "stage", key.Stage, "error", err)
	// Publish both counters together. No worker will finish this attempt.
	s.update(func(status *RefreshStatus) {
		status.ScansQueued++
		status.ScansFailed++
	})
}

// The post-scan hook runs before the terminal write and misses failures,
// so read those writes in batches. Count each settled job once, and only
// when this refresh submitted it.
func (s *RefreshService) waitScans(ctx context.Context, pending []uuid.UUID, own bool) error {
	for len(pending) > 0 {
		states, err := s.store.ScanStates(ctx, pending)
		if err != nil {
			return err
		}
		done, failed := 0, 0
		waiting := pending[:0]
		for _, id := range pending {
			state := states[id]
			if state == db.ScanJobStatusPending || state == db.ScanJobStatusRunning {
				waiting = append(waiting, id)
				continue
			}
			if !own {
				continue
			}
			if state == db.ScanJobStatusCompleted {
				done++
			} else {
				failed++
			}
		}
		s.update(func(status *RefreshStatus) {
			status.ScansDone += done
			status.ScansFailed += failed
		})
		pending = waiting
		if len(pending) > 0 {
			if err := s.wait(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}
