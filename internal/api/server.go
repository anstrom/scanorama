// Package api provides HTTP REST API functionality for the Scanorama network scanner.
// It implements endpoints for scanning, discovery, host management, and system status.
package api

import (
	"context"
	"crypto/tls"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/mux"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/internal/enrichment/plugins"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/scheduler"
	"github.com/anstrom/scanorama/internal/services"
)

// Server timeout constants.
const (
	discoveryConfigTimeout = 30 * time.Second
	// importFinishTimeout is how long a stopping server lets imported scans
	// finish storing their results.
	importFinishTimeout      = 30 * time.Second
	nmapHaltTimeout          = 10 * time.Second
	prometheusUpdateInterval = 5 * time.Second
	// webhookDrainTimeout bounds how long shutdown waits for queued webhook
	// events to be delivered.
	webhookDrainTimeout = 5 * time.Second
)

// Server represents the API server.
type Server struct {
	httpServer *http.Server
	// certificate is presented to HTTPS clients; nil when TLS is disabled.
	certificate     atomic.Pointer[tls.Certificate]
	router          *mux.Router
	config          *config.Config
	database        *db.DB
	discoveryEngine *discovery.Engine
	logger          *slog.Logger
	metrics         *metrics.Registry
	prom            *metrics.PrometheusMetrics
	startTime       time.Time
	ringBuffer      *logging.RingBuffer

	// authenticator validates API keys and web UI sessions; shared by the
	// authentication middleware and the /auth/session endpoints.
	authenticator *auth.Authenticator
	// oidc signs web UI users in through an OpenID Connect provider; nil
	// unless api.oidc is enabled (with auth_enabled).
	oidc *auth.OIDC
	// oidcHandler serves the OIDC endpoints; maintenance prunes its rate
	// limits.
	oidcHandler *apihandlers.OIDCHandler
	// hostHandler serves the host routes. Tests give it identities of their own.
	hostHandler *apihandlers.HostHandler

	// imports waits, at Stop, for the imported scans whose results are being
	// stored; nil uses the scan service.
	imports importWaiter

	refresh   *services.RefreshService
	smartRuns *services.SmartRunService

	// scanQueue manages the bounded worker pool for scan execution.
	scanQueue *scanning.ScanQueue
	// netfilter exposes optional Linux connection tracking counters.
	netfilter fs.FS
	// scanRunner shares one plugin budget across interactive, smart and scheduled jobs.
	scanRunner scanning.ScanJobExecutor
	// scanDispatcher feeds scans waiting in the database into scanQueue as
	// workers free up; dispatchCancel stops it.
	scanDispatcher *services.ScanDispatcher
	dispatchCancel context.CancelFunc

	// State management
	mu      sync.RWMutex
	running bool
	// databaseDown is the result of the last database check, so that a failure is
	// logged once and not for every request.
	databaseDown atomic.Bool
	// workersRunning tracks the scan queue, scheduler and metrics updater
	// that Start launches. It is separate from running, which the serve
	// goroutine clears when the HTTP server exits: workers must still be
	// stopped after a listen or serve failure.
	workersRunning bool
	// listener is bound by Listen ahead of Start, which takes it over;
	// listened records that Listen was used, so Start never silently rebinds
	// after Stop released the listener; boundAddr is what Listen or Start bound.
	listener  net.Listener
	listened  bool
	boundAddr string

	// background metrics updater
	metricsCancel context.CancelFunc

	// dnsResolver is the shared resolver whose stale cache entries the
	// maintenance loop refreshes; maintenanceCancel stops that loop and
	// maintenanceWG waits for it.
	dnsResolver       *internaldns.Resolver
	maintenanceCancel context.CancelFunc
	maintenanceWG     sync.WaitGroup
	// dnsZones syncs DNS zones; the maintenance loop runs its periodic sync.
	dnsZones *services.DNSZoneService

	// activity publishes live events to WebSocket clients and webhooks;
	// hostStatusCancel stops its database listener for host status changes.
	activity         *apihandlers.ActivityPublisher
	websocket        *apihandlers.WebSocketHandler
	deps             *wiring
	identities       *services.HostIdentityService
	prepareInventory func() *db.InventoryRead
	hostStatusCancel context.CancelFunc
	// webhooks delivers the activity events to webhook subscribers; its
	// workers run from Start until stopWorkers.
	webhooks *services.WebhookService

	// scheduler runs cron-based discovery, scan, and smart-scan jobs.
	scheduler *scheduler.Scheduler

	// reclassifier runs POST /hosts/device-type/reclassify in the
	// background; stopWorkers stops it. Nil without a database.
	reclassifier *services.DeviceTypeReclassifier

	// detectNmap reports the nmap in PATH; nmapexec.Detect, replaced in
	// tests.
	detectNmap func(context.Context) (nmapexec.Info, error)
}

