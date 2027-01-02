package services

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const (
	refreshIdle        = "idle"
	refreshDiscovering = "discovering"
	refreshScanning    = "scanning"
	refreshDone        = "done"
	refreshStopped     = "stopped"
	refreshFailed      = "failed"
	refreshPoll        = 2 * time.Second
	// A lost worker or an orphaned job must not hold the refresh slot forever.
	refreshTimeout = 24 * time.Hour
)

type RefreshStatus struct {
	State          string     `json:"state" enums:"idle,discovering,scanning,done,stopped,failed"`
	NetworkID      *uuid.UUID `json:"network_id" extensions:"x-nullable"`
	StartedAt      *time.Time `json:"started_at" extensions:"x-nullable"`
	FinishedAt     *time.Time `json:"finished_at" extensions:"x-nullable"`
	NetworksTotal  int        `json:"networks_total"`
	NetworksDone   int        `json:"networks_done"`
	NetworksFailed int        `json:"networks_failed"`
	ScansQueued    int        `json:"scans_queued"`
	ScansDone      int        `json:"scans_done"`
	ScansFailed    int        `json:"scans_failed"`
	Error          string     `json:"error"`
}

type refreshStore interface {
	Discovery(context.Context, uuid.UUID, time.Time) (string, error)
	Hosts(context.Context, []uuid.UUID) ([]uuid.UUID, error)
	Jobs(context.Context, []uuid.UUID) ([]uuid.UUID, error)
	ScanStates(context.Context, []uuid.UUID) (map[uuid.UUID]string, error)
}

type refreshNetworks interface {
	GetNetworkByID(context.Context, uuid.UUID) (*NetworkWithExclusions, error)
	ListNetworks(context.Context, db.NetworkFilters) ([]*db.Network, error)
}

// RefreshService retains only the current or most recent run. The HTTP
// request owns validation, the server owns the run, and workers own jobs.
type RefreshService struct {
	networks refreshNetworks
	store    refreshStore
	discover func(context.Context, *db.Network) error
	plan     func(context.Context, []uuid.UUID) ([]refreshStep, error)
	queue    func(context.Context, refreshStep, time.Time) (uuid.UUID, error)
	logger   *slog.Logger
	poll     time.Duration

	mu     sync.Mutex
	server context.Context
	status *RefreshStatus
	cancel context.CancelFunc
	done   chan struct{}
}

func NewRefreshService(database *db.DB, smart *SmartScanService,
	discover func(context.Context, *db.Network) error) *RefreshService {
	store := db.NewRefreshRepository(database)
	return &RefreshService{
		networks: NewNetworkService(database), store: store,
		discover: discover, plan: smart.refreshPlan, logger: smart.logger,
		queue: func(ctx context.Context, step refreshStep, since time.Time) (uuid.UUID, error) {
			check := func(ctx context.Context, key db.StageKey) (bool, error) {
				return store.StageCovered(ctx, key, since)
			}
			return smart.queueBatchStage(ctx, step.host, step.stage, db.ScanSourceAPI, check)
		},
		poll: refreshPoll, status: &RefreshStatus{State: refreshIdle},
	}
}

// Bind ties subsequent refreshes to the server's worker lifetime.
func (s *RefreshService) Bind(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.server = ctx
}

func (s *RefreshService) Status() RefreshStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.status
}

func (s *RefreshService) scope(ctx context.Context, id *uuid.UUID) ([]*db.Network, error) {
	if id == nil {
		return s.networks.ListNetworks(ctx, db.NetworkFilters{ActiveOnly: true})
	}
	n, err := s.networks.GetNetworkByID(ctx, *id)
	if err != nil {
		return nil, err
	}
	if !n.Network.IsActive {
		return nil, apierrors.NewScanError(apierrors.CodeValidation, "network is inactive")
	}
	return []*db.Network{n.Network}, nil
}

// canStart requires mu. Check again after loading the network selection,
// since another request can start a run while the database is answering.
func (s *RefreshService) canStart() error {
	if s.cancel != nil {
		return apierrors.ErrConflictWithReason("refresh", "refresh already running")
	}
	if s.server == nil || s.server.Err() != nil {
		return errors.New("refresh service unavailable")
	}
	return nil
}

