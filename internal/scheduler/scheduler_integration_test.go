//go:build integration

// Package scheduler – integration tests that require a live PostgreSQL database.
//
// These tests are excluded from the normal unit-test run and are picked up only
// when the build tag "integration" is set, matching the pattern used by every
// other integration test suite in this repository (internal/db, etc.).
//
// Every test obtains a real database connection via connectIntegrationDB, seeds
// the minimum data it needs, exercises the scheduler against the live schema,
// and cleans up after itself via t.Cleanup.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/scanning"
)

// ─────────────────────────────────────────────────────────────────────────────
// Database connection helper (mirrors internal/db/hosts_repository_test.go)
// ─────────────────────────────────────────────────────────────────────────────

func connectIntegrationDB(t *testing.T) *db.DB {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	cfg := &db.Config{
		Host:            schedEnvOrDefault("TEST_DB_HOST", "localhost"),
		Port:            schedEnvIntOrDefault("TEST_DB_PORT", 5433),
		Database:        schedEnvOrDefault("TEST_DB_NAME", "scanorama_test"),
		Username:        schedEnvOrDefault("TEST_DB_USER", "test_user"),
		Password:        schedEnvOrDefault("TEST_DB_PASSWORD", "test_password"),
		SSLMode:         "disable",
		MaxOpenConns:    2,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: time.Minute,
	}

	database, err := db.ConnectAndMigrate(context.Background(), cfg)
	if err != nil {
		database, err = db.Connect(context.Background(), cfg)
		if err != nil {
			t.Skipf("skipping — could not connect to test database (%s:%d/%s): %v",
				cfg.Host, cfg.Port, cfg.Database, err)
			return nil
		}
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func schedEnvOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func schedEnvIntOrDefault(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// ─────────────────────────────────────────────────────────────────────────────
// Scheduler factory helpers
// ─────────────────────────────────────────────────────────────────────────────

// newIntegrationScheduler builds a Scheduler wired to the live database.
// Discovery engine and profile manager are also wired so execute paths work.
func newIntegrationScheduler(t *testing.T, database *db.DB) *Scheduler {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	s := &Scheduler{
		db:                 database,
		cron:               cron.New(),
		discovery:          discovery.NewEngine(database),
		profiles:           profiles.NewManager(database),
		jobs:               make(map[uuid.UUID]*ScheduledJob),
		mu:                 sync.RWMutex{},
		ctx:                ctx,
		cancel:             cancel,
		maxConcurrentScans: defaultMaxConcurrentScans,
	}
	return s
}

// insertScheduledJob directly inserts a scheduled_jobs row and registers a
// cleanup that deletes it. Returns the inserted job.
func insertScheduledJob(t *testing.T, database *db.DB, jobType string, cfg interface{}) *db.ScheduledJob {
	t.Helper()
	ctx := context.Background()

	cfgJSON, err := json.Marshal(cfg)
	require.NoError(t, err)

	nextRun := time.Now().Add(time.Hour)
	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           "integ-" + jobType + "-" + uuid.New().String()[:8],
		Type:           jobType,
		CronExpression: "0 * * * *",
		Config:         db.JSONB(cfgJSON),
		Enabled:        true,
		CreatedAt:      time.Now(),
		NextRun:        &nextRun,
	}

	_, err = database.ExecContext(ctx,
		`INSERT INTO scheduled_jobs (id, name, type, cron_expression, config, enabled, last_run, next_run, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		job.ID, job.Name, job.Type, job.CronExpression, job.Config,
		job.Enabled, job.LastRun, job.NextRun, job.CreatedAt,
	)
	require.NoError(t, err, "insertScheduledJob: INSERT failed")

	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM scheduled_jobs WHERE id = $1`, job.ID)
	})

	return job
}