// Config holds API server configuration.
type Config struct {
	Host              string        `yaml:"host" json:"host"`
	Port              int           `yaml:"port" json:"port"`
	ReadTimeout       time.Duration `yaml:"read_timeout" json:"read_timeout"`
	WriteTimeout      time.Duration `yaml:"write_timeout" json:"write_timeout"`
	IdleTimeout       time.Duration `yaml:"idle_timeout" json:"idle_timeout"`
	MaxHeaderBytes    int           `yaml:"max_header_bytes" json:"max_header_bytes"`
	EnableCORS        bool          `yaml:"enable_cors" json:"enable_cors"`
	CORSOrigins       []string      `yaml:"cors_origins" json:"cors_origins"`
	RateLimitEnabled  bool          `yaml:"rate_limit_enabled" json:"rate_limit_enabled"`
	RateLimitRequests int           `yaml:"rate_limit_requests" json:"rate_limit_requests"`
	RateLimitWindow   time.Duration `yaml:"rate_limit_window" json:"rate_limit_window"`
	TrustedProxies    []string      `yaml:"trusted_proxies" json:"trusted_proxies"`
	AuthEnabled       bool          `yaml:"auth_enabled" json:"auth_enabled"`
	APIKeys           []string      `yaml:"api_keys" json:"api_keys"`
}

// DefaultConfig returns default API server configuration.
func DefaultConfig() Config {
	return Config{
		Host:              "127.0.0.1",
		Port:              8080,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB
		EnableCORS:        true,
		CORSOrigins:       []string{"*"},
		RateLimitEnabled:  true,
		RateLimitRequests: 300,
		RateLimitWindow:   time.Minute,
		AuthEnabled:       false,
		APIKeys:           []string{},
	}
}

