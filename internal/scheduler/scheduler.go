// Package scheduler provides job scheduling and execution functionality for scanorama.
// It manages scheduled discovery and scanning jobs, handles job queuing,
// and coordinates the execution of network scans and host discovery operations.
package scheduler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/robfig/cron/v3"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// Scheduler manages scheduled discovery and scanning jobs.
// defaultMaxConcurrentScans is the default limit on simultaneous per-host scans
// launched by a single scan job execution. Callers can override this with
// WithMaxConcurrentScans.
const (
	defaultMaxConcurrentScans = 5
	// smartScanJobTimeout is the per-execution deadline for a smart-scan cron job.
	smartScanJobTimeout = 5 * time.Minute
	// discoveryWaitMargin is added to a scheduled discovery's own timeout to
	// bound the wait for it to finish.
	discoveryWaitMargin = time.Minute
	// discoverFirstTimeout bounds the wait for the discovery a scan job with
	// DiscoverFirst runs before it scans; the scan goes ahead after it. About
	// twice the discovery engine's own cap, so a discovery job left "running"
	// cannot hold the schedule for long.
	discoverFirstTimeout = 10 * time.Minute
)

// Scheduler manages scheduled discovery and scanning jobs.
type Scheduler struct {
	db                 *db.DB
	store              *db.SchedulerRepository
	cron               *cron.Cron
	discovery          networkDiscoverer
	profiles           *profiles.Manager
	smartScan          smartScanBatcher // optional: enables smart_scan job type
	jobs               map[uuid.UUID]*ScheduledJob
	mu                 sync.RWMutex
	reloadMu           sync.Mutex // serializes Reload, so an older read never overwrites a newer one
	running            bool
	ctx                context.Context
	cancel             context.CancelFunc
	maxConcurrentScans int                      // bounded parallelism for per-host scans
	scanQueue          *scanning.ScanQueue      // optional queue-based scan execution
	scanRunner         scanning.ScanJobExecutor // defaults to RunScanWithContext
}

// networkDiscoverer starts a discovery and waits for it to finish.
// *discovery.Engine is one; tests substitute their own.
type networkDiscoverer interface {
	Discover(ctx context.Context, config *discovery.Config) (*db.DiscoveryJob, error)
	WaitForCompletion(ctx context.Context, jobID uuid.UUID, timeout time.Duration) error
}

// smartScanBatcher is the subset of services.SmartScanService used by the
// scheduler. Defined here to avoid an import cycle.
type smartScanBatcher interface {
	QueueBatch(ctx context.Context, filter services.BatchFilter) (*services.BatchResult, error)
}

// ScheduledJob represents a scheduled job wrapper.
type ScheduledJob struct {
	ID      uuid.UUID
	CronID  cron.EntryID
	Config  *db.ScheduledJob
	LastRun time.Time
	NextRun time.Time
	Running bool
	// dropped marks a job that was disabled or deleted while it was running.
	// It has no cron entry and never starts again; it stays registered only
	// so that the run in progress still counts if the job is enabled again.
	dropped bool
}

// DiscoveryJobConfig represents discovery job configuration.
type DiscoveryJobConfig struct {
	NetworkID   string `json:"network_id"` // UUID string stored by the API handler
	Network     string `json:"network"`    // CIDR — populated at runtime if empty
	Method      string `json:"method"`     // populated at runtime if empty
	DetectOS    bool   `json:"detect_os"`
	Timeout     int    `json:"timeout_seconds"`
	Concurrency int    `json:"concurrency"`
}

// ScanJobConfig represents scan job configuration.
type ScanJobConfig struct {
	NetworkID     string   `json:"network_id"` // UUID string stored by the API handler
	LiveHostsOnly bool     `json:"live_hosts_only"`
	Networks      []string `json:"networks,omitempty"` // empty: resolved from NetworkID per run
	ProfileID     string   `json:"profile_id,omitempty"`
	MaxAge        int      `json:"max_age_hours"`
	OSFamily      []string `json:"os_family,omitempty"`
	// DiscoverFirst runs the network's discovery before each scan, so hosts
	// that joined since the last discovery are scanned in the same run.
	DiscoverFirst bool `json:"discover_first,omitempty"`
	// Name is the scheduled job's name, set per run; each host's scan is
	// stored under it.
	Name string `json:"-"`
}

// hostScanName is the name stored for the scan of hostIP by the scheduled
// job named jobName.
func hostScanName(jobName, hostIP string) string {
	if jobName == "" {
		return hostIP
	}
	return fmt.Sprintf("%s: %s", jobName, hostIP)
}

// identifyHostScan names cfg, the scan of host for the scheduled job config,
// and links it to the scheduled network, so its scan job records that
// network rather than the most specific one containing host.
func identifyHostScan(cfg *scanning.ScanConfig, config *ScanJobConfig, host *db.Host) {
	cfg.Name = hostScanName(config.Name, host.IPAddress.String())
	cfg.Source = db.ScanSourceScheduled
	if config.NetworkID == "" {
		return
	}
	id, err := uuid.Parse(config.NetworkID)
	if err != nil {
		logging.Warn("Scan job has an invalid network ID; the scan is not linked to it",
			logSchedule, config.Name, logNetworkID, config.NetworkID, logError, err)
		return
	}
	cfg.NetworkID = &id
}

// SmartScanJobConfig configures a recurring scheduled smart scan.
// On each cron fire the scheduler calls QueueBatch with a staleness filter
// targeting hosts whose knowledge score is below the threshold or whose
// last_seen timestamp is older than MaxStalenessHours.
type SmartScanJobConfig struct {
	// ScoreThreshold re-queues hosts with knowledge_score < threshold.
	// When zero, defaults to 80 and also takes hosts with a higher score that
	// lack a current OS or a certain device type.
	ScoreThreshold int `json:"score_threshold,omitempty"`
	// MaxStalenessHours re-queues hosts not seen within this many hours.
	// Ignored when zero.
	MaxStalenessHours int `json:"max_staleness_hours,omitempty"`
	// NetworkCIDR restricts the batch to hosts within the given network.
	// Empty means all networks.
	NetworkCIDR string `json:"network_cidr,omitempty"`
	// Limit caps the number of scans queued per cron fire. Defaults to the
	// SmartScanService batch limit when zero.
	Limit int `json:"limit,omitempty"`
}

// NewScheduler creates a new job scheduler.
func NewScheduler(database *db.DB, discoveryEngine *discovery.Engine, profileManager *profiles.Manager) *Scheduler {
	ctx, cancel := context.WithCancel(context.Background())

	return &Scheduler{
		db:                 database,
		store:              db.NewSchedulerRepository(database),
		cron:               cron.New(),
		discovery:          discoveryEngine,
		profiles:           profileManager,
		jobs:               make(map[uuid.UUID]*ScheduledJob),
		ctx:                ctx,
		cancel:             cancel,
		maxConcurrentScans: defaultMaxConcurrentScans,
	}
}

// repo returns the scheduler's repository. A Scheduler built as a struct
// literal (tests) has none set, so it is derived from the database handle.
func (s *Scheduler) repo() *db.SchedulerRepository {
	if s.store == nil {
		return db.NewSchedulerRepository(s.db)
	}
	return s.store
}

// WithMaxConcurrentScans overrides the maximum number of host scans that may
// run in parallel within a single scan job execution. It returns the scheduler
// to allow call chaining. n <= 0 is treated as the default.
func (s *Scheduler) WithMaxConcurrentScans(n int) *Scheduler {
	if n > 0 {
		s.maxConcurrentScans = n
	}
	return s
}

