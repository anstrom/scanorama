package services

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/internal/enrichment"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// Post-discovery onboarding settings keys and defaults.
const (
	SettingAutoEnrichNewHosts = "discovery.auto_enrich_new_hosts"
	SettingAutoScanNewHosts   = "discovery.auto_scan_new_hosts"
	SettingAutoScanMaxHosts   = "discovery.auto_scan_max_hosts"

	DefaultAutoScanMaxHosts = 25

	postDiscoveryLookupTimeout  = 30 * time.Second
	postDiscoveryEnrichTimeout  = 2 * time.Minute
	postDiscoveryRefreshTimeout = 30 * time.Second
	postDiscoveryQueueTimeout   = 1 * time.Minute
	postDiscoverySettingTimeout = 3 * time.Second
)

// smartScanSettingsReader is the subset of *db.SettingsRepository used by
// SmartScanService.
type smartScanSettingsReader interface {
	GetBoolSetting(ctx context.Context, key string) (bool, error)
	GetIntSetting(ctx context.Context, key string) (int, error)
}

// OnHostsDiscovered is the PostDiscoveryHook callback invoked after discovery
// persists newly seen hosts. It:
//  1. Short-circuits when both discovery.auto_enrich_new_hosts and
//     discovery.auto_scan_new_hosts are disabled.
//  2. Filters out gone, ignored, and network-excluded hosts (fail-closed).
//  3. Runs lightweight Tier 0 enrichment (DNS PTR/forward + unicast mDNS) on
//     its own timeout budget when discovery.auto_enrich_new_hosts is enabled
//     (default true), then updates knowledge scores and device types.
//  4. On an independent timeout budget, reloads hosts and exclusions and
//     queues Smart Scan onboarding up to discovery.auto_scan_max_hosts when
//     discovery.auto_scan_new_hosts is enabled (default false).
func (s *SmartScanService) OnHostsDiscovered(database *db.DB, newIPs []net.IP) {
	if len(newIPs) == 0 {
		return
	}

	autoEnrich := s.readBoolSetting(context.Background(), SettingAutoEnrichNewHosts, true)
	autoScan := s.readBoolSetting(context.Background(), SettingAutoScanNewHosts, false)
	if !autoEnrich && !autoScan {
		return
	}

	lookupCtx, lookupCancel := context.WithTimeout(context.Background(), postDiscoveryLookupTimeout)
	hosts := s.loadHostsByIPs(lookupCtx, newIPs)
	if len(hosts) == 0 {
		lookupCancel()
		return
	}

	excluded, err := s.loadExclusions(lookupCtx, hosts)
	lookupCancel()
	if err != nil {
		s.logger.Warn("Post-discovery onboarding skipped: failed to load exclusions", "error", err)
		return
	}

	eligible := filterEligibleDiscovered(hosts, excluded)
	if len(eligible) == 0 {
		return
	}

	if autoEnrich {
		s.runTier0AndRefresh(database, eligible)
	}

	if !autoScan {
		return
	}

	queueCtx, queueCancel := context.WithTimeout(context.Background(), postDiscoveryQueueTimeout)
	defer queueCancel()
	maxHosts := s.readAutoScanMaxHosts(queueCtx)
	s.queueDiscoveredHosts(queueCtx, eligible, maxHosts)
}

func filterEligibleDiscovered(hosts []*db.Host, excluded db.ExclusionList) []*db.Host {
	eligible := make([]*db.Host, 0, len(hosts))
	for _, h := range hosts {
		if h == nil || h.Status != db.HostStatusUp || skipReason(h, excluded) != "" {
			continue
		}
		eligible = append(eligible, h)
	}
	return eligible
}

func (s *SmartScanService) loadHostsByIPs(ctx context.Context, ips []net.IP) []*db.Host {
	if s.hostByIPFn == nil {
		return nil
	}
	hosts := make([]*db.Host, 0, len(ips))
	for _, ip := range ips {
		if len(ip) == 0 {
			continue
		}
		h, err := s.hostByIPFn(ctx, db.IPAddr{IP: ip})
		if err != nil || h == nil {
			s.logger.Debug("Post-discovery host lookup skipped", "ip", ip.String(), "error", err)
			continue
		}
		hosts = append(hosts, h)
	}
	return hosts
}