// New creates a new API server instance.
func New(cfg *config.Config, database *db.DB, opts ...Option) (*Server, error) {
	oui.Init("") // load the vendor table now so the log names its sources up front, not mid-Start
	rb := logging.NewRingBuffer(0)
	wrappedLogger := slog.New(logging.TeeHandler(logging.Default().Handler(), rb.Handler()))
	logger := wrappedLogger.With("component", "api")

	// Create metrics registry
	metricsManager := metrics.NewRegistry()

	// Create Prometheus metrics (global instance)
	promMetrics := metrics.GetGlobalMetrics()

	// Create router
	router := mux.NewRouter()

	// Get API config from main config
	apiConfig := getAPIConfigFromConfig(cfg)
	trustedProxies, err := middleware.ParseTrustedProxies(apiConfig.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("api.trusted_proxies: %w", err)
	}
	certificate, err := serverCertificate(&cfg.API.TLS, opts, logger)
	if err != nil {
		return nil, err
	}

	// Bind all scan, discovery and inventory readers to the same freshness window.
	var server *Server
	database = database.WithObservationMaxAge(cfg.API.Lifecycle.ObservationMaxAge).
		WithIdentityCatalog(func(ctx context.Context) (db.SupportCatalog, error) {
			return server.identities.SupportCatalog(ctx)
		})
	// Create the discovery engine so API-triggered jobs actually run nmap.
	dnsResolver := internaldns.New(database)
	discoveryEngine := discovery.NewEngine(database).WithDNSResolver(dnsResolver)

	// Create the scan queue using pool size and queue depth from config.
	scanQueue := scanning.NewScanQueue(
		cfg.Scanning.WorkerPoolSize,
		cfg.Scanning.MaxConcurrentTargets,
	)

	server = &Server{
		router:          router,
		config:          cfg,
		database:        database,
		discoveryEngine: discoveryEngine,
		dnsResolver:     dnsResolver,
		logger:          logger,
		metrics:         metricsManager,
		prom:            promMetrics,
		startTime:       time.Now(),
		ringBuffer:      rb,
		scanQueue:       scanQueue,
		netfilter:       os.DirFS("/proc/sys/net/netfilter"),
		authenticator:   auth.NewAuthenticator(apiConfig.AuthEnabled, apiConfig.APIKeys, database),
		deps:            newWiring(database, logger),
		detectNmap:      nmapexec.Detect,
	}

	if err := server.setupOIDC(cfg); err != nil {
		return nil, err
	}

	// Scans wait in the database while the queue is full; the dispatcher
	// feeds them in as workers free up. Without a database there is nothing
	// to dispatch.
	if database != nil {
		engine, err := plugins.New(server.identityRepository())
		if err != nil {
			return nil, fmt.Errorf("register identification plugins: %w", err)
		}
		server.scanRunner = scanning.WithProbes(engine, scanning.RunScanWithContext)
		server.scanDispatcher = services.NewScanDispatcher(
			server.deps.scanRepo, scanQueue, database, logger,
		).WithDefaultScanType(cfg.Scanning.ScanMode).WithRunner(server.scanRunner)
		server.deps.scanSvc.WithRunCanceller(server.scanDispatcher)
		server.reclassifier = services.NewDeviceTypeReclassifier(server.deps.hostRepo, logger)
	}

	// Setup routes
	server.setupRoutes()

	// Setup middleware
	server.setupMiddleware(&apiConfig, trustedProxies)
	server.router.Use(apihandlers.LimitRequestBody(cfg.API.MaxRequestSize))

	// Create HTTP server
	server.httpServer = &http.Server{
		Addr:           config.HostPort(apiConfig.Host, apiConfig.Port),
		Handler:        server.router,
		ReadTimeout:    apiConfig.ReadTimeout,
		WriteTimeout:   apiConfig.WriteTimeout,
		IdleTimeout:    apiConfig.IdleTimeout,
		MaxHeaderBytes: apiConfig.MaxHeaderBytes,
		ErrorLog:       newHTTPErrorLog(logger),
	}
	if certificate != nil {
		server.useCertificate(certificate)
	}

	// Recover any jobs left in 'running' by a previous crash or restart.
	// This runs before the HTTP listener opens so no client ever sees a job
	// that is permanently 'running' with no live goroutine behind it.
	// Errors are non-fatal: a warn-log is emitted and startup continues.
	if result, err := db.RecoverStaleJobs(context.Background(), database); err != nil {
		logger.Warn("Failed to recover stale jobs on startup", "error", err)
	} else if result.Total() > 0 {
		logger.Info("Startup recovery complete",
			"scan_jobs_recovered", result.ScanJobsRecovered,
			"discovery_jobs_recovered", result.DiscoveryJobsRecovered,
		)
	}

	return server, nil
}

func (s *Server) bindSmartRuns(ctx context.Context) {
	if s.database == nil || s.smartRuns == nil {
		return
	}
	if err := s.smartRuns.Bind(ctx); err != nil {
		s.logger.Error("Smart Scan runs unavailable", "error", err)
	}
}