// WithScanRunner installs the same local executor used by the dispatcher before Start.
func (s *Scheduler) WithScanRunner(run scanning.ScanJobExecutor) *Scheduler {
	s.scanRunner = run
	return s
}

func (s *Scheduler) scanExecutor() scanning.ScanJobExecutor {
	if s.scanRunner != nil {
		return s.scanRunner
	}
	return scanning.RunScanWithContext
}

// WithScanQueue configures the scheduler to use the provided ScanQueue for
// executing host scans instead of the default semaphore+goroutine pattern.
// When set, processHostsForScanning submits scan requests to the queue and
// waits for all results before returning. Pass nil to revert to the default.
func (s *Scheduler) WithScanQueue(q *scanning.ScanQueue) *Scheduler {
	s.scanQueue = q
	return s
}

// Start begins the scheduler.
func (s *Scheduler) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		return fmt.Errorf("scheduler is already running")
	}

	// Load existing scheduled jobs from database
	if err := s.loadScheduledJobs(); err != nil {
		return fmt.Errorf("failed to load scheduled jobs: %w", err)
	}

	// Start the cron scheduler
	s.cron.Start()
	s.running = true

	// The API server logs that the scheduler started and stopped.
	logging.Info("Loaded scheduled jobs", "count", len(s.jobs))
	return nil
}

// Stop stops the scheduler.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.running {
		return
	}

	// Stop the cron scheduler
	s.cron.Stop()
	s.cancel()
	s.running = false
}

// AddDiscoveryJob adds a new scheduled discovery job.
func (s *Scheduler) AddDiscoveryJob(ctx context.Context, name, cronExpr string, config DiscoveryJobConfig) error {
	// An ID-only schedule inherits the network's current method at run time.
	if config.Network != "" || config.Method != "" {
		method, err := db.DiscoveryJobMethod(config.Method)
		if err != nil {
			return err
		}
		config.Method = method
	}
	job, err := s.createScheduledJob(ctx, name, cronExpr, db.ScheduledJobTypeDiscovery, config)
	if err != nil {
		return err
	}

	return s.addJobToCron(cronExpr, job, func() {
		s.executeDiscoveryJob(job.ID, config)
	})
}

// AddScanJob adds a new scheduled scan job.
func (s *Scheduler) AddScanJob(ctx context.Context, name, cronExpr string, config *ScanJobConfig) error {
	if err := s.validateScanNetworks(ctx, config); err != nil {
		return err
	}
	job, err := s.createScheduledJob(ctx, name, cronExpr, db.ScheduledJobTypeScan, config)
	if err != nil {
		return err
	}

	return s.addJobToCron(cronExpr, job, func() {
		s.executeScanJob(job.ID, config)
	})
}

func (s *Scheduler) validateScanNetworks(ctx context.Context, config *ScanJobConfig) error {
	if config == nil {
		return nil
	}
	if len(config.Networks) > 0 || config.NetworkID == "" {
		return scanning.ValidateTargetFamilies(config.Networks...)
	}
	cidr, _, err := s.repo().NetworkScanTarget(ctx, config.NetworkID)
	if err != nil {
		return fmt.Errorf("look up scan network %s: %w", config.NetworkID, err)
	}
	return scanning.ValidateTargetFamilies(cidr)
}

// WithSmartScanService attaches a SmartScanService so the scheduler can execute
// smart_scan type jobs. Must be called before Start.
func (s *Scheduler) WithSmartScanService(svc smartScanBatcher) *Scheduler {
	s.smartScan = svc
	return s
}

// AddSmartScanJob adds a new recurring smart-scan job to the schedule.
func (s *Scheduler) AddSmartScanJob(ctx context.Context, name, cronExpr string, config SmartScanJobConfig) error {
	if err := scanning.ValidateTargetFamilies(config.NetworkCIDR); err != nil {
		return err
	}
	job, err := s.createScheduledJob(ctx, name, cronExpr, db.ScheduledJobTypeSmartScan, config)
	if err != nil {
		return err
	}

	return s.addJobToCron(cronExpr, job, func() {
		s.executeSmartScanJob(job.ID, config)
	})
}

// createScheduledJob is a helper function that creates and saves a scheduled job.
func (s *Scheduler) createScheduledJob(
	ctx context.Context, name, cronExpr, jobType string, config interface{},
) (*db.ScheduledJob, error) {
	// Validate cron expression using standard 5-field format
	if _, err := cron.ParseStandard(cronExpr); err != nil {
		return nil, fmt.Errorf("invalid cron expression: %w", err)
	}

	// Marshal config
	configJSON, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	// Create scheduled job
	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           name,
		Type:           jobType,
		CronExpression: cronExpr,
		Config:         db.JSONB(configJSON),
		Enabled:        true,
		CreatedAt:      time.Now(),
	}

	// Calculate next run time using standard parser
	schedule, _ := cron.ParseStandard(cronExpr)
	nextRun := schedule.Next(time.Now())
	job.NextRun = &nextRun

	// Save to database
	if err := s.saveScheduledJob(ctx, job); err != nil {
		return nil, fmt.Errorf("failed to save scheduled job: %w", err)
	}

	return job, nil
}

// addJobToCron adds a job to the cron scheduler.
func (s *Scheduler) addJobToCron(cronExpr string, job *db.ScheduledJob, executeFunc func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Wrap the execute function with panic recovery
	wrappedFunc := func() {
		defer func() {
			if r := recover(); r != nil {
				logPanicked("Panic in scheduled job", r,
					logSchedule, job.Name, logScheduleID, job.ID, logType, job.Type)
				// Mark job as not running in case panic happened during execution
				s.mu.Lock()
				if scheduledJob, exists := s.jobs[job.ID]; exists {
					scheduledJob.Running = false
				}
				s.mu.Unlock()
			}
		}()
		executeFunc()
	}

	cronID, err := s.cron.AddFunc(cronExpr, wrappedFunc)
	if err != nil {
		return fmt.Errorf("failed to add cron job: %w", err)
	}

	// Store in memory
	s.jobs[job.ID] = &ScheduledJob{
		ID:      job.ID,
		CronID:  cronID,
		Config:  job,
		NextRun: *job.NextRun,
	}

	logging.Info("Added scheduled job",
		logSchedule, job.Name, logScheduleID, job.ID, logType, job.Type, logCron, cronExpr)
	return nil
}

// RemoveJob removes a scheduled job.
func (s *Scheduler) RemoveJob(ctx context.Context, jobID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Find the job
	job, exists := s.jobs[jobID]
	if !exists {
		return fmt.Errorf("job not found")
	}

	// Remove from cron scheduler
	s.cron.Remove(job.CronID)

	// Remove from database
	if err := s.deleteScheduledJob(ctx, jobID); err != nil {
		return fmt.Errorf("failed to delete from database: %w", err)
	}

	// Remove from memory
	delete(s.jobs, jobID)

	logging.Info("Removed scheduled job", logSchedule, job.Config.Name, logScheduleID, jobID)
	return nil
}

// GetJobs returns all scheduled jobs from the database.
func (s *Scheduler) GetJobs() []*ScheduledJob {
	ctx := context.Background()
	dbJobs, err := s.loadJobsFromDatabase(ctx)
	if err != nil {
		logging.Error("Failed to load scheduled jobs from the database", logError, err)
		return []*ScheduledJob{}
	}

	jobs := make([]*ScheduledJob, 0, len(dbJobs))
	for _, dbJob := range dbJobs {
		// Calculate next run time
		schedule, _ := cron.ParseStandard(dbJob.CronExpression)
		nextRun := schedule.Next(time.Now())

		job := &ScheduledJob{
			ID:      dbJob.ID,
			Config:  dbJob,
			NextRun: nextRun,
		}
		jobs = append(jobs, job)
	}

	return jobs
}

