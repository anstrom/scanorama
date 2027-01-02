package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
)

const (
	smartRunWorkLimit  = 45 * time.Minute
	smartRunQueueLimit = 2 * time.Hour
	smartRunCleanup    = 15 * time.Second
	smartRunLimit      = 16
)

const smartRunRetryDelay = 250 * time.Millisecond

// Reasons in the API's answer when it refuses to start or stop a run.
const (
	SmartRunActive      = "run_active"       // RunID is the run already active.
	SmartRunLimit       = "run_limit"        // Too many hosts have a run.
	SmartRunUnavailable = "host_unavailable" // The host may not be scanned now.
	SmartRunReplaced    = "run_replaced"     // RunID is the run that followed the given one.
)

// SmartRunConflictError is a refused start or stop of a run. It is a conflict
// for the errors package.
type SmartRunConflictError struct {
	Reason  string
	RunID   uuid.UUID // Nil unless the reason names a run.
	Message string
}

func (e *SmartRunConflictError) Error() string { return e.Unwrap().Error() }

func (e *SmartRunConflictError) Unwrap() error {
	return apierrors.ErrConflictWithReason("Smart Scan", e.Message)
}

var errSmartRunStopped = errors.New("smart scan stopped by user")

// errSmartRunStageLimit ends a stage whose job stayed queued or ran for too long.
var errSmartRunStageLimit = errors.New("scan stage exceeded its time limit")

var errSmartRunBusy = errors.New("another scan is active")

type activeSmartRun struct {
	id     uuid.UUID
	cancel context.CancelCauseFunc
	done   chan struct{}
}

type smartRunStore interface {
	Start(context.Context, *db.SmartRun) error
	Latest(context.Context, uuid.UUID) (db.SmartRun, error)
	Get(ctx context.Context, host, run uuid.UUID) (db.SmartRun, error)
	Save(ctx context.Context, run uuid.UUID, state string, report []byte, silent bool) error
	FinishStep(context.Context, uuid.UUID, db.StageKey, string) error
	CheckOutcomes(context.Context, uuid.UUID) (map[string]string, error)
	Interrupt(context.Context) error
	InterruptHost(context.Context, uuid.UUID) error
}

type SmartRunService struct {
	smart        *SmartScanService
	store        smartRunStore
	jobs         refreshStore
	stopJob      func(context.Context, uuid.UUID, ...string) error
	probeSilence func(context.Context, net.IP) (bool, error)

	mu        sync.Mutex
	server    context.Context
	active    map[uuid.UUID]*activeSmartRun
	hostLocks sync.Map
}

func NewSmartRunService(database *db.DB, smart *SmartScanService,
	stopJob func(context.Context, uuid.UUID, ...string) error,
) *SmartRunService {
	s := &SmartRunService{
		smart: smart, store: db.NewSmartRunRepository(database), jobs: db.NewRefreshRepository(database),
		stopJob: stopJob, active: make(map[uuid.UUID]*activeSmartRun),
		probeSilence: discovery.NewEngine(database).HostSilent,
	}
	smart.runs = s
	return s
}