// Start starts the API server.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("server is already running")
	}
	// Take over a listener bound by Listen: from here on it belongs to the
	// serve goroutine (closed by Shutdown), not to a not-running Stop.
	ln, listened := s.listener, s.listened
	s.listener = nil
	s.mu.Unlock()
	if listened && ln == nil {
		return fmt.Errorf("listener for %s was released before Start", s.httpServer.Addr)
	}

	// Lift the nmap halt a previously stopped server left, e.g. before a
	// daemon restart: this server's jobs may run nmap.
	nmapexec.Resume()
	// Reading nmap's version starts a process; do not hold up startup for it.
	go s.logNmapVersion(context.WithoutCancel(ctx))

	// Start the scan queue worker pool before marking the server as running.
	// This ensures all workers have called wg.Add(1) before any concurrent
	// Stop() call reaches wg.Wait(), avoiding a wg.Add/wg.Wait data race.
	if s.scanQueue != nil {
		s.scanQueue.Start(ctx)
		s.logger.Info("Scan queue started",
			"workers", s.config.Scanning.WorkerPoolSize,
			"queue_depth", s.config.Scanning.MaxConcurrentTargets)
	}

	s.bindSmartRuns(ctx)

	// Feed scans waiting in the database (including a backlog left by a
	// previous run) into the queue as workers free up.
	var dispatchCancel context.CancelFunc
	if s.scanDispatcher != nil {
		var dctx context.Context
		dctx, dispatchCancel = context.WithCancel(ctx)
		go s.scanDispatcher.Run(dctx)
	}

	// Start the cron scheduler, which loads enabled jobs from the DB and fires
	// them on their configured cron schedule.
	if s.scheduler != nil {
		if err := s.scheduler.Start(); err != nil {
			s.logger.Warn("Failed to start scheduler", "error", err)
		} else {
			s.logger.Info("Scheduler started")
		}
	}

	if s.refresh != nil {
		s.refresh.Bind(ctx)
	}
	s.startMaintenance(ctx)
	if s.oidc != nil {
		// Retries in the background: a provider outage delays OIDC sign-in
		// but never stops the server.
		s.oidc.StartDiscovery(ctx)
	}

	// Start background Prometheus system metrics updates
	metricsCancel := s.startMetricsUpdates()

	hostStatusCancel := s.startLiveEvents()

	s.mu.Lock()
	s.running = true
	s.workersRunning = true
	s.metricsCancel = metricsCancel
	s.dispatchCancel = dispatchCancel
	s.hostStatusCancel = hostStatusCancel
	s.mu.Unlock()

	s.logger.Info("Starting API server",
		"address", s.httpServer.Addr,
		"tls", s.httpServer.TLSConfig != nil,
		"read_timeout", s.httpServer.ReadTimeout,
		"write_timeout", s.httpServer.WriteTimeout)

	// Start server in goroutine
	errChan := make(chan error, 1)
	go func() {
		err := s.serve(ln)
		// Mark as not running when server stops for any reason
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()

		if err != nil {
			if err == http.ErrServerClosed {
				// Normal shutdown
				errChan <- err
			} else {
				// Actual error
				errChan <- fmt.Errorf("API server failed: %w", err)
			}
		}
	}()

	// Wait for context cancellation or server error
	select {
	case <-ctx.Done():
		return s.Stop()
	case err := <-errChan:
		// The HTTP server is gone (listen failure, serve error, or a Stop
		// already under way); do not leave the workers it started running.
		stopCtx, cancel := s.shutdownContext()
		defer cancel()
		s.stopWorkers(stopCtx)
		s.closeWebSockets()
		return err
	}
}

// shutdownContext returns a context that ends when daemon.shutdown_timeout is
// over. The steps of one shutdown share it, so that their waits do not add up.
func (s *Server) shutdownContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), s.config.GetShutdownTimeout())
}

// stopWorkers kills running nmap processes and stops the scheduler, the
// scan queue and the metrics updater that Start launched. Only the first
// call after a Start does anything. Its waits end when ctx does, except for
// jobs that are still returning after their cancellation.
func (s *Server) stopWorkers(ctx context.Context) {
	s.mu.Lock()
	if !s.workersRunning {
		s.mu.Unlock()
		return
	}
	s.workersRunning = false
	metricsCancel := s.metricsCancel
	s.metricsCancel = nil
	dispatchCancel := s.dispatchCancel
	s.dispatchCancel = nil
	hostStatusCancel := s.hostStatusCancel
	s.hostStatusCancel = nil
	s.mu.Unlock()

	if s.refresh != nil {
		s.refresh.Shutdown(ctx)
	}
	if s.smartRuns != nil {
		s.smartRuns.Shutdown(ctx)
	}
	if hostStatusCancel != nil {
		hostStatusCancel()
	}

	// Kill nmap first. Some discovery and scan jobs run under contexts that
	// shutdown never cancels, and the queue below waits for its jobs to
	// return, so without this a slow sweep holds shutdown until the caller
	// gives up and exits, leaving nmap behind. nmap stays refused until a
	// server is started again, so neither a job queued behind a killed one
	// nor a discovery goroutine a cron job left running can start one.
	s.haltNmap(ctx)

	// Stop the dispatcher and scheduler so no new jobs are fired while the
	// queue drains. Scans still waiting stay pending in the database.
	if dispatchCancel != nil {
		dispatchCancel()
	}
	if s.scheduler != nil {
		s.scheduler.Stop()
		s.logger.Info("Scheduler stopped")
	}
	if s.scanQueue != nil {
		s.scanQueue.Stop()
		s.logger.Info("Scan queue stopped")
	}
	if s.reclassifier != nil {
		s.reclassifier.Stop()
	}
	// After the queue: the jobs it just stopped publish their final events.
	s.closeWebhooks(ctx)
	if metricsCancel != nil {
		metricsCancel()
	}
	s.stopMaintenance(ctx)
}

// startLiveEvents starts webhook delivery and the host status listener; the
// returned cancel stops the listener. Events published by jobs that started
// earlier are queued, so the scan queue may start first.
func (s *Server) startLiveEvents() context.CancelFunc {
	if s.webhooks != nil {
		s.webhooks.Start()
	}
	return s.startHostStatusListener()
}