// loadJobsFromDatabase loads all scheduled jobs from the database.
func (s *Scheduler) loadJobsFromDatabase(ctx context.Context) ([]*db.ScheduledJob, error) {
	return s.repo().ListScheduledJobs(ctx)
}

// EnableJob enables a scheduled job.
func (s *Scheduler) EnableJob(ctx context.Context, jobID uuid.UUID) error {
	return s.setJobEnabled(ctx, jobID, true)
}

// DisableJob disables a scheduled job.
func (s *Scheduler) DisableJob(ctx context.Context, jobID uuid.UUID) error {
	return s.setJobEnabled(ctx, jobID, false)
}

// setJobEnabled enables or disables a scheduled job.
func (s *Scheduler) setJobEnabled(ctx context.Context, jobID uuid.UUID, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, exists := s.jobs[jobID]
	if !exists {
		return fmt.Errorf("job not found")
	}

	// Update database
	if err := s.repo().SetScheduledJobEnabled(ctx, jobID, enabled); err != nil {
		return fmt.Errorf("failed to update job status: %w", err)
	}

	// Update in-memory config
	job.Config.Enabled = enabled

	msg := "Disabled scheduled job"
	if enabled {
		msg = "Enabled scheduled job"
	}
	logging.Info(msg, logSchedule, job.Config.Name, logScheduleID, jobID)
	return nil
}

// executeDiscoveryJob executes a discovery job.
func (s *Scheduler) executeDiscoveryJob(jobID uuid.UUID, config DiscoveryJobConfig) {
	defer func() {
		if r := recover(); r != nil {
			logPanicked("Panic in discovery job", r, logScheduleID, jobID)
			// Ensure job is marked as not running
			s.mu.Lock()
			if job, exists := s.jobs[jobID]; exists {
				job.Running = false
			}
			s.mu.Unlock()
		}
	}()

	// Check and set Running under a single write lock to prevent two goroutines
	// from both seeing Running=false and proceeding concurrently.
	s.mu.Lock()
	job, exists := s.jobs[jobID]
	if !exists || !job.Config.Enabled {
		s.mu.Unlock()
		return
	}

	if job.Running {
		logging.Warn("Scheduled job is already running, skipping this run",
			logSchedule, job.Config.Name, logScheduleID, jobID, logType, job.Config.Type)
		s.mu.Unlock()
		return
	}
	job.Running = true
	job.LastRun = time.Now()
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if job, exists := s.jobs[jobID]; exists {
			job.Running = false
		}
		s.mu.Unlock()
	}()

	startTime := job.LastRun
	logging.Info("Executing discovery job", logSchedule, job.Config.Name, logScheduleID, jobID,
		logNetwork, config.Network, logNetworkID, config.NetworkID)
	ctx := context.Background()

	// Always record the run in the database, even on failure, so the
	// scheduler's persistent state stays current. A run that panics records
	// the default outcome.
	outcome := runFailed(errRunAborted)
	defer func() { s.updateJobLastRun(ctx, jobID, startTime, outcome) }()

	outcome = s.runDiscoveryJob(job.Config.Name, config)
	logging.Info("Discovery job finished", logSchedule, job.Config.Name, logScheduleID, jobID,
		logStatus, outcome.status, logDuration, time.Since(startTime).Round(time.Millisecond))
}

// runDiscoveryJob runs one discovery of the job's network, waits for it to
// finish and returns how it went.
func (s *Scheduler) runDiscoveryJob(name string, config DiscoveryJobConfig) runOutcome {
	// Resolve network CIDR and discovery method from the database when the
	// stored config only carries a network UUID (as written by buildScheduleJobConfig).
	network, method, err := s.resolveDiscoveryTarget(name, config)
	if err != nil {
		return gateOutcome(err)
	}

	discoveryConfig := discovery.Config{
		Network:     network,
		Method:      method,
		DetectOS:    config.DetectOS,
		Timeout:     time.Duration(config.Timeout) * time.Second,
		Concurrency: config.Concurrency,
	}
	// Bug 3: forward the registered network UUID so the engine can persist
	// network_id on the discovery_jobs row it creates internally.
	if config.NetworkID != "" {
		if uid, err := uuid.Parse(config.NetworkID); err == nil {
			discoveryConfig.NetworkID = &uid
		}
	}

	// Discover saves the job and runs nmap in the background; the run's
	// outcome is that of the job, so wait for it. Stopping the scheduler ends
	// the wait.
	ctx := s.lifetimeContext()
	discoveryJob, err := s.discovery.Discover(ctx, &discoveryConfig)
	if errors.Is(err, db.ErrDiscoveryAlreadyRunning) {
		// A manual run, or another schedule, is still discovering this
		// network; the next tick tries again.
		logging.Warn("Discovery job skipped: the network already has a discovery running",
			logSchedule, name, logNetwork, network)
		return runSkipped()
	}
	if err != nil {
		logFailure(slog.LevelError, "Discovery job failed to start", err, logSchedule, name, logNetwork, network)
		return runFailed(err)
	}
	err = s.discovery.WaitForCompletion(ctx, discoveryJob.ID, discoveryWaitTimeout(config))
	if err != nil {
		logFailure(slog.LevelError, "Discovery job did not complete", err,
			logSchedule, name, logNetwork, network, logDiscoveryID, discoveryJob.ID)
		return discoveryWaitOutcome(err)
	}
	return runSucceeded()
}

// executeScanJob executes a scan job.
func (s *Scheduler) executeScanJob(jobID uuid.UUID, config *ScanJobConfig) {
	defer func() {
		if r := recover(); r != nil {
			logPanicked("Panic in scan job", r, logScheduleID, jobID)
			// Ensure job is marked as not running
			s.cleanupJobExecution(jobID)
		}
	}()

	job, shouldContinue := s.prepareJobExecution(jobID)
	if !shouldContinue {
		return
	}

	defer s.cleanupJobExecution(jobID)

	startTime := job.LastRun
	logging.Info("Executing scan job", logSchedule, job.Config.Name, logScheduleID, jobID)
	ctx := context.Background()

	// Always record the run when the job finishes (success or failure). A
	// run that panics records the default outcome.
	outcome := runFailed(errRunAborted)
	defer func() { s.updateJobLastRun(ctx, jobID, startTime, outcome) }()

	outcome = s.runScanJob(s.lifetimeContext(), job.Config.Name, config)
	logging.Info("Scan job finished", logSchedule, job.Config.Name, logScheduleID, jobID,
		logStatus, outcome.status, logDuration, time.Since(startTime).Round(time.Millisecond))
}

