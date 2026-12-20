package api

import (
	"context"
	"log/slog"
	"time"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
)

const (
	// apiKeyCleanupInterval is how often expired API keys are deactivated.
	apiKeyCleanupInterval = time.Hour
	// dnsRefreshInterval is how often stale DNS cache entries are re-resolved.
	dnsRefreshInterval = 15 * time.Minute
	// maintenanceStopTimeout bounds how long shutdown waits for the tasks.
	maintenanceStopTimeout = 5 * time.Second
)

// startMaintenance runs the periodic housekeeping: deactivating expired API
// keys, refreshing stale DNS cache entries and pruning the OIDC sign-in rate
// limits. It runs until stopMaintenance.
func (s *Server) startMaintenance(ctx context.Context) {
	if s.database == nil {
		return
	}
	mctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.maintenanceCancel = cancel
	s.mu.Unlock()

	keys := auth.NewAPIKeyRepository(s.database)
	s.maintenanceWG.Add(1)
	go func() {
		defer s.maintenanceWG.Done()
		runPeriodic(mctx, s.logger, "api key cleanup", apiKeyCleanupInterval, func(ctx context.Context) error {
			n, err := keys.CleanupExpiredKeys(ctx)
			if err == nil && n > 0 {
				s.logger.Info("Deactivated expired API keys", "count", n)
			}
			return err
		})
	}()

	if s.dnsResolver != nil {
		s.maintenanceWG.Add(1)
		go func() {
			defer s.maintenanceWG.Done()
			runPeriodic(mctx, s.logger, "dns cache refresh", dnsRefreshInterval, s.dnsResolver.RefreshStale)
		}()
	}

	if s.oidcHandler != nil {
		s.maintenanceWG.Add(1)
		go func() {
			defer s.maintenanceWG.Done()
			runPeriodic(mctx, s.logger, "oidc rate limit cleanup", apihandlers.OIDCRateWindow,
				func(context.Context) error {
					s.oidcHandler.CleanupRateLimits()
					return nil
				})
		}()
	}
}

// stopMaintenance stops the housekeeping goroutines and waits for them.
func (s *Server) stopMaintenance() {
	s.mu.Lock()
	cancel := s.maintenanceCancel
	s.maintenanceCancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		s.maintenanceWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(maintenanceStopTimeout):
		s.logger.Warn("Maintenance tasks did not stop in time", "timeout", maintenanceStopTimeout)
	}
}

// runPeriodic calls fn immediately and then every interval until ctx ends.
// A failing run is logged and does not stop the loop.
func runPeriodic(
	ctx context.Context, logger *slog.Logger, name string, interval time.Duration, fn func(context.Context) error,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := fn(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("Maintenance task failed", "task", name, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunNamedDevices picks up existing inventory on startup and names that
// arrive later from independent enrichment jobs, even with the API disabled.
func RunNamedDevices(ctx context.Context, database *db.DB, logger *slog.Logger) {
	repo := db.NewDeviceRepository(database)
	runPeriodic(ctx, logger, "named device creation", time.Minute, func(ctx context.Context) error {
		n, err := repo.CreateNamedDevices(ctx)
		if n > 0 {
			logger.Info("Created devices from host names", "count", n)
		}
		return err
	})
}
