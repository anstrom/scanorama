package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	// apiKeyCleanupInterval is how often expired API keys are deactivated.
	apiKeyCleanupInterval = time.Hour
	// retentionInterval is how often expired scan history is deleted.
	retentionInterval = time.Hour
	// dnsRefreshInterval is how often stale DNS cache entries are re-resolved.
	dnsRefreshInterval = 15 * time.Minute
	// Bound each pass and give individual lookups a deadline.
	dnsEnrichmentBatch   = 50
	dnsEnrichmentTimeout = 10 * time.Second
	// dnsZoneSyncCheckInterval is how often DNS zones are checked for a due
	// periodic sync; each zone's own interval decides whether it syncs.
	dnsZoneSyncCheckInterval = time.Minute
	// maintenanceStopTimeout bounds how long shutdown waits for the tasks.
	maintenanceStopTimeout = 5 * time.Second
)

// startMaintenance runs the periodic housekeeping: deactivating expired API
// keys, deleting expired scan history, refreshing stale DNS cache entries and
// inferred device types, syncing DNS zones that are due and pruning the OIDC
// sign-in rate limits. It runs until stopMaintenance.
func (s *Server) startMaintenance(ctx context.Context) {
	if s.database == nil {
		return
	}
	mctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.maintenanceCancel = cancel
	s.mu.Unlock()

	if s.scanQueue != nil && s.netfilter != nil {
		s.maintenanceWG.Go(func() { s.watchConntrack(mctx) })
	}

	if s.reclassifier != nil || s.config != nil {
		s.maintenanceWG.Add(1)
		go func() {
			defer s.maintenanceWG.Done()
			if s.reclassifier != nil {
				s.backfillVendors(mctx)
			}
			runPeriodic(mctx, s.logger, "inventory", time.Hour, s.refreshInventory)
		}()
	}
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

	retention := services.NewRetentionService(
		db.NewRetentionRepository(s.database), db.NewSettingsRepository(s.database), s.logger)
	s.maintenanceWG.Add(1)
	go func() {
		defer s.maintenanceWG.Done()
		runPeriodic(mctx, s.logger, "scan history cleanup", retentionInterval, retention.Purge)
	}()

	if s.dnsResolver != nil {
		hosts := db.NewHostRepository(s.database)
		enricher := enrichment.NewDNSEnricher(s.dnsResolver, db.NewDNSRepository(s.database), hosts)
		s.maintenanceWG.Add(1)
		go func() {
			defer s.maintenanceWG.Done()
			var after uuid.UUID
			runPeriodic(mctx, s.logger, "dns cache refresh", dnsRefreshInterval, func(ctx context.Context) error {
				return s.refreshDNS(ctx, hosts, enricher, &after)
			})
		}()
	}

	if s.dnsZones != nil {
		s.maintenanceWG.Add(1)
		go func() {
			defer s.maintenanceWG.Done()
			runPeriodic(mctx, s.logger, "dns zone sync", dnsZoneSyncCheckInterval, s.dnsZones.SyncDue)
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

func (s *Server) refreshDNS(
	ctx context.Context, hosts *db.HostRepository, enricher *enrichment.DNSEnricher, after *uuid.UUID,
) error {
	refreshErr := s.dnsResolver.RefreshStale(ctx)
	if ctx.Err() != nil {
		return errors.Join(refreshErr, ctx.Err())
	}
	batch, err := hosts.ListUnnamedHostsWithReverseNames(ctx, *after, dnsEnrichmentBatch)
	if err != nil {
		return errors.Join(refreshErr, err)
	}
	for _, host := range batch {
		if ctx.Err() != nil {
			return errors.Join(refreshErr, ctx.Err())
		}
		hctx, cancel := context.WithTimeout(ctx, dnsEnrichmentTimeout)
		refreshErr = errors.Join(refreshErr, enricher.EnrichHost(hctx, host))
		cancel()
		if ctx.Err() == nil {
			refreshErr = errors.Join(refreshErr, hosts.RefreshDeviceType(ctx, host.ID))
		}
		*after = host.ID
	}
	// Advance even if a host failed enrichment, and wrap at the end.
	if len(batch) < dnsEnrichmentBatch {
		*after = uuid.Nil
	}
	return refreshErr
}

// Refresh roles before checking support. Both passes lock the same hosts, and
// a concurrent support check can make the role refresh skip a host twice on
// every tick. An error in one pass must not prevent the other.
func (s *Server) refreshInventory(ctx context.Context) error {
	var roles, support error
	if s.reclassifier != nil {
		roles = s.reclassifier.RefreshAll(ctx)
	}
	if s.config != nil && ctx.Err() == nil {
		support = s.identityRepository().Reevaluate(ctx, s.config.API.Lifecycle.OnlineRefresh)
	}
	return errors.Join(roles, support)
}

// stopMaintenance stops the housekeeping goroutines and waits for them.
func (s *Server) stopMaintenance(ctx context.Context) {
	s.mu.Lock()
	cancel := s.maintenanceCancel
	s.maintenanceCancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	ctx, cancelWait := context.WithTimeout(ctx, maintenanceStopTimeout)
	defer cancelWait()
	done := make(chan struct{})
	go func() {
		s.maintenanceWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.logger.Warn("Maintenance tasks did not stop in time")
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

func (s *Server) identityRepository() *db.IdentityRepository {
	repo := db.NewIdentityRepository(s.database)
	cfg := s.config.API.Lifecycle
	repo.Policy.ObservationMaxAge = cfg.ObservationMaxAge
	repo.Policy.SnapshotMaxAge = cfg.SnapshotMaxAge
	if s.identities != nil {
		repo.SupportCatalog = s.identities.SupportCatalog
	}
	return repo
}