// runScanJob runs one scan of the hosts config selects and returns how it
// went.
func (s *Scheduler) runScanJob(ctx context.Context, name string, config *ScanJobConfig) runOutcome {
	// Resolve network CIDR from the database when the stored config only carries a
	// network UUID (as written by buildScheduleJobConfig).  Without this, Networks
	// stays nil and getHostsToScan scans every host in the database. The cron
	// entry passes the same config on every tick, so resolve into a per-run
	// copy: each run must look the network up, and re-check its flags, again.
	runCfg := *config
	runCfg.Name = name
	if len(runCfg.Networks) == 0 && runCfg.NetworkID != "" {
		cidr, err := s.resolveScanNetwork(name, runCfg.NetworkID)
		if err != nil {
			return gateOutcome(err)
		}
		runCfg.Networks = []string{cidr}
	}

	if err := scanning.ValidateTargetFamilies(runCfg.Networks...); err != nil {
		return runFailed(err)
	}

	if runCfg.DiscoverFirst {
		// The scheduler's own context, so stopping it ends the wait.
		s.discoverBeforeScan(s.lifetimeContext(), &runCfg)
	}

	// Get hosts to scan based on configuration
	hosts, err := s.getHostsToScan(ctx, &runCfg)
	if err != nil {
		logFailure(slog.LevelError, "Scan job failed to get hosts", err, logSchedule, name)
		return runFailed(fmt.Errorf("get hosts to scan: %w", err))
	}

	if len(hosts) == 0 {
		logging.Info("Scan job found no hosts to scan", logSchedule, name)
		return runSucceeded()
	}

	hosts, err = s.dropExcludedHosts(ctx, name, hosts)
	if err != nil {
		logFailure(slog.LevelError, "Scan job failed to load network exclusions", err, logSchedule, name)
		return runFailed(fmt.Errorf("load network exclusions: %w", err))
	}
	if len(hosts) == 0 {
		logging.Info("Scan job skipped: every host it selected is covered by a network exclusion", logSchedule, name)
		return runSucceeded()
	}

	if err := services.ValidateScanHosts(hosts); err != nil {
		return runFailed(err)
	}
	logging.Info("Scan job found hosts to scan", logSchedule, name, logHosts, len(hosts))

	// Process hosts for scanning (bounded concurrency, results persisted by RunScanWithContext).
	succeeded, failed, err := s.processHostsForScanning(ctx, hosts, &runCfg)
	if err != nil {
		return runFailed(err)
	}
	outcome := hostScanOutcome(len(hosts), succeeded, failed)
	if outcome.err != nil {
		// Host scans cut short by a stopping scheduler are not a failure to report.
		level := slog.LevelError
		if ctx.Err() != nil {
			level = slog.LevelInfo
		}
		logFailure(level, "Scan job failed", outcome.err, logSchedule, name,
			logHosts, len(hosts), "succeeded", succeeded, "failed", failed)
	}
	return outcome
}

// prepareJobExecution validates and prepares a job for execution.
// The Running check and set are performed under a single write lock to
// prevent two goroutines from both seeing Running=false and proceeding.
func (s *Scheduler) prepareJobExecution(jobID uuid.UUID) (*ScheduledJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, exists := s.jobs[jobID]
	if !exists || !job.Config.Enabled {
		return nil, false
	}

	if job.Running {
		logging.Warn("Scheduled job is already running, skipping this run",
			logSchedule, job.Config.Name, logScheduleID, jobID, logType, job.Config.Type)
		return nil, false
	}

	job.Running = true
	job.LastRun = time.Now()
	return job, true
}

// cleanupJobExecution marks the job as no longer running, and forgets a job
// that was dropped while it ran.
func (s *Scheduler) cleanupJobExecution(jobID uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, exists := s.jobs[jobID]
	if !exists {
		return
	}
	job.Running = false
	if job.dropped {
		delete(s.jobs, jobID)
	}
}

// errNoProfileManager fails a scan run on a scheduler without profiles.
var errNoProfileManager = errors.New("no profile manager configured")

// processHostsForScanning runs scans against each host using the appropriate profile.
// Scans are dispatched concurrently, bounded by s.maxConcurrentScans, so that a
// large host list does not open an unbounded number of nmap processes at once.
// It returns how many host scans succeeded and how many failed; a host it
// could not scan (its profile lookup failed) counts as failed, a host with no
// profile as neither.
func (s *Scheduler) processHostsForScanning(
	ctx context.Context, hosts []*db.Host, config *ScanJobConfig,
) (succeeded, failed int, err error) {
	if s.profiles == nil {
		logging.Error("Scan job failed: no profile manager configured", logSchedule, config.Name)
		return 0, 0, errNoProfileManager
	}

	if len(hosts) == 0 {
		return 0, 0, nil
	}

	if s.scanQueue != nil {
		succeeded, failed = s.processHostsViaQueue(ctx, hosts, config)
		return succeeded, failed, ctx.Err()
	}

	// sem is a counting semaphore that limits concurrent scans.
	sem := make(chan struct{}, s.maxConcurrentScans)
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	tally := func(ok bool) {
		mu.Lock()
		defer mu.Unlock()
		if ok {
			succeeded++
		} else {
			failed++
		}
	}

hostLoop:
	for i, host := range hosts {
		// Check for context cancellation before starting the next goroutine.
		if ctx.Err() != nil {
			logging.Info("Scan job canceled", logSchedule, config.Name, "dispatched", i, logHosts, len(hosts))
			break
		}

		profile, err := s.hostProfile(ctx, host, config.ProfileID)
		if err != nil {
			tally(false)
			continue
		}
		if profile == nil {
			continue
		}

		// Acquire semaphore slot (blocks when maxConcurrentScans are already running).
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			logging.Info("Scan job canceled while waiting to scan a host",
				logSchedule, config.Name, "dispatched", i, logHosts, len(hosts))
			break hostLoop
		}

		wg.Add(1)
		go func(h *db.Host, pID string, scanConfig *scanning.ScanConfig) {
			// Releasing the slot and wg.Done are registered first so they run
			// last (LIFO): a panicked scan is tallied before the caller's
			// wg.Wait returns and reads the counts.
			defer wg.Done()
			defer func() { <-sem }() // release semaphore slot
			defer func() {
				if r := recover(); r != nil {
					logPanicked("Panic while scanning host", r, logSchedule, config.Name, logHost, h.IPAddress.String())
					tally(false)
				}
			}()

			osFamily := "unknown"
			if h.OSFamily != nil {
				osFamily = *h.OSFamily
			}

			identifyHostScan(scanConfig, config, h)

			logging.Debug("Scanning host", logSchedule, config.Name, logHost, h.IPAddress.String(),
				"os_family", osFamily, logProfile, pID, "ports", scanConfig.Ports, "scan_type", scanConfig.ScanType)

			result, err := s.scanExecutor()(ctx, scanConfig, s.db)
			if err != nil {
				logFailure(slog.LevelWarn, "Failed to scan host", err,
					logSchedule, config.Name, logHost, h.IPAddress.String(), logProfile, pID)
				tally(false)
				return
			}
			tally(true)

			logging.Debug("Completed scan of host", logSchedule, config.Name, logHost, h.IPAddress.String(),
				"hosts_total", result.Stats.Total, "hosts_up", result.Stats.Up)
		}(host, profile.ID, hostScanConfig(profile, host))
	}

	// Wait for all in-flight scans to finish before returning.
	wg.Wait()
	return succeeded, failed, nil
}