func (s *SmartRunService) Bind(ctx context.Context) error {
	if err := s.store.Interrupt(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.server = ctx
	return nil
}

func (s *SmartRunService) isActive(id uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[id] != nil
}

func (s *SmartRunService) Start(ctx context.Context, id uuid.UUID) (SmartRunResponse, error) {
	if s.smart.database == nil {
		return SmartRunResponse{}, errors.New("smart scan run service unavailable")
	}
	s.mu.Lock()
	err := s.refuseActive(id)
	s.mu.Unlock()
	if err != nil {
		return SmartRunResponse{}, err
	}
	host, knowledge, decision, facts, err := s.read(ctx, id, nil)
	if err != nil {
		return SmartRunResponse{}, err
	}
	if decision.Stage == db.StageSkip && decision.Reason != db.ReasonComplete &&
		decision.Reason != db.ReasonInFlight {
		return SmartRunResponse{}, &SmartRunConflictError{
			Reason: SmartRunUnavailable, Message: runBlockReason(decision.Reason),
		}
	}
	run := db.SmartRun{ID: uuid.New(), HostID: id, Address: host.IPAddress.String(), Period: knowledge.Period}
	report := newSmartRunReport(facts)
	run.Report, err = json.Marshal(report)
	if err != nil {
		return SmartRunResponse{}, fmt.Errorf("encode initial Smart Scan run: %w", err)
	}
	return s.start(ctx, &run, report, facts)
}

func (s *SmartRunService) start(
	ctx context.Context, run *db.SmartRun, report SmartRunReport, facts runFacts,
) (SmartRunResponse, error) {
	hostLock := s.runHostLock(run.HostID)
	hostLock.Lock()
	defer hostLock.Unlock()
	// The automatic producer takes the same address lock before queueing.
	lock := s.smart.autoQueueLock(run.Address)
	lock.Lock()
	defer lock.Unlock()
	runCtx, active, err := s.reserve(run.HostID, run.ID)
	if err != nil {
		return SmartRunResponse{}, err
	}
	if err := s.recoverHost(ctx, run.HostID); err != nil {
		s.release(run.HostID, active)
		return SmartRunResponse{}, err
	}
	if err := s.store.Start(ctx, run); err != nil {
		s.release(run.HostID, active)
		// No other run can be active here, so the host itself changed.
		if apierrors.IsConflict(err) {
			err = &SmartRunConflictError{
				Reason: SmartRunUnavailable, Message: "The host's address just changed. Try again.",
			}
		}
		return SmartRunResponse{}, err
	}
	runCtx = db.WithStarter(runCtx, db.StarterFrom(ctx))
	go s.run(runCtx, *run, active, facts, newSmartRunReport(facts))
	return smartRunResponse(*run, report), nil
}

func (s *SmartRunService) runHostLock(id uuid.UUID) *sync.Mutex {
	lock, _ := s.hostLocks.LoadOrStore(id, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// refuseActive refuses a start while the host has an active run. The caller holds s.mu.
func (s *SmartRunService) refuseActive(host uuid.UUID) error {
	if active := s.active[host]; active != nil {
		return &SmartRunConflictError{Reason: SmartRunActive, RunID: active.id, Message: "A run is already active."}
	}
	return nil
}

func (s *SmartRunService) reserve(host, run uuid.UUID) (context.Context, *activeSmartRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server == nil || s.server.Err() != nil || s.smart.dispatcher == nil {
		return nil, nil, errors.New("smart scan run service unavailable")
	}
	if err := s.refuseActive(host); err != nil {
		return nil, nil, err
	}
	if len(s.active) >= smartRunLimit {
		return nil, nil, &SmartRunConflictError{
			Reason: SmartRunLimit, Message: "Too many Smart Scans are running. Try again when one has finished.",
		}
	}
	ctx, cancel := context.WithCancelCause(s.server)
	active := &activeSmartRun{id: run, cancel: cancel, done: make(chan struct{})}
	s.active[host] = active
	return ctx, active, nil
}

func (s *SmartRunService) release(id uuid.UUID, active *activeSmartRun) {
	active.cancel(nil)
	s.mu.Lock()
	delete(s.active, id)
	close(active.done)
	s.mu.Unlock()
}

// Latest returns the report of the newest run of a host.
func (s *SmartRunService) Latest(ctx context.Context, id uuid.UUID) (SmartRunResponse, error) {
	return s.report(ctx, id, func() (db.SmartRun, error) { return s.store.Latest(ctx, id) })
}

// Get returns the report of one run of a host while it is stored.
func (s *SmartRunService) Get(ctx context.Context, id, runID uuid.UUID) (SmartRunResponse, error) {
	return s.report(ctx, id, func() (db.SmartRun, error) { return s.store.Get(ctx, id, runID) })
}

func (s *SmartRunService) report(
	ctx context.Context, id uuid.UUID, read func() (db.SmartRun, error),
) (SmartRunResponse, error) {
	if s.smart.database == nil {
		return SmartRunResponse{}, errors.New("smart scan run service unavailable")
	}
	run, err := read()
	if err != nil {
		return SmartRunResponse{}, err
	}
	if run.State == db.RunRunning && !s.isActive(id) {
		if err := s.closeOrphan(ctx, id); err != nil {
			return SmartRunResponse{}, err
		}
		run, err = read()
		if err != nil {
			return SmartRunResponse{}, err
		}
	}
	var report SmartRunReport
	if err := json.Unmarshal(run.Report, &report); err != nil {
		return SmartRunResponse{}, fmt.Errorf("decode Smart Scan run: %w", err)
	}
	if run.State == db.RunInterrupted && run.FinishedAt != nil && report.EndReason == "" {
		report.endUnfinished("The run ended before this check finished.", db.RunFailed, *run.FinishedAt)
	}
	return smartRunResponse(run, report), nil
}

// Stop stops the given run of a host. It refuses when another run has taken its
// place, and returns the report of one that had already ended.
func (s *SmartRunService) Stop(ctx context.Context, id, runID uuid.UUID) (SmartRunResponse, error) {
	active, err := s.cancelRun(id, runID)
	if err != nil {
		return SmartRunResponse{}, err
	}
	if active != nil {
		select {
		case <-active.done:
		case <-ctx.Done():
			return SmartRunResponse{}, ctx.Err()
		}
		return s.Latest(ctx, id)
	}
	run, err := s.Latest(ctx, id)
	if errors.Is(err, db.ErrNoSmartRun) {
		return SmartRunResponse{}, apierrors.ErrNotFoundWithID("Smart Scan run", runID.String())
	}
	if err == nil && run.ID != runID {
		return SmartRunResponse{}, runReplaced(run.ID)
	}
	return run, err
}

// cancelRun checks and cancels the host's active run under one lock, so that a
// run started in between cannot be cancelled instead.
func (s *SmartRunService) cancelRun(host, runID uuid.UUID) (*activeSmartRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active[host]
	if active == nil {
		return nil, nil
	}
	if active.id != runID {
		return nil, runReplaced(active.id)
	}
	active.cancel(errSmartRunStopped)
	return active, nil
}

func runReplaced(by uuid.UUID) error {
	return &SmartRunConflictError{
		Reason: SmartRunReplaced, RunID: by, Message: "That run has already ended. Another one followed it.",
	}
}

func (s *SmartRunService) closeOrphan(ctx context.Context, id uuid.UUID) error {
	lock := s.runHostLock(id)
	lock.Lock()
	defer lock.Unlock()
	s.mu.Lock()
	orphan := s.active[id] == nil && s.server != nil
	s.mu.Unlock()
	if orphan {
		return s.recoverHost(ctx, id)
	}
	return nil
}

func (s *SmartRunService) Shutdown(ctx context.Context) {
	s.mu.Lock()
	s.server = nil
	active := maps.Clone(s.active)
	for _, run := range active {
		run.cancel(context.Canceled)
	}
	s.mu.Unlock()
	for _, run := range active {
		select {
		case <-run.done:
		case <-ctx.Done():
			return
		}
	}
}

func (s *SmartRunService) run(
	ctx context.Context, run db.SmartRun, active *activeSmartRun, before runFacts, report SmartRunReport,
) {
	_, err := s.runSteps(ctx, run, before, &report)
	state := db.RunDone
	switch {
	case errors.Is(context.Cause(ctx), errSmartRunStopped):
		state = db.RunStopped
		report.endUnfinished("The run was stopped.", db.RunStopped, time.Now().UTC())
	case ctx.Err() != nil:
		state = db.RunInterrupted
		report.endUnfinished("The server stopped before the run finished.", db.RunFailed, time.Now().UTC())
	case err != nil:
		state = db.RunFailed
		report.endUnfinished("The run ended before this check finished.", db.RunFailed, time.Now().UTC())
		if !apierrors.IsNotFound(err) {
			s.smart.logger.Warn("Smart Scan run failed", "host_id", run.HostID, "error", err)
		}
	}
	if !report.silent {
		report.compare(before, state == db.RunDone)
	}
	saveCtx, cancel := context.WithTimeout(context.Background(), smartRunCleanup)
	defer cancel()
	saveErr := s.save(saveCtx, run.ID, state, &report)
	s.release(run.HostID, active)
	if saveErr == nil && state == db.RunDone && report.EndReason == "" && !report.silent {
		scanning.NotifySmartRunFinished(s.smart.database, run.HostID)
	}
	if saveErr != nil && !apierrors.IsNotFound(saveErr) {
		s.smart.logger.Error("Smart Scan could not store its final state", "run_id", run.ID, "error", saveErr)
	}
}

func (s *SmartRunService) save(ctx context.Context, id uuid.UUID, state string, report *SmartRunReport) error {
	payload, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("encode Smart Scan report: %w", err)
	}
	return retrySmartRun(ctx, func() error { return s.store.Save(ctx, id, state, payload, report.silent) })
}

func (s *SmartRunService) runSteps(
	ctx context.Context, run db.SmartRun, after runFacts, report *SmartRunReport,
) (runFacts, error) {
	before := after
	var attempts []db.ScanDecision
	blockedSince := time.Now()
	for ctx.Err() == nil {
		host, knowledge, decision, facts, err := s.read(ctx, run.HostID, attempts)
		if err != nil {
			return after, err
		}
		if !matchesRunAddress(run, host, knowledge) {
			report.endUnfinished("The host no longer holds the address from the start of the run.",
				db.RunFailed, time.Now().UTC())
			return after, nil
		}
		report.know(facts)
		err = s.applyStep(ctx, run, host, knowledge, report, &decision, before, facts)
		if errors.Is(err, errSmartRunBusy) || decision.Reason == db.ReasonInFlight {
			report.waitForHostScan(decision)
			if err := s.save(ctx, run.ID, db.RunRunning, report); err != nil {
				return facts, err
			}
			if time.Since(blockedSince) >= smartRunQueueLimit {
				return facts, fmt.Errorf("timed out waiting for another scan of the host")
			}
			if err := waitSmartRun(ctx); err != nil {
				return facts, err
			}
			continue
		}
		if err != nil {
			return facts, err
		}
		blockedSince = time.Now()
		after = facts
		attempts = append(attempts, decision.Skipped...)
		if decision.Stage == db.StageSkip {
			return after, nil
		}
		attempts = append(attempts, decision)
	}
	return after, ctx.Err()
}

func waitSmartRun(ctx context.Context) error {
	timer := time.NewTimer(refreshPoll)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retrySmartRun(ctx context.Context, work func() error) error {
	deadline := time.Now().Add(smartRunCleanup)
	for {
		err := work()
		if err == nil || apierrors.IsNotFound(err) || ctx.Err() != nil || time.Now().After(deadline) {
			return err
		}
		timer := time.NewTimer(smartRunRetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (s *SmartRunService) recoverHost(ctx context.Context, id uuid.UUID) error {
	return retrySmartRun(ctx, func() error { return s.store.InterruptHost(ctx, id) })
}

func retryRunRead[T any](ctx context.Context, read func() (T, error)) (T, error) {
	var result T
	err := retrySmartRun(ctx, func() error {
		var err error
		result, err = read()
		return err
	})
	return result, err
}