// closeWebhooks delivers the webhook events still queued, giving up on
// them after webhookDrainTimeout, and stops the delivery workers.
func (s *Server) closeWebhooks(ctx context.Context) {
	if s.webhooks == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, webhookDrainTimeout)
	defer cancel()
	s.webhooks.Close(ctx)
}

// startHostStatusListener listens for host status changes in the database
// and pushes each to the Activity panel, until the returned cancel is called.
// It returns nil when there is no database or publisher.
func (s *Server) startHostStatusListener() context.CancelFunc {
	if s.database == nil || s.activity == nil || s.config == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		err := db.ListenHostStatusChanges(ctx, &s.config.Database, s.logger, s.activity.PublishHostStatusChange)
		if err != nil {
			s.logger.Warn("Host status changes will not be pushed live", "error", err)
		}
	}()
	return cancel
}

// haltNmap kills all running nmap processes, waits for them to exit and
// stops new ones from starting until the next Start.
func (s *Server) haltNmap(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, nmapHaltTimeout)
	defer cancel()
	if err := nmapexec.Halt(ctx); err != nil {
		s.logger.Warn("nmap processes did not exit in time", "error", err)
	}
}

// Stop gracefully stops the API server.
func (s *Server) Stop() error {
	ctx, cancel := s.shutdownContext()
	defer cancel()

	s.mu.Lock()
	if !s.running {
		// Never started (or already stopped): release a listener bound by
		// Listen that Start has not taken over, so the port is free again.
		ln := s.listener
		s.listener = nil
		s.mu.Unlock()
		if ln != nil {
			_ = ln.Close()
		}
		// The HTTP server may have exited on its own (listen or serve
		// failure) while the workers Start launched are still running.
		s.stopWorkers(ctx)
		s.closeWebSockets()
		return nil // Already stopped
	}
	s.running = false
	s.mu.Unlock()

	s.logger.Info("Stopping API server")

	// Stop the workers before the HTTP server so no new jobs are fired while
	// requests are still being served. In-flight scans are cancelled. A job
	// that is slow to return must not keep the server accepting requests, so
	// the HTTP server stops at the end of the limit at the latest.
	workersStopped := make(chan struct{})
	shutdownDone := make(chan error, 1)
	go func() {
		select {
		case <-workersStopped:
		case <-ctx.Done():
		}
		shutdownDone <- s.httpServer.Shutdown(ctx)
	}()
	s.stopWorkers(ctx)
	close(workersStopped)
	shutdownErr := <-shutdownDone

	// http.Server.Shutdown leaves hijacked connections alone, so WebSocket
	// clients and the hub goroutine are stopped here.
	s.closeWebSockets()
	s.finishImports()
	if shutdownErr != nil {
		// Requests that did not finish in time keep running. Each connection
		// closes after its response, or when the process exits. A daemon
		// reload stops a server too, and must not cut them off.
		s.logger.Error("API server shutdown error", "error", shutdownErr)
		return fmt.Errorf("server shutdown failed: %w", shutdownErr)
	}

	s.logger.Info("API server stopped successfully")
	return nil
}

// importWaiter waits for the imported scans whose results are being stored.
type importWaiter interface {
	WaitForImports(ctx context.Context) error
}

// finishImports lets the imported scans whose results are being stored
// finish, for up to importFinishTimeout. One still unfinished then is
// stopped and marked failed: the server built next (after a restart or a
// reload) calls every scan left running interrupted, and it cannot run a
// remote scan again. The time is the imports' own, not what is left of the
// HTTP shutdown's: a slow last request must not cost them theirs.
func (s *Server) finishImports() {
	imports := s.imports
	if imports == nil {
		if s.deps == nil || s.deps.scanSvc == nil {
			return
		}
		imports = s.deps.scanSvc
	}
	ctx, cancel := context.WithTimeout(context.Background(), importFinishTimeout)
	defer cancel()
	if err := imports.WaitForImports(ctx); err != nil {
		s.logger.Warn("Stopped storing imported scans before they finished", "error", err)
	}
}

// closeWebSockets drops the connected WebSocket clients and stops the hub.
// A stopped server is not restarted; the daemon builds a new one.
func (s *Server) closeWebSockets() {
	if s.websocket == nil {
		return
	}
	s.websocket.Shutdown()
}