// processHostsViaQueue submits scan jobs to the ScanQueue and waits for all
// results before returning. This allows the scheduler to leverage the queue's
// bounded worker pool instead of managing its own goroutines. It returns how
// many host scans succeeded and how many failed, counting a host whose
// profile lookup or submission failed as failed.
func (s *Scheduler) processHostsViaQueue(
	ctx context.Context, hosts []*db.Host, config *ScanJobConfig,
) (succeeded, failed int) {
	// Bound this run's outstanding work so a long schedule leaves space for
	// API scans and discovery. Late callbacks can always write to results.
	stats := s.scanQueue.Stats()
	limit := min(stats.MaxConcurrent, max(1, stats.MaxQueueSize/2))
	results := make(chan error, limit)
	outstanding := 0
	collect := func() bool {
		select {
		case err := <-results:
			outstanding--
			ok, bad := tallyHostScan(err)
			succeeded += ok
			failed += bad
			return true
		case <-ctx.Done():
			return false
		case <-s.scanQueue.Done():
			failed += outstanding
			return false
		}
	}

	for i, host := range hosts {
		// Check for context cancellation before submitting the next job.
		if ctx.Err() != nil {
			logging.Info("Scan job canceled", logSchedule, config.Name, "processed", i, logHosts, len(hosts))
			break
		}
		if outstanding == limit && !collect() {
			if ctx.Err() == nil {
				failed += len(hosts) - i
			}
			return succeeded, failed
		}

		profile, err := s.hostProfile(ctx, host, config.ProfileID)
		if err != nil {
			failed++
			continue
		}
		if profile == nil {
			continue
		}

		hostIP := host.IPAddress.String()
		job := s.newScheduledScanJob(profile, host, config, results)
		if err := s.scanQueue.SubmitWait(ctx, job); err != nil {
			logFailure(slog.LevelWarn, "Could not submit the remaining host scans", err,
				logSchedule, config.Name, "remaining", len(hosts)-i, logHost, hostIP)
			failed += len(hosts) - i
			break
		}

		outstanding++
		logging.Debug("Submitted host scan to queue",
			logSchedule, config.Name, logHost, hostIP, logProfile, profile.ID, "job_id", job.ID())
	}

	for outstanding > 0 {
		if !collect() {
			break
		}
	}
	return succeeded, failed
}

// errAddressLost reports a queued host scan that did not run because the host
// no longer held its address when the scan was due to start.
var errAddressLost = errors.New("host no longer holds its address")

// tallyHostScan counts the outcome of one queued host scan. A host that lost
// its address was skipped, so it counts as neither.
func tallyHostScan(err error) (succeeded, failed int) {
	switch {
	case errors.Is(err, errAddressLost):
		return 0, 0
	case err != nil:
		return 0, 1
	default:
		return 1, 0
	}
}

// newScheduledScanJob builds the queue job that scans host with profile and
// sends its outcome to results. The job can wait hours for a worker, so it
// checks the host's address again when it starts.
func (s *Scheduler) newScheduledScanJob(
	profile *db.ScanProfile, host *db.Host, config *ScanJobConfig, results chan<- error,
) *scanning.ScanJob {
	runner := s.scanExecutor()
	scanConfig := hostScanConfig(profile, host)
	identifyHostScan(scanConfig, config, host)
	jobID := fmt.Sprintf("sched-%s-%s", host.ID, host.IPAddress)
	// The job runs and reports on one goroutine, so addressLost needs no lock.
	// The queue would count an error as a failed job, and a skip is not one.
	addressLost := false
	run := func(ctx context.Context, cfg *scanning.ScanConfig, database *db.DB) (*scanning.ScanResult, error) {
		holds, err := s.holdsAddress(ctx, host)
		if err != nil {
			return nil, err
		}
		if !holds {
			addressLost = true
			return nil, nil
		}
		return runner(ctx, cfg, database)
	}
	return scanning.NewScanJob(jobID, scanConfig, s.db, run, func(result *scanning.ScanResult, err error) {
		if addressLost {
			results <- errAddressLost
			return
		}
		// The queue logs a failed job itself.
		if err == nil && result != nil {
			logging.Debug("Queued host scan completed",
				logSchedule, config.Name, "job_id", jobID, "hosts_up", result.Stats.Up)
		}
		results <- err
	})
}

// hostScanConfig configures a scheduled scan of host with profile.
func hostScanConfig(profile *db.ScanProfile, host *db.Host) *scanning.ScanConfig {
	cfg := services.ProfileScanConfig(profile, host.IPAddress.String())
	cfg.Concurrency = 1
	return cfg
}

// hostProfile returns the profile to scan host with, after logging why when
// there is none: a nil profile and error when no profile suits the host or it
// lost its address since the run selected it, an error when its address or
// profile could not be looked up.
func (s *Scheduler) hostProfile(ctx context.Context, host *db.Host, configProfileID string) (*db.ScanProfile, error) {
	if holds, err := s.holdsAddress(ctx, host); err != nil || !holds {
		return nil, err
	}
	profileID := s.selectProfileForHost(ctx, host, configProfileID)
	if profileID == "" {
		return nil, nil
	}
	profile, err := s.profiles.GetByID(ctx, profileID)
	if err != nil {
		logFailure(slog.LevelWarn, "Failed to get the profile for host", err,
			logProfile, profileID, logHost, host.IPAddress.String())
		return nil, err
	}
	return profile, nil
}

// holdsAddress reports whether host still has the address the run selected it
// with, logging when it does not. A run can take hours, and scanning the
// address after another host took it over would probe that host instead.
func (s *Scheduler) holdsAddress(ctx context.Context, host *db.Host) (bool, error) {
	if s.db == nil {
		return true, nil
	}
	holds, err := s.repo().HostHoldsAddress(ctx, host.ID, host.IPAddress)
	switch {
	case err != nil:
		logFailure(slog.LevelWarn, "Not scanning host: its address could not be checked", err,
			logHostID, host.ID, logHost, host.IPAddress.String())
	case !holds:
		logging.Info("Host is gone or no longer holds its address, skipping",
			logHostID, host.ID, logHost, host.IPAddress.String())
	}
	return holds, err
}

// selectProfileForHost selects the appropriate profile for a host. It returns
// "", after logging why, when there is none.
func (s *Scheduler) selectProfileForHost(ctx context.Context, host *db.Host, configProfileID string) string {
	profileID := configProfileID
	if profileID == "" || profileID == "auto" {
		// Auto-select profile based on OS
		profile, err := s.profiles.SelectBestProfile(ctx, host)
		if err != nil {
			logFailure(slog.LevelWarn, "No profile available for host, skipping", err,
				logHost, host.IPAddress.String())
			return ""
		}
		profileID = profile.ID
	}
	return profileID
}

// getHostsToScan returns hosts that should be scanned based on configuration.
func (s *Scheduler) getHostsToScan(ctx context.Context, config *ScanJobConfig) ([]*db.Host, error) {
	return s.repo().HostsForScheduledScan(ctx, scheduledScanFilter(config))
}

// dropExcludedHosts returns the hosts no enabled network exclusion covers,
// logging how many it dropped. It fails when the exclusions cannot be read,
// so a scheduled scan never probes a host it may not touch.
func (s *Scheduler) dropExcludedHosts(ctx context.Context, jobName string, hosts []*db.Host) ([]*db.Host, error) {
	if s.db == nil {
		return hosts, nil
	}
	targets := make([]string, len(hosts))
	for i, host := range hosts {
		targets[i] = host.IPAddress.String()
	}
	excluded, err := db.NewNetworkRepository(s.db).ApplicableExclusions(ctx, targets)
	if err != nil {
		return nil, err
	}
	kept := make([]*db.Host, 0, len(hosts))
	for _, host := range hosts {
		if !excluded.Contains(host.IPAddress.IP) {
			kept = append(kept, host)
		}
	}
	if dropped := len(hosts) - len(kept); dropped > 0 {
		logging.Info("Scan job skips hosts covered by a network exclusion", logSchedule, jobName, "skipped", dropped)
	}
	return kept, nil
}