func (s *SmartScanService) runTier0AndRefresh(database *db.DB, hosts []*db.Host) {
	if s.tier0EnrichFn != nil {
		enrichCtx, enrichCancel := context.WithTimeout(context.Background(), postDiscoveryEnrichTimeout)
		s.tier0EnrichFn(enrichCtx, database, hosts)
		enrichCancel()
	}

	// Dedicated budget so a slow DNS/mDNS pass does not discard score and
	// device-type refreshes for hosts that were enriched before timeout.
	refreshCtx, cancel := context.WithTimeout(context.Background(), postDiscoveryRefreshTimeout)
	defer cancel()
	for _, h := range hosts {
		if refreshCtx.Err() != nil {
			return
		}
		if err := s.hostRepo.RecalculateKnowledgeScore(refreshCtx, h.ID); err != nil {
			s.logger.Warn("Post-discovery knowledge score update failed", "host_id", h.ID, "error", err)
		}
		if err := s.hostRepo.RefreshDeviceType(refreshCtx, h.ID); err != nil {
			s.logger.Warn("Post-discovery device type refresh failed", "host_id", h.ID, "error", err)
		}
	}
}

func (s *SmartScanService) queueDiscoveredHosts(
	ctx context.Context, candidates []*db.Host, maxHosts int,
) {
	// Reload every candidate and re-check exclusions before queueing so hosts
	// deleted, ignored, or excluded while Tier 0 ran are never scanned.
	reloaded := make([]*db.Host, 0, len(candidates))
	for _, h := range candidates {
		current, err := s.hostRepo.GetHost(ctx, h.ID)
		if err != nil || current == nil {
			s.logger.Debug("Post-discovery host reload skipped", "host_id", h.ID, "error", err)
			continue
		}
		reloaded = append(reloaded, current)
	}
	if len(reloaded) == 0 {
		return
	}

	excluded, err := s.loadExclusions(ctx, reloaded)
	if err != nil {
		s.logger.Warn("Post-discovery auto-scan skipped: failed to reload exclusions", "error", err)
		return
	}

	queued := 0
	for _, current := range filterEligibleDiscovered(reloaded, excluded) {
		if queued >= maxHosts {
			s.logger.Info("Post-discovery auto-scan cap reached",
				"queued", queued, "total_eligible", len(reloaded))
			break
		}
		stage, err := s.evaluateHost(ctx, current, excluded)
		if err != nil {
			s.logger.Warn("Post-discovery stage evaluation failed", "host_id", current.ID, "error", err)
			continue
		}
		if stage.Stage == stageSkip {
			continue
		}
		if s.autoQueueStage(ctx, current, stage) {
			queued++
		}
	}
}

func (s *SmartScanService) readBoolSetting(ctx context.Context, key string, fallback bool) bool {
	if s.settingsRepo == nil {
		return fallback
	}
	qCtx, cancel := context.WithTimeout(ctx, postDiscoverySettingTimeout)
	defer cancel()
	val, err := s.settingsRepo.GetBoolSetting(qCtx, key)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			s.logger.Warn("Failed to read boolean setting; using default",
				"key", key, "default", fallback, "error", err)
		}
		return fallback
	}
	return val
}

func (s *SmartScanService) readAutoScanMaxHosts(ctx context.Context) int {
	if s.settingsRepo == nil {
		return DefaultAutoScanMaxHosts
	}
	qCtx, cancel := context.WithTimeout(ctx, postDiscoverySettingTimeout)
	defer cancel()
	n, err := s.settingsRepo.GetIntSetting(qCtx, SettingAutoScanMaxHosts)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			s.logger.Warn("Failed to read auto_scan_max_hosts; using default", "error", err)
		}
		return DefaultAutoScanMaxHosts
	}
	if n <= 0 {
		return DefaultAutoScanMaxHosts
	}
	return min(n, MaxBatchLimit)
}

// runTier0Enrichment performs zero-nmap DNS and unicast mDNS enrichment for
// newly discovered hosts concurrently.
func runTier0Enrichment(ctx context.Context, database *db.DB, hosts []*db.Host) {
	if database == nil || len(hosts) == 0 {
		return
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		resolver := internaldns.New(database)
		dnsRepo := db.NewDNSRepository(database)
		hostRepo := db.NewHostRepository(database)
		enrichment.NewDNSEnricher(resolver, dnsRepo, hostRepo).EnrichHosts(ctx, hosts)
	})
	wg.Go(func() {
		deviceRepo := db.NewDeviceRepository(database)
		enrichment.NewMDNSEnricher().EnrichHosts(ctx, hosts, deviceRepo)
	})
	wg.Wait()
}