// cleanupDiscoveryJobs deletes, after the test, the discovery jobs the
// discovery engine creates for network while the test runs. The engine runs
// the discovery in the background and saves the job again (an upsert) when
// it finishes, so the cleanup waits for the jobs to finish before deleting:
// a delete before that save would be undone by it.
func cleanupDiscoveryJobs(t *testing.T, database *db.DB, network string) {
	t.Helper()
	// The engine stamps created_at with Go's clock, so take the cutoff from
	// the same clock, a second early to allow for rounding.
	start := time.Now().Add(-time.Second)
	t.Cleanup(func() {
		ctx := context.Background()
		deadline := time.Now().Add(discoveryCleanupWait)
		for {
			var running int
			err := database.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM discovery_jobs
				 WHERE network = $1::cidr AND created_at >= $2 AND status = $3`,
				network, start, db.DiscoveryJobStatusRunning).Scan(&running)
			if err != nil {
				t.Logf("cleanupDiscoveryJobs: %v; the job's last save may re-insert it", err)
				break
			}
			if running == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Logf("cleanupDiscoveryJobs: %d job(s) on %s still running after %s; "+
					"their last save may re-insert them", running, network, discoveryCleanupWait)
				break
			}
			time.Sleep(discoveryCleanupPoll)
		}
		_, _ = database.ExecContext(ctx,
			`DELETE FROM discovery_jobs WHERE network = $1::cidr AND created_at >= $2`, network, start)
	})
}

const (
	discoveryCleanupWait = 15 * time.Second
	discoveryCleanupPoll = 100 * time.Millisecond
)

// insertHost inserts a minimal host row and registers cleanup. Returns the ID.
func insertHost(t *testing.T, database *db.DB, ip string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
		 VALUES ($1, $2::inet, $3, $4, NOW(), NOW())
		 ON CONFLICT (ip_address) WHERE NOT ip_vacated DO UPDATE SET last_seen = NOW()`,
		id, ip, db.HostStatusUp, "tcp",
	)
	require.NoError(t, err, "insertHost: INSERT failed")
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM hosts WHERE id = $1`, id)
	})
	return id
}

// insertProfile inserts a minimal scan_profiles row and registers cleanup.
func insertProfile(t *testing.T, database *db.DB) *db.ScanProfile {
	t.Helper()
	ctx := context.Background()
	mgr := profiles.NewManager(database)

	p := &db.ScanProfile{
		ID:          "integ-test-profile-" + uuid.New().String()[:8],
		Name:        "Integration Test Profile",
		Description: "Created by scheduler integration tests",
		OSFamily:    pq.StringArray{"linux"},
		OSPattern:   pq.StringArray{},
		Ports:       "22",
		ScanType:    db.ScanTypeConnect,
		Timing:      db.ScanTimingNormal,
		Priority:    10,
		BuiltIn:     false,
	}

	err := mgr.Create(ctx, p)
	require.NoError(t, err, "insertProfile: Create failed")

	t.Cleanup(func() {
		_ = mgr.Delete(context.Background(), p.ID)
	})
	return p
}

// ─────────────────────────────────────────────────────────────────────────────
// AddDiscoveryJob — full success path
// Covers lines 164-166: return s.addJobToCron(…) after createScheduledJob succeeds
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_AddDiscoveryJob_Success(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	ctx := context.Background()
	cfg := DiscoveryJobConfig{
		Network:     "127.0.0.1/32",
		Method:      "tcp",
		Timeout:     5,
		Concurrency: 1,
	}

	err := s.AddDiscoveryJob(ctx, "integ-disc-job", "0 * * * *", cfg)
	require.NoError(t, err, "AddDiscoveryJob must succeed against the live database")

	// The job must be in memory.
	s.mu.RLock()
	var found bool
	for _, j := range s.jobs {
		if j.Config.Name == "integ-disc-job" {
			found = true
		}
	}
	s.mu.RUnlock()
	assert.True(t, found, "job must be registered in the in-memory map")

	// Clean up the row we just wrote.
	s.mu.RLock()
	var jobID uuid.UUID
	for _, j := range s.jobs {
		if j.Config.Name == "integ-disc-job" {
			jobID = j.ID
		}
	}
	s.mu.RUnlock()
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM scheduled_jobs WHERE id = $1`, jobID)
	})
}