// scheduledScanFilter translates a scan job's host selection into the
// repository's filter.
func scheduledScanFilter(config *ScanJobConfig) db.ScheduledScanFilter {
	return db.ScheduledScanFilter{
		LiveHostsOnly: config.LiveHostsOnly,
		MaxAgeHours:   config.MaxAge,
		OSFamily:      config.OSFamily,
		Networks:      config.Networks,
	}
}

// loadScheduledJobs loads scheduled jobs from the database.
func (s *Scheduler) loadScheduledJobs() error {
	jobs, skipped, err := s.repo().ListEnabledScheduledJobs(s.ctx)
	for _, rowErr := range skipped {
		logging.Error("Failed to read scheduled job", logError, rowErr)
	}
	for _, job := range jobs {
		if procErr := s.processScheduledJob(job); procErr != nil {
			logging.Error("Failed to schedule job",
				logSchedule, job.Name, logScheduleID, job.ID, logType, job.Type, logError, procErr)
		}
	}
	return err
}

// Reload brings a running scheduler in line with the scheduled_jobs table: it
// registers jobs that were created or enabled since the last load, replaces
// those whose schedule or configuration changed, and drops those that were
// disabled or deleted. Jobs that did not change keep their cron entry. A run
// that is already in progress is not interrupted.
//
// Reload does nothing before Start, which loads every job itself.
func (s *Scheduler) Reload(ctx context.Context) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	s.mu.RLock()
	running := s.running
	s.mu.RUnlock()
	if !running {
		return nil
	}

	jobs, skipped, err := s.repo().ListEnabledScheduledJobs(ctx)
	for _, rowErr := range skipped {
		logging.Error("Failed to read scheduled job", logError, rowErr)
	}
	if err != nil {
		return fmt.Errorf("failed to load scheduled jobs: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.running {
		return nil
	}

	wanted := make(map[uuid.UUID]struct{}, len(jobs))
	for _, job := range jobs {
		wanted[job.ID] = struct{}{}
		s.syncJob(job)
	}

	// An unreadable row cannot be told apart from a deleted one, so nothing is
	// dropped while any row was skipped.
	if len(skipped) > 0 {
		return fmt.Errorf("%d scheduled jobs could not be read, so no job was dropped: %w",
			len(skipped), errors.Join(skipped...))
	}
	for id, job := range s.jobs {
		if _, ok := wanted[id]; !ok {
			s.dropJob(id, job)
		}
	}
	return nil
}

// dropJob unregisters a job that is no longer enabled. A job that is running
// stays in memory, marked as dropped, until its run ends: if it is enabled
// again before then, the run in progress still blocks an overlapping one. The
// caller must hold s.mu.
func (s *Scheduler) dropJob(id uuid.UUID, job *ScheduledJob) {
	if job.dropped {
		return
	}
	s.cron.Remove(job.CronID)
	logging.Info("Removed scheduled job", logSchedule, job.Config.Name, logScheduleID, id)

	if !job.Running {
		delete(s.jobs, id)
		return
	}
	disabled := *job.Config
	disabled.Enabled = false
	job.Config = &disabled
	job.dropped = true
}

// syncJob registers job, or replaces its registration when the stored job
// differs from the one in memory. The caller must hold s.mu.
func (s *Scheduler) syncJob(job *db.ScheduledJob) {
	current, exists := s.jobs[job.ID]
	if exists && sameScheduledJob(current.Config, job) {
		return
	}

	// Register the new entry first: if it is rejected, the old one stays.
	cronID, err := s.addJobToCronScheduler(job)
	if err != nil {
		logging.Error("Failed to schedule job",
			logSchedule, job.Name, logScheduleID, job.ID, logType, job.Type, logError, err)
		return
	}
	if exists && !current.dropped {
		s.cron.Remove(current.CronID)
	}

	s.storeJobInMemory(job, cronID)
	if exists {
		s.jobs[job.ID].Running = current.Running
		s.jobs[job.ID].LastRun = current.LastRun
		logging.Info("Updated scheduled job",
			logSchedule, job.Name, logScheduleID, job.ID, logType, job.Type, logCron, job.CronExpression)
		return
	}
	logging.Info("Added scheduled job",
		logSchedule, job.Name, logScheduleID, job.ID, logType, job.Type, logCron, job.CronExpression)
}

// sameScheduledJob reports whether a and b would be registered identically.
func sameScheduledJob(a, b *db.ScheduledJob) bool {
	return a.Enabled == b.Enabled &&
		a.Name == b.Name &&
		a.Type == b.Type &&
		a.CronExpression == b.CronExpression &&
		bytes.Equal(a.Config, b.Config)
}

// processScheduledJob adds a loaded job to cron and to the in-memory map.
func (s *Scheduler) processScheduledJob(job *db.ScheduledJob) error {
	cronID, err := s.addJobToCronScheduler(job)
	if err != nil {
		return fmt.Errorf("failed to add job %s to cron: %w", job.Name, err)
	}

	s.storeJobInMemory(job, cronID)
	return nil
}

// addJobToCronScheduler adds a job to the cron scheduler based on its type.
func (s *Scheduler) addJobToCronScheduler(job *db.ScheduledJob) (cron.EntryID, error) {
	run, err := s.jobRunner(job)
	if err != nil {
		return 0, err
	}
	return s.cron.AddFunc(job.CronExpression, run)
}

// jobRunner returns what one run of job does: what its cron entry calls on
// each tick, and RunNow calls once.
func (s *Scheduler) jobRunner(job *db.ScheduledJob) (func(), error) {
	switch job.Type {
	case db.ScheduledJobTypeDiscovery:
		return s.discoveryJobRunner(job)
	case db.ScheduledJobTypeScan:
		return s.scanJobRunner(job)
	case db.ScheduledJobTypeSmartScan:
		return s.smartScanJobRunner(job)
	default:
		return nil, fmt.Errorf("unknown job type: %s", job.Type)
	}
}

// addDiscoveryJobToCron adds a discovery job to the cron scheduler.
func (s *Scheduler) addDiscoveryJobToCron(job *db.ScheduledJob) (cron.EntryID, error) {
	run, err := s.discoveryJobRunner(job)
	if err != nil {
		return 0, err
	}
	return s.cron.AddFunc(job.CronExpression, run)
}

// addScanJobToCron adds a scan job to the cron scheduler.
func (s *Scheduler) addScanJobToCron(job *db.ScheduledJob) (cron.EntryID, error) {
	run, err := s.scanJobRunner(job)
	if err != nil {
		return 0, err
	}
	return s.cron.AddFunc(job.CronExpression, run)
}

// addSmartScanJobToCron adds a smart_scan job to the cron scheduler.
func (s *Scheduler) addSmartScanJobToCron(job *db.ScheduledJob) (cron.EntryID, error) {
	run, err := s.smartScanJobRunner(job)
	if err != nil {
		return 0, err
	}
	return s.cron.AddFunc(job.CronExpression, run)
}

func (s *Scheduler) discoveryJobRunner(job *db.ScheduledJob) (func(), error) {
	var config DiscoveryJobConfig
	if err := json.Unmarshal([]byte(job.Config), &config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal discovery config: %w", err)
	}
	return func() { s.executeDiscoveryJob(job.ID, config) }, nil
}

func (s *Scheduler) scanJobRunner(job *db.ScheduledJob) (func(), error) {
	var config ScanJobConfig
	if err := json.Unmarshal([]byte(job.Config), &config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal scan config: %w", err)
	}
	return func() { s.executeScanJob(job.ID, &config) }, nil
}