func (s *RefreshService) Start(ctx context.Context, id *uuid.UUID) (RefreshStatus, error) {
	s.mu.Lock()
	err := s.canStart()
	s.mu.Unlock()
	if err != nil {
		return RefreshStatus{}, err
	}
	networks, err := s.scope(ctx, id)
	if err != nil {
		return RefreshStatus{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.canStart(); err != nil {
		return RefreshStatus{}, err
	}
	run, cancel := context.WithTimeout(db.WithStarter(s.server, db.StarterFrom(ctx)), refreshTimeout)
	s.cancel = cancel
	s.done = make(chan struct{})
	now := time.Now().UTC()
	s.status = &RefreshStatus{State: refreshDiscovering, NetworkID: id, StartedAt: &now, NetworksTotal: len(networks)}
	go s.run(run, networks, now)
	return *s.status, nil
}

// Stop waits for the producer to exit, never for a worker to finish a job.
func (s *RefreshService) Stop(ctx context.Context) RefreshStatus {
	return s.stop(ctx, false)
}

func (s *RefreshService) Shutdown(ctx context.Context) {
	s.stop(ctx, true)
}

func (s *RefreshService) stop(ctx context.Context, shutdown bool) RefreshStatus {
	s.mu.Lock()
	if shutdown {
		s.server = nil
	}
	done := s.done
	if s.cancel != nil {
		s.cancel()
	}
	snapshot := s.status
	s.mu.Unlock()
	if done == nil {
		return *snapshot
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return *snapshot
}

func (s *RefreshService) update(change func(*RefreshStatus)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s.status)
}

func (s *RefreshService) run(ctx context.Context, networks []*db.Network, since time.Time) {
	err := s.refresh(ctx, networks, since)
	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(s.done)
	defer s.cancel()
	s.cancel = nil
	now := time.Now().UTC()
	s.status.FinishedAt = &now
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		s.status.State = refreshStopped
	case ctx.Err() != nil || err != nil:
		s.logger.Error("Inventory refresh failed", "error", err, "context", ctx.Err())
		s.status.State = refreshFailed
		s.status.Error = "Inventory refresh failed"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			s.status.Error = "Inventory refresh timed out"
		}
	default:
		s.status.State = refreshDone
	}
}

func (s *RefreshService) refresh(ctx context.Context, networks []*db.Network, since time.Time) error {
	ids := make([]uuid.UUID, 0, len(networks))
	for _, network := range networks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ids = append(ids, network.ID)
		err := s.discoverNetwork(ctx, network, since)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			s.logger.Warn("Refresh discovery failed", "network_id", network.ID, "error", err)
		}
		s.update(func(status *RefreshStatus) {
			if err != nil {
				status.NetworksFailed++
			} else {
				status.NetworksDone++
			}
		})
	}
	s.update(func(status *RefreshStatus) { status.State = refreshScanning })
	hosts, err := s.store.Hosts(ctx, ids)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(hosts, DefaultBatchLimit) {
		if err := s.scanBatch(ctx, batch, since); err != nil {
			return err
		}
	}
	return nil
}

func (s *RefreshService) discoverNetwork(ctx context.Context, n *db.Network, since time.Time) error {
	// A manual or scheduled discovery may win the unique running-job slot
	// between the lookup and the insert. Join it without starting another.
	started := false
	for {
		state, err := s.store.Discovery(ctx, n.ID, since)
		if err != nil {
			return err
		}
		switch state {
		case "":
			if started {
				return errors.New("concurrent discovery disappeared")
			}
			started = true
			err = s.discover(ctx, n)
			if !errors.Is(err, db.ErrDiscoveryAlreadyRunning) {
				return err
			}
		case db.DiscoveryJobStatusRunning:
			started = true
			if err := s.wait(ctx); err != nil {
				return err
			}
		case db.DiscoveryJobStatusCompleted:
			return nil
		default:
			return errors.New("concurrent discovery failed")
		}
	}
}

func (s *RefreshService) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(s.poll):
		return nil
	}
}