// ─────────────────────────────────────────────────────────────────────────────
// AddScanJob — full success path
// Covers lines 176-178: return s.addJobToCron(…) after createScheduledJob succeeds
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_AddScanJob_Success(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	ctx := context.Background()
	cfg := &ScanJobConfig{
		LiveHostsOnly: false,
		MaxAge:        24,
	}

	err := s.AddScanJob(ctx, "integ-scan-job", "0 * * * *", cfg)
	require.NoError(t, err, "AddScanJob must succeed against the live database")

	s.mu.RLock()
	var jobID uuid.UUID
	for _, j := range s.jobs {
		if j.Config.Name == "integ-scan-job" {
			jobID = j.ID
		}
	}
	s.mu.RUnlock()
	assert.NotEqual(t, uuid.Nil, jobID, "job must be registered in memory")

	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM scheduled_jobs WHERE id = $1`, jobID)
	})
}

// ─────────────────────────────────────────────────────────────────────────────
// loadJobsFromDatabase — rows loop (scan + append path)
// Covers lines 330-338: the for rows.Next() loop that scans each row
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_LoadJobsFromDatabase_ReturnsRows(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	// Seed one discovery and one scan job.
	discJob := insertScheduledJob(t, database, db.ScheduledJobTypeDiscovery,
		DiscoveryJobConfig{Network: "127.0.0.1/32", Method: "tcp", Timeout: 5, Concurrency: 1})
	scanJob := insertScheduledJob(t, database, db.ScheduledJobTypeScan,
		ScanJobConfig{LiveHostsOnly: false})

	ctx := context.Background()
	jobs, err := s.loadJobsFromDatabase(ctx)
	require.NoError(t, err)

	ids := make(map[uuid.UUID]bool)
	for _, j := range jobs {
		ids[j.ID] = true
	}
	assert.True(t, ids[discJob.ID], "discovery job must appear in loadJobsFromDatabase result")
	assert.True(t, ids[scanJob.ID], "scan job must appear in loadJobsFromDatabase result")
}

// ─────────────────────────────────────────────────────────────────────────────
// loadScheduledJobs — full rows loop including addJobToCronScheduler success
// Covers lines 859-861 (deferred rows.Close), 929-931 (addDiscoveryJobToCron
// cron.AddFunc return), 941-943 (addScanJobToCron cron.AddFunc return)
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_LoadScheduledJobs_RegistersJobsInCron(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	discJob := insertScheduledJob(t, database, db.ScheduledJobTypeDiscovery,
		DiscoveryJobConfig{Network: "127.0.0.1/32", Method: "tcp", Timeout: 5, Concurrency: 1})
	scanJob := insertScheduledJob(t, database, db.ScheduledJobTypeScan,
		ScanJobConfig{LiveHostsOnly: false})

	err := s.loadScheduledJobs()
	require.NoError(t, err)

	s.mu.RLock()
	_, discFound := s.jobs[discJob.ID]
	_, scanFound := s.jobs[scanJob.ID]
	s.mu.RUnlock()

	assert.True(t, discFound, "discovery job must be registered in memory by loadScheduledJobs")
	assert.True(t, scanFound, "scan job must be registered in memory by loadScheduledJobs")
}

// ─────────────────────────────────────────────────────────────────────────────
// addDiscoveryJobToCron — cron.AddFunc success path
// Covers lines 929-931
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_AddDiscoveryJobToCron_Success(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	cfgJSON, _ := json.Marshal(DiscoveryJobConfig{Network: "127.0.0.1/32", Method: "tcp"})
	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           "disc-cron-integ",
		Type:           db.ScheduledJobTypeDiscovery,
		CronExpression: "0 * * * *",
		Config:         db.JSONB(cfgJSON),
	}

	cronID, err := s.addDiscoveryJobToCron(job)
	require.NoError(t, err)
	assert.NotZero(t, cronID, "cron.AddFunc must return a non-zero entry ID on success")
}

// ─────────────────────────────────────────────────────────────────────────────
// addScanJobToCron — cron.AddFunc success path
// Covers lines 941-943
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_AddScanJobToCron_Success(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	cfgJSON, _ := json.Marshal(ScanJobConfig{LiveHostsOnly: false})
	job := &db.ScheduledJob{
		ID:             uuid.New(),
		Name:           "scan-cron-integ",
		Type:           db.ScheduledJobTypeScan,
		CronExpression: "0 * * * *",
		Config:         db.JSONB(cfgJSON),
	}

	cronID, err := s.addScanJobToCron(job)
	require.NoError(t, err)
	assert.NotZero(t, cronID)
}

// ─────────────────────────────────────────────────────────────────────────────
// getHostsToScan — returns the hosts matching the job's filters
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_GetHostsToScan_ReturnsHosts(t *testing.T) {
	database := connectIntegrationDB(t)
	insertHost(t, database, "127.10.0.1")

	s := newIntegrationScheduler(t, database)
	ctx := context.Background()

	hosts, err := s.getHostsToScan(ctx, &ScanJobConfig{Networks: []string{"127.10.0.1/32"}})
	require.NoError(t, err)
	require.NotEmpty(t, hosts, "at least the seeded host must be returned")

	var found bool
	for _, h := range hosts {
		if h.IPAddress.IP.Equal(net.ParseIP("127.10.0.1")) {
			found = true
		}
	}
	assert.True(t, found, "seeded host 127.10.0.1 must appear in query results")
}

// ─────────────────────────────────────────────────────────────────────────────
// getHostsToScan — populates the host fields from the row
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_GetHostsToScan_PopulatesHost(t *testing.T) {
	database := connectIntegrationDB(t)
	insertHost(t, database, "127.10.0.2")

	s := newIntegrationScheduler(t, database)
	ctx := context.Background()

	hosts, err := s.getHostsToScan(ctx, &ScanJobConfig{Networks: []string{"127.10.0.2/32"}})
	require.NoError(t, err)
	require.Len(t, hosts, 1)

	h := hosts[0]
	assert.Equal(t, db.HostStatusUp, h.Status)
	assert.True(t, h.IPAddress.IP.Equal(net.ParseIP("127.10.0.2")))
}

// ─────────────────────────────────────────────────────────────────────────────
// getHostsToScan — network filter includes a host equal to the CIDR
// A host inet carries a full-length mask, so strict << never matched a /32
// (IPv4) or /128 (IPv6) network: the host equals the network instead of lying
// strictly inside it.
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_GetHostsToScan_NetworkContainsOrEqual(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	tests := []struct {
		name    string
		hostIP  string
		network string
	}{
		{name: "single-host /32 network", hostIP: "127.10.5.9", network: "127.10.5.9/32"},
		{name: "single-host /128 network", hostIP: "2001:db8::10:5", network: "2001:db8::10:5/128"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			insertHost(t, database, tt.hostIP)

			hosts, err := s.getHostsToScan(context.Background(), &ScanJobConfig{
				Networks: []string{tt.network},
			})
			require.NoError(t, err)

			var found bool
			for _, h := range hosts {
				if h.IPAddress.IP.Equal(net.ParseIP(tt.hostIP)) {
					found = true
				}
			}
			assert.True(t, found, "host %s must be selected for network %s", tt.hostIP, tt.network)
		})
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// executeDiscoveryJob — error path (Discover returns error for bad network)
// Covers lines 444-448: if err != nil { log … return }
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_ExecuteDiscoveryJob_DiscoverError_UpdatesLastRun(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	// Seed a scheduled_jobs row so updateJobLastRun has a real row to UPDATE.
	dbJob := insertScheduledJob(t, database, db.ScheduledJobTypeDiscovery,
		DiscoveryJobConfig{Network: "192.0.2.0/24", Method: "tcp", Timeout: 1, Concurrency: 1})

	// Register job in memory.
	nextRun := time.Now().Add(time.Hour)
	s.jobs[dbJob.ID] = &ScheduledJob{
		ID:      dbJob.ID,
		Config:  dbJob,
		NextRun: nextRun,
		Running: false,
	}

	cleanupDiscoveryJobs(t, database, "192.0.2.0/24")

	cfg := DiscoveryJobConfig{
		// 192.0.2.0/24 is TEST-NET-1 (RFC 5737) — unreachable, so Discover
		// will either error during validation or return quickly with no hosts.
		// Either way we get the error/updateLastRun path exercised.
		Network:     "192.0.2.0/24",
		Method:      "tcp",
		Timeout:     1,
		Concurrency: 1,
	}

	// Must not panic; will either log an error or complete quickly.
	assert.NotPanics(t, func() {
		s.executeDiscoveryJob(dbJob.ID, cfg)
	})

	// Regardless of success/failure, the job must be marked not running.
	s.mu.RLock()
	running := s.jobs[dbJob.ID].Running
	s.mu.RUnlock()
	assert.False(t, running, "job must be marked not-running after execution")

	// Verify last_run was written to the database.
	var lastRun *time.Time
	err := database.QueryRowContext(context.Background(),
		`SELECT last_run FROM scheduled_jobs WHERE id = $1`, dbJob.ID).Scan(&lastRun)
	require.NoError(t, err)
	assert.NotNil(t, lastRun, "last_run must be set in the database after execution")
}

// ─────────────────────────────────────────────────────────────────────────────
// executeDiscoveryJob — success path (Discover returns a job)
// Covers line 450-451: log.Printf("Discovery job '%s' completed…", discoveryJob.ID)
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_ExecuteDiscoveryJob_Success_LogsCompletion(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	dbJob := insertScheduledJob(t, database, db.ScheduledJobTypeDiscovery,
		DiscoveryJobConfig{Network: "127.0.0.1/32", Method: "tcp", Timeout: 5, Concurrency: 1})

	nextRun := time.Now().Add(time.Hour)
	s.jobs[dbJob.ID] = &ScheduledJob{
		ID:      dbJob.ID,
		Config:  dbJob,
		NextRun: nextRun,
		Running: false,
	}

	cleanupDiscoveryJobs(t, database, "127.0.0.1/32")

	cfg := DiscoveryJobConfig{
		Network:     "127.0.0.1/32",
		Method:      "tcp",
		Timeout:     5,
		Concurrency: 1,
	}

	// Discover on 127.0.0.1/32 always finds the loopback host quickly.
	assert.NotPanics(t, func() {
		s.executeDiscoveryJob(dbJob.ID, cfg)
	})

	s.mu.RLock()
	running := s.jobs[dbJob.ID].Running
	s.mu.RUnlock()
	assert.False(t, running)
}

// ─────────────────────────────────────────────────────────────────────────────
// executeScanJob — hosts found path
// Covers lines 490-496: log "found N hosts", processHostsForScanning call,
// and "completed in" log line
// ─────────────────────────────────────────────────────────────────────────────

// TestIntegration_ExecuteScanJob_RecordsFailedHostScan runs a scheduled scan
// whose nmap fails, directly and through the scan queue: the host's scan is
// stored as one failed scan job with the reason (#1899).
func TestIntegration_ExecuteScanJob_RecordsFailedHostScan(t *testing.T) {
	t.Run("direct", func(t *testing.T) { testFailedHostScanRecorded(t, nil) })
	t.Run("queue", func(t *testing.T) {
		queue := scanning.NewScanQueue(1, 1)
		queue.Start(context.Background())
		t.Cleanup(queue.Stop)
		testFailedHostScanRecorded(t, queue)
	})
}

func testFailedHostScanRecorded(t *testing.T, queue *scanning.ScanQueue) {
	t.Helper()
	database := connectIntegrationDB(t)
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return nil, nil, errors.New("nmap exited with status 2")
	})

	// Insert a profile the job can use.
	profile := insertProfile(t, database)

	// Insert a host that the job query will find.
	insertHost(t, database, "127.10.0.3")

	s := newIntegrationScheduler(t, database)
	s.scanQueue = queue

	// Scope the job to the seeded host: the hosts table is shared with tests
	// running concurrently in other packages, and an unscoped job would try
	// to scan every host they insert. 127.10.0.0/24 is used only by this
	// package (the filter is strict containment, so a /32 would match nothing).
	jobCfg := &ScanJobConfig{
		LiveHostsOnly: false,
		ProfileID:     profile.ID,
		Networks:      []string{"127.10.0.0/24"},
	}

	dbJob := insertScheduledJob(t, database, db.ScheduledJobTypeScan, *jobCfg)
	scanName := hostScanName(dbJob.Name, "127.10.0.3")
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(),
			`DELETE FROM scan_jobs WHERE execution_details->>'name' = $1`, scanName)
	})

	nextRun := time.Now().Add(time.Hour)
	cfgJSON, _ := json.Marshal(jobCfg)
	s.jobs[dbJob.ID] = &ScheduledJob{
		ID: dbJob.ID,
		Config: &db.ScheduledJob{
			ID:             dbJob.ID,
			Name:           dbJob.Name,
			Type:           db.ScheduledJobTypeScan,
			CronExpression: "0 * * * *",
			Enabled:        true,
			Config:         db.JSONB(cfgJSON),
		},
		NextRun: nextRun,
		Running: false,
	}

	done := make(chan struct{})
	go func() {
		s.executeScanJob(dbJob.ID, jobCfg)
		close(done)
	}()

	select {
	case <-done:
		// expected
	case <-time.After(30 * time.Second):
		t.Fatal("executeScanJob did not return within 30 s")
	}

	s.mu.RLock()
	running := s.jobs[dbJob.ID].Running
	s.mu.RUnlock()
	assert.False(t, running, "job must be marked not-running after execution")

	var scans []db.ScanJob
	require.NoError(t, database.SelectContext(context.Background(), &scans,
		`SELECT * FROM scan_jobs WHERE execution_details->>'name' = $1`, scanName))
	require.Len(t, scans, 1)
	assert.Equal(t, db.ScanJobStatusFailed, scans[0].Status)
	require.NotNil(t, scans[0].ErrorMessage)
	assert.Contains(t, *scans[0].ErrorMessage, "nmap exited with status 2")
	require.NotNil(t, scans[0].Source)
	assert.Equal(t, db.ScanSourceScheduled, *scans[0].Source)
}

// ─────────────────────────────────────────────────────────────────────────────
// Start — full lifecycle with real DB (loads jobs, starts cron)
// Covers the loadScheduledJobs path inside Start and confirms running = true
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_Start_LoadsJobsAndRunsCron(t *testing.T) {
	database := connectIntegrationDB(t)

	// Seed a scan job so loadScheduledJobs has at least one row to process.
	insertScheduledJob(t, database, db.ScheduledJobTypeScan,
		ScanJobConfig{LiveHostsOnly: false})

	s := newIntegrationScheduler(t, database)

	err := s.Start()
	require.NoError(t, err)
	t.Cleanup(func() { s.Stop() })

	s.mu.RLock()
	running := s.running
	s.mu.RUnlock()
	assert.True(t, running, "scheduler must report running = true after Start")
}

// ─────────────────────────────────────────────────────────────────────────────
// GetJobs — returns rows from the live database
// Covers loadJobsFromDatabase called inside GetJobs
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_GetJobs_ReturnsSeededJobs(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)

	inserted := insertScheduledJob(t, database, db.ScheduledJobTypeScan,
		ScanJobConfig{LiveHostsOnly: true})

	jobs := s.GetJobs()

	var found bool
	for _, j := range jobs {
		if j.ID == inserted.ID {
			found = true
		}
	}
	assert.True(t, found, "seeded job must appear in GetJobs result")
}

// ─────────────────────────────────────────────────────────────────────────────
// RemoveJob — removes from DB and memory
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_RemoveJob_DeletesFromDB(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)
	ctx := context.Background()

	// Add a job properly through AddScanJob so it is in memory.
	err := s.AddScanJob(ctx, "integ-remove-test", "0 * * * *", &ScanJobConfig{})
	require.NoError(t, err)

	var jobID uuid.UUID
	s.mu.RLock()
	for _, j := range s.jobs {
		if j.Config.Name == "integ-remove-test" {
			jobID = j.ID
		}
	}
	s.mu.RUnlock()
	require.NotEqual(t, uuid.Nil, jobID)

	err = s.RemoveJob(ctx, jobID)
	require.NoError(t, err)

	// Must be gone from memory.
	s.mu.RLock()
	_, stillExists := s.jobs[jobID]
	s.mu.RUnlock()
	assert.False(t, stillExists)

	// Must be gone from the database.
	var count int
	err = database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scheduled_jobs WHERE id = $1`, jobID).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 0, count)
}