func (s *Scheduler) smartScanJobRunner(job *db.ScheduledJob) (func(), error) {
	var config SmartScanJobConfig
	if err := json.Unmarshal([]byte(job.Config), &config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal smart scan config: %w", err)
	}
	return func() { s.executeSmartScanJob(job.ID, config) }, nil
}

// ErrJobNotScheduled is returned by RunNow for a job the scheduler has not
// loaded: unknown, disabled or deleted. Its code is CodeConflict.
var ErrJobNotScheduled error = apierrors.NewScanError(apierrors.CodeConflict,
	"schedule is not active in the scheduler")

// ErrJobRunning is returned by RunNow for a job whose previous run has not
// finished. Its code is CodeConflict.
var ErrJobRunning error = apierrors.NewScanError(apierrors.CodeConflict, "schedule is already running")

// The schedule service starts runs through this interface; a type assertion
// there would otherwise fail silently if RunNow's signature drifted.
var _ services.ScheduleRunner = (*Scheduler)(nil)

// RunNow runs a loaded job once, right away and outside its cron schedule,
// through the same runner its cron entry calls. It returns as soon as the run
// has started.
func (s *Scheduler) RunNow(id uuid.UUID) error {
	s.mu.RLock()
	job, ok := s.jobs[id]
	var config *db.ScheduledJob
	running, dropped := false, false
	if ok {
		config, running, dropped = job.Config, job.Running, job.dropped
	}
	s.mu.RUnlock()

	if !ok || dropped {
		return ErrJobNotScheduled
	}
	if running {
		return ErrJobRunning
	}
	run, err := s.jobRunner(config)
	if err != nil {
		return err
	}
	go run()
	return nil
}

// defaultSmartScanScoreThreshold is the knowledge score below which a smart
// scan schedule re-scans hosts when it sets no threshold of its own.
const defaultSmartScanScoreThreshold = 80

// smartScanScoreThreshold applies SmartScanJobConfig's documented default:
// a schedule with no threshold uses defaultSmartScanScoreThreshold. The batch
// itself would read 0 as "no score filter".
func smartScanScoreThreshold(threshold int) int {
	if threshold <= 0 {
		return defaultSmartScanScoreThreshold
	}
	return threshold
}

// executeSmartScanJob runs a scheduled smart scan by calling QueueBatch.
func (s *Scheduler) executeSmartScanJob(jobID uuid.UUID, config SmartScanJobConfig) {
	if s.smartScan == nil {
		logging.Error("Smart scan job skipped: no smart scan service configured", logScheduleID, jobID)
		return
	}

	// Claim the job like the other types: a second run while this one queues
	// is refused, and the run is recorded as the job's last run.
	job, shouldContinue := s.prepareJobExecution(jobID)
	if !shouldContinue {
		return
	}
	defer s.cleanupJobExecution(jobID)

	outcome := runFailed(errRunAborted)
	if s.db != nil {
		defer func() { s.updateJobLastRun(context.Background(), jobID, job.LastRun, outcome) }()
	}

	outcome = s.runSmartScanJob(jobID, config)
}

// runSmartScanJob queues one batch of smart scans and returns how it went.
func (s *Scheduler) runSmartScanJob(jobID uuid.UUID, config SmartScanJobConfig) runOutcome {
	ctx, cancel := context.WithTimeout(s.ctx, smartScanJobTimeout)
	defer cancel()

	if err := scanning.ValidateTargetFamilies(config.NetworkCIDR); err != nil {
		return runFailed(err)
	}
	if config.NetworkCIDR != "" {
		allowed, err := s.cidrScanAllowed(ctx, config.NetworkCIDR)
		if err != nil {
			logFailure(slog.LevelError, "Smart scan job failed to check its network", err,
				logScheduleID, jobID, logNetwork, config.NetworkCIDR)
			return runFailed(fmt.Errorf("check network %s: %w", config.NetworkCIDR, err))
		}
		if !allowed {
			logging.Info("Smart scan job skipped: the network is disabled or has scanning disabled",
				logScheduleID, jobID, logNetwork, config.NetworkCIDR)
			return runSkipped()
		}
	}

	filter := services.BatchFilter{
		NetworkCIDR:       config.NetworkCIDR,
		Limit:             config.Limit,
		Source:            db.ScanSourceScheduled,
		ScoreThreshold:    smartScanScoreThreshold(config.ScoreThreshold),
		FillGaps:          config.ScoreThreshold <= 0,
		MaxStalenessHours: config.MaxStalenessHours,
	}

	result, err := s.smartScan.QueueBatch(ctx, filter)
	if err != nil {
		logFailure(slog.LevelError, "Smart scan job failed", err, logScheduleID, jobID)
		return runFailed(err)
	}
	logging.Info("Smart scan job finished",
		logScheduleID, jobID, "queued", result.Queued, "skipped", result.Skipped)
	return runSucceeded()
}