// GetRouter returns the configured router.
func (s *Server) GetRouter() *mux.Router {
	return s.router
}

// Listen binds the server's address now, so a caller can detect a port
// conflict before committing to this server; Start then serves on that
// listener. Calling Listen is optional, and a second call is a no-op. Stop
// releases a listener that Start never used.
func (s *Server) Listen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listened {
		return nil
	}
	ln, err := net.Listen("tcp", s.httpServer.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.httpServer.Addr, err)
	}
	s.listener = ln
	s.listened = true
	s.boundAddr = ln.Addr().String()
	return nil
}

// ApplyDiscoveryConfig stores the exclusions and networks of the config file's
// discovery section in the database. Call it after Listen, so a server that
// cannot run changes nothing, and before Start, so no discovery or scan probes
// an address the file excludes. Do not start the server after an error.
func (s *Server) ApplyDiscoveryConfig(ctx context.Context) error {
	if s.database == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryConfigTimeout)
	defer cancel()
	if err := s.deps.networkSvc.ApplyDiscoveryConfig(ctx, &s.config.Discovery); err != nil {
		return fmt.Errorf("apply discovery config: %w", err)
	}
	return nil
}

// BoundAddress returns the address Listen or Start bound (with the real port
// when the configured one was 0), or "" when neither has succeeded.
func (s *Server) BoundAddress() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.boundAddr
}

// GetAddress returns the server address.
func (s *Server) GetAddress() string {
	return s.httpServer.Addr
}

// IsRunning checks if the server is running.
func (s *Server) IsRunning() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running
}

// getAPIConfigFromConfig extracts API configuration from main config.
func getAPIConfigFromConfig(cfg *config.Config) Config {
	apiConfig := DefaultConfig()

	// Override with values from main config
	apiConfig.Host = cfg.API.Host
	apiConfig.Port = cfg.API.Port
	apiConfig.ReadTimeout = cfg.API.ReadTimeout
	apiConfig.WriteTimeout = cfg.API.WriteTimeout
	apiConfig.IdleTimeout = cfg.API.IdleTimeout
	apiConfig.MaxHeaderBytes = cfg.API.MaxHeaderBytes

	// Security settings
	apiConfig.EnableCORS = cfg.API.EnableCORS
	apiConfig.CORSOrigins = cfg.API.CORSOrigins
	apiConfig.AuthEnabled = cfg.API.AuthEnabled
	apiConfig.APIKeys = cfg.API.APIKeys

	// Rate limiting
	apiConfig.RateLimitEnabled = cfg.API.RateLimitEnabled
	apiConfig.RateLimitRequests = cfg.API.RateLimitRequests
	apiConfig.RateLimitWindow = cfg.API.RateLimitWindow
	apiConfig.TrustedProxies = cfg.API.TrustedProxies

	return apiConfig
}

// Backfill vendors before the first role refresh since they are evidence.
func (s *Server) backfillVendors(ctx context.Context) {
	if n, err := services.BackfillVendors(ctx, s.deps.hostRepo, oui.RegistryVendor, s.logger); err != nil {
		s.logger.Warn("Vendor backfill stopped early", "filled", n, "error", err)
	} else if n > 0 {
		s.logger.Info("Vendor backfill complete", "filled", n)
	}
}

// metricsQueryTimeout bounds the running-discovery count read for the gauge.
const metricsQueryTimeout = 2 * time.Second

// wireMetricSources points the connection and discovery gauges at the
// database pool statistics and the running discovery jobs.
func (s *Server) wireMetricSources() {
	if s.database == nil || s.database.DB == nil {
		return
	}
	s.prom.SetDatabaseStatsSource(s.database.Stats)
	repo := db.NewDiscoveryRepository(s.database)
	s.prom.SetActiveDiscoverySource(func() (int, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), metricsQueryTimeout)
		defer cancel()
		n, err := repo.CountRunningDiscoveryJobs(ctx)
		if err != nil {
			s.logger.Debug("Failed to count running discovery jobs for metrics", "error", err)
			return 0, false
		}
		return n, true
	})
}

// startMetricsUpdates starts the background Prometheus updates and returns
// the function that stops them, or nil when metrics are off.
func (s *Server) startMetricsUpdates() context.CancelFunc {
	if s.prom == nil {
		return nil
	}
	s.wireMetricSources()
	mctx, cancel := context.WithCancel(context.Background())
	go s.prom.StartPeriodicUpdates(mctx, prometheusUpdateInterval)
	return cancel
}