// A CIDR with host bits set (the schedule API accepts 127.10.13.5/24) must
// still match its registered network, rather than error because the cidr type
// rejects host bits.
func TestIntegration_CIDRScanAllowed_NormalisesHostBits(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)
	ctx := context.Background()

	_, err := database.ExecContext(ctx, `DELETE FROM networks WHERE cidr = '127.10.13.0/24'`)
	require.NoError(t, err)
	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`INSERT INTO networks (name, cidr, discovery_method, is_active, scan_enabled)
		 VALUES ('integ-gate-host-bits', '127.10.13.0/24', 'tcp', true, false) RETURNING id`,
	).Scan(&id))
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM networks WHERE id = $1`, id)
	})

	allowed, err := s.cidrScanAllowed(ctx, "127.10.13.5/24")
	require.NoError(t, err)
	assert.False(t, allowed, "host bits must not hide the registered network's scan_enabled=false")

	allowed, err = s.cidrDiscoveryAllowed(ctx, "127.10.13.5/24")
	require.NoError(t, err)
	assert.True(t, allowed, "the network is active, so discovery is allowed")

	allowed, err = s.cidrScanAllowed(ctx, "127.10.14.7/24")
	require.NoError(t, err)
	assert.True(t, allowed, "an unregistered CIDR is allowed")
}

// ─────────────────────────────────────────────────────────────────────────────
// Reload — schedules changed through the schedule repository after Start
// ─────────────────────────────────────────────────────────────────────────────

func TestIntegration_Reload_FollowsScheduleChangesAfterStart(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	schedules := db.NewScheduleRepository(database)

	s := newIntegrationScheduler(t, database)
	require.NoError(t, s.Start())
	t.Cleanup(func() { s.Stop() })

	registered := func(id uuid.UUID) *ScheduledJob {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.jobs[id]
	}

	// Created after Start, the way the API creates it.
	schedule, err := schedules.CreateSchedule(ctx, db.CreateScheduleInput{
		Name:           "reload-" + uuid.NewString(),
		JobType:        db.ScheduledJobTypeDiscovery,
		CronExpression: "0 3 * * *",
		JobConfig:      map[string]interface{}{"network": "10.99.0.0/24", "method": "ping"},
		Enabled:        true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = schedules.DeleteSchedule(context.Background(), schedule.ID) })

	require.Nil(t, registered(schedule.ID), "the scheduler has not been told yet")
	require.NoError(t, s.Reload(ctx))
	job := registered(schedule.ID)
	require.NotNil(t, job, "a schedule created after Start must be registered")
	firstCronID := job.CronID

	// A reload with nothing changed leaves the entry alone.
	require.NoError(t, s.Reload(ctx))
	assert.Equal(t, firstCronID, registered(schedule.ID).CronID)

	// A changed cron expression replaces the entry.
	newCronExpr := "30 4 * * *"
	_, err = schedules.UpdateSchedule(ctx, schedule.ID, db.UpdateScheduleInput{CronExpression: &newCronExpr})
	require.NoError(t, err)
	require.NoError(t, s.Reload(ctx))
	job = registered(schedule.ID)
	require.NotNil(t, job)
	assert.Equal(t, newCronExpr, job.Config.CronExpression)
	assert.NotEqual(t, firstCronID, job.CronID)

	// Disabled: no longer registered. Enabled again: registered.
	require.NoError(t, schedules.DisableSchedule(ctx, schedule.ID))
	require.NoError(t, s.Reload(ctx))
	assert.Nil(t, registered(schedule.ID), "a disabled schedule must not stay registered")

	require.NoError(t, schedules.EnableSchedule(ctx, schedule.ID))
	require.NoError(t, s.Reload(ctx))
	assert.NotNil(t, registered(schedule.ID))

	// Deleted: gone.
	require.NoError(t, schedules.DeleteSchedule(ctx, schedule.ID))
	require.NoError(t, s.Reload(ctx))
	assert.Nil(t, registered(schedule.ID))
}