// lifetimeContext is canceled when the scheduler stops.
func (s *Scheduler) lifetimeContext() context.Context {
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// discoverBeforeScan runs the discovery of a DiscoverFirst scan job's network
// and waits for it, so the hosts it finds are scanned in this run. The
// network's own discovery method is used. Every failure is logged and the
// scan goes ahead on the hosts already known: a missed discovery must not
// also cost the scan.
func (s *Scheduler) discoverBeforeScan(ctx context.Context, config *ScanJobConfig) {
	target := DiscoveryJobConfig{NetworkID: config.NetworkID}
	if target.NetworkID == "" && len(config.Networks) > 0 {
		target.Network = config.Networks[0]
	}
	network, method, err := s.resolveDiscoveryTarget(config.Name, target)
	if err != nil {
		return
	}
	if s.discovery == nil {
		logging.Warn("No discovery engine; scanning known hosts only", logSchedule, config.Name)
		return
	}

	discoveryConfig := discovery.Config{Network: network, Method: method}
	if id, err := uuid.Parse(config.NetworkID); err == nil {
		discoveryConfig.NetworkID = &id
	}
	job, err := s.discovery.Discover(ctx, &discoveryConfig)
	if errors.Is(err, db.ErrDiscoveryAlreadyRunning) {
		logging.Warn("The network already has a discovery running; scanning known hosts only",
			logSchedule, config.Name, logNetwork, network)
		return
	}
	if err != nil {
		logFailure(slog.LevelWarn, "Discovery before the scan failed to start; scanning known hosts only", err,
			logSchedule, config.Name, logNetwork, network)
		return
	}
	if err := s.discovery.WaitForCompletion(ctx, job.ID, discoverFirstTimeout); err != nil {
		logFailure(slog.LevelWarn, "Discovery before the scan did not complete; scanning known hosts only", err,
			logSchedule, config.Name, logNetwork, network, logDiscoveryID, job.ID)
		return
	}
	logging.Info("Discovery completed before the scan",
		logSchedule, config.Name, logNetwork, network, logDiscoveryID, job.ID)
}

// resolveDiscoveryTarget returns the CIDR and method a discovery job should
// run with. It returns an error, after logging why, when the job must not
// run: one wrapping errNetworkGated when the registered network it targets —
// by id or by CIDR — is gone or has discovery disabled, any other when the
// network could not be looked up.
func (s *Scheduler) resolveDiscoveryTarget(
	jobName string, config DiscoveryJobConfig,
) (network, method string, err error) {
	if config.Network == "" && config.NetworkID != "" {
		network, method, err = s.resolveDiscoveryNetwork(jobName, config.NetworkID)
		// The job's own method wins; the network's is the default.
		if err == nil && config.Method != "" {
			method, err = db.DiscoveryJobMethod(config.Method)
		}
		return network, method, err
	}
	if config.Network != "" {
		allowed, err := s.cidrDiscoveryAllowed(context.Background(), config.Network)
		if err != nil {
			logFailure(slog.LevelError, "Discovery failed to check its network", err,
				logSchedule, jobName, logNetwork, config.Network)
			return "", "", fmt.Errorf("check network %s: %w", config.Network, err)
		}
		if !allowed {
			logging.Info("Discovery skipped: the network has discovery disabled",
				logSchedule, jobName, logNetwork, config.Network)
			return "", "", fmt.Errorf("network %s has discovery disabled: %w", config.Network, errNetworkGated)
		}
	}
	method, err = db.DiscoveryJobMethod(config.Method)
	return config.Network, method, err
}

// resolveDiscoveryNetwork looks up a discovery job's network by id. Its
// error, logged here, wraps errNetworkGated when the network is gone or has
// discovery disabled (is_active is its "enabled for discovery" switch).
func (s *Scheduler) resolveDiscoveryNetwork(jobName, networkID string) (cidr, method string, err error) {
	cidr, method, isActive, err := s.repo().NetworkDiscoveryTarget(context.Background(), networkID)
	if err != nil {
		logFailure(networkLookupLevel(err), "Discovery failed to look up its network", err,
			logSchedule, jobName, logNetworkID, networkID)
		return "", "", networkLookupError(networkID, err)
	}
	if !isActive {
		logging.Info("Discovery skipped: the network has discovery disabled",
			logSchedule, jobName, logNetworkID, networkID)
		return "", "", fmt.Errorf("network %s has discovery disabled: %w", networkID, errNetworkGated)
	}
	return cidr, method, nil
}

// resolveScanNetwork looks up a scan job's network by id. Its error, logged
// here, wraps errNetworkGated when the network is gone or is not a scan
// target: a scan needs it active with scanning enabled.
func (s *Scheduler) resolveScanNetwork(jobName, networkID string) (cidr string, err error) {
	cidr, scanAllowed, err := s.repo().NetworkScanTarget(context.Background(), networkID)
	if err != nil {
		logFailure(networkLookupLevel(err), "Scan job failed to look up its network", err,
			logSchedule, jobName, logNetworkID, networkID)
		return "", networkLookupError(networkID, err)
	}
	if !scanAllowed {
		logging.Info("Scan job skipped: the network is disabled or has scanning disabled",
			logSchedule, jobName, logNetworkID, networkID)
		return "", fmt.Errorf("network %s is disabled or has scanning disabled: %w", networkID, errNetworkGated)
	}
	return cidr, nil
}

// networkLookupError is the error of a failed lookup of network networkID: a
// network that no longer exists gates the run off, any other error fails it.
func networkLookupError(networkID string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("network %s no longer exists: %w", networkID, errNetworkGated)
	}
	return fmt.Errorf("look up network %s: %w", networkID, err)
}

// registeredNetworkFlags looks up the registered network whose CIDR is cidr
// (normalised, so host bits are ignored) and returns its flags. found is
// false when no registered network has that CIDR.
func (s *Scheduler) registeredNetworkFlags(
	ctx context.Context, cidr string,
) (found, isActive, scanEnabled bool, err error) {
	return s.repo().RegisteredNetworkFlags(ctx, cidr)
}

// cidrScanAllowed reports whether scans may target cidr. A CIDR that is not a
// registered network is allowed; a registered one must be active with
// scanning enabled.
func (s *Scheduler) cidrScanAllowed(ctx context.Context, cidr string) (bool, error) {
	found, isActive, scanEnabled, err := s.registeredNetworkFlags(ctx, cidr)
	if err != nil {
		return false, err
	}
	return !found || (isActive && scanEnabled), nil
}

// cidrDiscoveryAllowed reports whether discovery may target cidr. A CIDR that
// is not a registered network is allowed; a registered one must be active.
func (s *Scheduler) cidrDiscoveryAllowed(ctx context.Context, cidr string) (bool, error) {
	found, isActive, _, err := s.registeredNetworkFlags(ctx, cidr)
	if err != nil {
		return false, err
	}
	return !found || isActive, nil
}

// storeJobInMemory stores the job in the scheduler's memory.
// storeJobInMemory stores a job in the in-memory map.
// IMPORTANT: This function must be called with s.mu held by the caller.
func (s *Scheduler) storeJobInMemory(job *db.ScheduledJob, cronID cron.EntryID) {
	// Calculate next run time using standard parser
	schedule, _ := cron.ParseStandard(job.CronExpression)
	nextRun := schedule.Next(time.Now())

	// Store in memory (caller must hold s.mu)
	s.jobs[job.ID] = &ScheduledJob{
		ID:      job.ID,
		CronID:  cronID,
		Config:  job,
		NextRun: nextRun,
	}
}

// saveScheduledJob saves a scheduled job to the database.
func (s *Scheduler) saveScheduledJob(ctx context.Context, job *db.ScheduledJob) error {
	return s.repo().InsertScheduledJob(ctx, job)
}

// deleteScheduledJob deletes a scheduled job from the database.
func (s *Scheduler) deleteScheduledJob(ctx context.Context, jobID uuid.UUID) error {
	return s.repo().DeleteScheduledJob(ctx, jobID)
}

// updateJobLastRun records a finished run of a scheduled job that started at
// lastRun: its outcome and duration, and the recalculated next_run. It also
// refreshes the in-memory NextRun field so the scheduler's state stays
// consistent.
func (s *Scheduler) updateJobLastRun(ctx context.Context, jobID uuid.UUID, lastRun time.Time, outcome runOutcome) {
	// Derive the next run time from the cron expression stored in the job config.
	nextRun := s.calculateNextRun(jobID, lastRun)

	run := db.ScheduledJobRun{
		LastRun: lastRun, NextRun: nextRun, Status: outcome.status, Duration: time.Since(lastRun),
	}
	if outcome.err != nil {
		run.Error = outcome.err.Error()
	}
	if err := s.repo().UpdateScheduledJobRun(ctx, jobID, run); err != nil {
		logging.Error("Failed to record the run of a scheduled job", logScheduleID, jobID, logError, err)
		return
	}

	// Keep the in-memory entry consistent.
	s.updateJobNextRunInMemory(jobID, nextRun)
}

// calculateNextRun computes the next scheduled run time for a job by parsing
// its cron expression from the in-memory registry. Falls back to 0 time when
// the job is not found or the expression cannot be parsed.
func (s *Scheduler) calculateNextRun(jobID uuid.UUID, after time.Time) time.Time {
	s.mu.RLock()
	job, exists := s.jobs[jobID]
	s.mu.RUnlock()

	if !exists || job.dropped {
		return time.Time{}
	}

	schedule, err := cron.ParseStandard(job.Config.CronExpression)
	if err != nil {
		logging.Error("Failed to parse the cron expression of a scheduled job",
			logSchedule, job.Config.Name, logScheduleID, jobID, logCron, job.Config.CronExpression, logError, err)
		return time.Time{}
	}

	return schedule.Next(after)
}

// updateJobNextRunInMemory updates only the in-memory NextRun field of a job.
// It is safe to call from any goroutine.
func (s *Scheduler) updateJobNextRunInMemory(jobID uuid.UUID, nextRun time.Time) {
	s.mu.Lock()
	if job, exists := s.jobs[jobID]; exists {
		job.NextRun = nextRun
	}
	s.mu.Unlock()
}
