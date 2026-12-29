// Package services - Smart Scan orchestration service.
// Evaluates per-host knowledge gaps and queues the appropriate next scan stage.
package services

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/ubiquiti"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/scanning"
)

// smartScanQueryTimeout caps suggestion-aggregation queries.
const smartScanQueryTimeout = 5 * time.Second

// staleThreshold is how old last_seen must be before a host is considered stale.
const staleThreshold = db.SmartStaleDays * 24 * time.Hour

// failUnqueuedTimeout caps the update that marks an unqueued smart scan failed.
const failUnqueuedTimeout = 5 * time.Second

// hostHasServicesQueryTimeout caps per-host existence-check queries.
const hostHasServicesQueryTimeout = 3 * time.Second

// maxBatchHostsQuery is the maximum number of hosts fetched in a batch resolve.
const maxBatchHostsQuery = 500

// ScanStage describes what the Smart Scan orchestrator recommends doing next
// for a specific host.
type ScanStage struct {
	// Stage is the recommended next step; skip means nothing is needed.
	Stage string `json:"stage" enums:"os_detection,port_expansion,service_scan,identity_enrichment,device_identification,full_tcp,refresh,skip"` //nolint:lll // swagger enum list
	// ScanType is the nmap scan type to use.
	ScanType string `json:"scan_type"`
	// Ports is the port specification.
	Ports string `json:"ports"`
	// OSDetection is whether to enable OS fingerprinting.
	OSDetection bool `json:"os_detection"`
	// ProfileID is the profile to attribute the scan to (may be nil).
	ProfileID *string `json:"profile_id,omitempty"`
	// Reason is a human-readable explanation.
	Reason string `json:"reason"`
	// runOptions is the nmap tuning the stage takes from its profile
	// (timing, -sV, scripts); nil for none.
	runOptions *db.ScanRunOptions
	// historyKey distinguishes a partial check within a public stage.
	historyKey string
}

// SuggestionGroup aggregates hosts that share the same knowledge gap.
type SuggestionGroup struct {
	Count       int    `json:"count"`
	Description string `json:"description"`
	Action      string `json:"action"` // matches ScanStage.Stage
}

// SuggestionSummary holds fleet-wide gap counts for the dashboard widget.
type SuggestionSummary struct {
	NoOSInfo    SuggestionGroup `json:"no_os_info"`
	NoPorts     SuggestionGroup `json:"no_ports"`
	NoServices  SuggestionGroup `json:"no_services"`
	Stale       SuggestionGroup `json:"stale"`
	WellKnown   SuggestionGroup `json:"well_known"`
	TotalHosts  int             `json:"total_hosts"`
	GeneratedAt time.Time       `json:"generated_at"`
}

// BatchFilter constrains which hosts to include in a batch smart-scan trigger.
type BatchFilter struct {
	ExcludeSlow       bool        // omit hosts flagged slow for this batch only
	Stage             string      // empty = all eligible stages; otherwise one of ScanStage.Stage values
	HostIDs           []uuid.UUID // non-empty = only these hosts; empty = all hosts
	NetworkCIDR       string      // non-empty = only hosts whose IP falls within this CIDR
	OSFamily          string      // non-empty = only hosts whose os_family matches (case-insensitive)
	Limit             int         // max hosts to queue; <= 0 = DefaultBatchLimit, capped at MaxBatchLimit
	Source            string      // db.ScanSourceAPI / ScanSourceScheduled; defaults to ScanSourceAPI
	FillGaps          bool        // also hosts due for OS detection or without a certain type, whatever their score
	ScoreThreshold    int         // 0 = no filter; >0 = only hosts with knowledge_score < threshold
	MaxStalenessHours int         // 0 = no filter; >0 = only hosts not seen within N hours
	// Selected makes the batch exactly HostIDs: an empty list queues nothing,
	// and a Stage runs on each of them, not only where it is the next gap.
	Selected bool
}

// ProfileRecommendation suggests a scan profile for a group of hosts sharing
// the same detected OS family.
type ProfileRecommendation struct {
	OSFamily  string `json:"os_family"`
	HostCount int    `json:"host_count"` // eligible hosts, capped at DefaultBatchLimit
	// HostIDs is the hosts counted; the host_id filter field lists them.
	HostIDs     []string `json:"host_ids"`
	ProfileID   string   `json:"profile_id"`
	ProfileName string   `json:"profile_name"`
	Action      string   `json:"action"` // the ScanStage.Stage value to use
}

// BatchResult summarizes the outcome of a QueueBatch call.
type BatchResult struct {
	Queued  int `json:"queued"`
	Skipped int `json:"skipped"`
	// Excluded counts the skipped hosts covered by an exclusion.
	Excluded int `json:"excluded"`
	// Vacated counts the skipped hosts whose address another host holds.
	Vacated int `json:"vacated"`
	// InFlight counts the skipped hosts whose stage already has a scan
	// pending or running.
	InFlight int `json:"in_flight"`
	// Unavailable counts the skipped hosts that are not up or are ignored by
	// scanning. A batch over a network or OS family never considers them.
	Unavailable int `json:"unavailable"`
	// Failed counts the skipped hosts whose scan could not be queued.
	Failed  int                `json:"failed"`
	Details []BatchDetailEntry `json:"details"`
}

// BatchDetailEntry records what happened for a single host in a batch.
type BatchDetailEntry struct {
	HostID string `json:"host_id"`
	Stage  string `json:"stage"`
	ScanID string `json:"scan_id,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// DefaultBatchLimit is the number of hosts a batch queues when the filter
// sets no limit; MaxBatchLimit is the most it may queue.
const (
	DefaultBatchLimit = 50
	MaxBatchLimit     = 500
)

// smartHostRepository is the subset of db.HostRepository used by SmartScanService.
type smartHostRepository interface {
	BatchSkips(context.Context, db.HostFilters, int, *time.Time) ([]db.BatchSkip, error)
	GetHost(ctx context.Context, id uuid.UUID) (*db.Host, error)
	ListHosts(ctx context.Context, filters *db.HostFilters, offset, limit int) ([]*db.Host, int64, error)
	RecalculateKnowledgeScore(ctx context.Context, hostID uuid.UUID) error
	RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error
}

// stageSkip is the Stage value returned when no scan action is recommended.
const stageSkip = "skip"

// hostStatusGone is the hosts.status value for hosts the scanner has
// stopped trying. Duplicated as a literal would trip goconst; reused here
// and in QueueIdentityEnrichment to guard against probing gone hosts.
const hostStatusGone = "gone"

// stageIdentityEnrichment is returned when a host is up but has no usable
// name from any cheap-to-check source — SmartScan queues a light probe of
// common identity surfaces (SSH/HTTP/SNMP/TLS) so post-scan enrichment can
// harvest mDNS/SNMP sysName/PTR/cert signals on the next pass.
const stageIdentityEnrichment = "identity_enrichment"

const (
	stageOSDetection   = "os_detection"
	stagePortExpansion = "port_expansion"
	stageServiceScan   = "service_scan"
	stageRefresh       = "refresh"
	// stageDeviceIdentification checks uncertain roles and router models.
	stageDeviceIdentification = "device_identification"
	uniFiModelCheck           = "unifi_model"
	// stageFullTCP scans all 65535 TCP ports on genuinely fast, non-filtered
	// hosts when opt-in full TCP follow-ups are enabled or explicitly batched.
	stageFullTCP = "full_tcp"
	// stageTimingSample measures how fast a host answers, for full TCP eligibility.
	stageTimingSample = "timing_sample"
)

// Device identification stage tuning.
const (
	// deviceTypeLowConfidence is the classifier confidence below which a
	// host's type is uncertain enough to probe for more evidence. One rule
	// alone (a host name, a vendor) scores 40-49.
	deviceTypeLowConfidence = db.UncertainTypeConfidence
	// identificationRetryInterval is how long after a device identification
	// scan the stage is not recommended again for the host: what the scan
	// could not identify, a rerun soon after will not either.
	identificationRetryInterval = db.IdentificationRetryInterval
)

// Stage-specific fallback port strings. Referenced by both SmartScanService
// and stageDefaultPorts in portresolver.go — single source of truth.
const (
	// osDetectionPorts are probed to gather enough open-port signal for OS fingerprinting.
	osDetectionPorts = "22,80,135,443,445,3389"

	// identityEnrichmentPorts are the ports SmartScan probes when running an
	// identity_enrichment stage. Each is an identity surface:
	//
	//	22  — SSH banner / host keys
	//	80  — HTTP Server / title / redirect
	//	443 — TLS cert CN / SANs
	identityEnrichmentPorts = "22,80,443"

	// refreshPorts is the default port range for a stale-host refresh scan.
	refreshPorts = "1-1024"
)

// Auto-progression defaults. Exported so the API server can pass them
// explicitly to WithAutoProgression rather than using magic numbers.
const (
	AutoProgressDefaultThreshold    = 80 // re-queue when knowledge score < 80
	AutoProgressDefaultMaxPerWindow = 3  // max auto-queues per host per window
	AutoProgressDefaultWindowHours  = 24 // rolling window duration in hours
)

// A plan holds one read of the evidence for the entire selection.
type scanPlan struct {
	*SmartScanService
	knowledge map[uuid.UUID]db.ScanKnowledge
}

// SmartScanService evaluates host knowledge gaps and queues targeted scans.
type SmartScanService struct {
	database       *db.DB
	smartRepo      *db.SmartScanRepository
	hostRepo       smartHostRepository
	profileManager *profiles.Manager
	scanRepo       scanRepository
	dispatcher     ScanEnqueuer
	logger         *slog.Logger

	// portListResolver augments stage port lists from settings, OS hints, and
	// fleet history. Nil means hardcoded defaults are used (fail-open).
	portListResolver portListResolverIface

	knowledgeFn func(context.Context, []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error)

	// exclusionsFn returns the network exclusions that apply to targets.
	// Nil means no exclusions are checked; tests only.
	exclusionsFn func(ctx context.Context, targets []string) (db.ExclusionList, error)

	// stageTakenFn reports whether the smart scan with the given name (one
	// host and stage) is pending or running, or ran since the given time,
	// whatever its source. Nil means the check is skipped; tests only.
	stageTakenFn func(ctx context.Context, name string, since time.Time) (bool, error)

	// inFlightFn reports whether the smart scan with the given name (one
	// host and stage) is pending and queued, or running. Batch and scheduled
	// smart scans skip such a host. Nil means the check is skipped; tests only.
	inFlightFn func(ctx context.Context, name string) (bool, error)

	// autoQueueLocks holds one *sync.Mutex per host address. Auto-progression
	// and batches hold it from the stage check to the scan insert so that
	// post-scan hooks and batches running at once for the same host cannot
	// both queue the stage. Entries
	// are never removed; the map grows to one small mutex per address that
	// has been auto-queued, so it is bounded by the number of hosts.
	autoQueueLocks sync.Map

	// failUnqueuedFn marks a smart scan failed when its row was created but it
	// could not be queued or started, so it does not sit pending forever.
	// Nil means nothing is marked; tests only.
	failUnqueuedFn func(ctx context.Context, id uuid.UUID) error

	// settingsRepo reads runtime settings for post-discovery onboarding and
	// optional Smart Scan stages. Nil falls back to safe defaults.
	settingsRepo smartScanSettingsReader

	// hostByIPFn looks up a host row by IP for post-discovery hooks.
	hostByIPFn func(ctx context.Context, ip db.IPAddr) (*db.Host, error)

	// tier0EnrichFn runs lightweight post-discovery DNS + mDNS enrichment.
	// Overridable in tests.
	tier0EnrichFn func(ctx context.Context, database *db.DB, hosts []*db.Host)

	// fullTCPTimingFn reads the host's latest scan timing and TCP port-state
	// breakdown to decide Full TCP eligibility. Nil disables timing lookup.
	fullTCPTimingFn func(ctx context.Context, hostID uuid.UUID) (db.HostFullTCPTiming, error)

	// auto-progression: re-queue hosts whose knowledge score is still below
	// threshold after a scan completes. Disabled by default (opt-in).
	autoProgressEnabled   bool
	autoProgressThreshold int
	autoProgressMaxPerWin int
	autoProgressWindow    time.Duration
}

// WithAutoProgression enables the post-scan auto-queuing feature. When enabled,
// ReEvaluateHosts queues the next scan stage for any host whose knowledge
// score after a scan is still below threshold — at most maxPerWindow auto
// scans per host, and each stage once, within windowHours (see
// autoQueueStage). Pass 0 for maxPerWindow or windowHours to use defaults.
func (s *SmartScanService) WithAutoProgression(threshold, maxPerWindow, windowHours int) *SmartScanService {
	s.autoProgressEnabled = true
	s.autoProgressThreshold = threshold
	if s.autoProgressThreshold <= 0 {
		s.autoProgressThreshold = AutoProgressDefaultThreshold
	}
	s.autoProgressMaxPerWin = maxPerWindow
	if s.autoProgressMaxPerWin <= 0 {
		s.autoProgressMaxPerWin = AutoProgressDefaultMaxPerWindow
	}
	wh := windowHours
	if wh <= 0 {
		wh = AutoProgressDefaultWindowHours
	}
	s.autoProgressWindow = time.Duration(wh) * time.Hour
	return s
}

// WithPortListResolver wires a dynamic port resolver into the service.
// When set, stage methods call Resolve instead of returning hardcoded strings.
func (s *SmartScanService) WithPortListResolver(r *PortListResolver) *SmartScanService {
	s.portListResolver = r
	return s
}

// NewSmartScanService creates a new SmartScanService.
func NewSmartScanService(
	database *db.DB,
	profileManager *profiles.Manager,
	dispatcher ScanEnqueuer,
	logger *slog.Logger,
) *SmartScanService {
	hostRepo := db.NewHostRepository(database)
	svc := &SmartScanService{
		database:       database,
		smartRepo:      db.NewSmartScanRepository(database),
		hostRepo:       hostRepo,
		profileManager: profileManager,
		scanRepo:       db.NewScanRepository(database),
		dispatcher:     dispatcher,
		settingsRepo:   db.NewSettingsRepository(database),
		logger:         logger.With("service", "smart_scan"),
	}
	svc.knowledgeFn = svc.loadKnowledge
	svc.exclusionsFn = db.NewNetworkRepository(database).ApplicableExclusions
	svc.stageTakenFn = svc.smartRepo.SmartScanStageTaken
	svc.inFlightFn = svc.smartRepo.SmartScanInFlight
	svc.failUnqueuedFn = svc.smartRepo.FailUnqueuedScan
	svc.hostByIPFn = hostRepo.GetByIP
	svc.tier0EnrichFn = runTier0Enrichment
	svc.fullTCPTimingFn = svc.smartRepo.HostFullTCPTiming
	return svc
}

// GetSuggestions aggregates host gap counts, fleet-wide or, when networkCIDR
// is non-empty, for hosts whose IP falls within it (a bare IP matches only
// that host). Results are computed on-demand from the existing hosts table —
// no separate suggestions table needed.
func (s *SmartScanService) GetSuggestions(ctx context.Context, networkCIDR string) (*SuggestionSummary, error) {
	ctx, cancel := context.WithTimeout(ctx, smartScanQueryTimeout)
	defer cancel()

	counts, err := s.smartRepo.SuggestionCounts(ctx, networkCIDR)
	if err != nil {
		return nil, err
	}
	noOS, noPorts, noServices := counts.NoOSInfo, counts.NoPorts, counts.NoServices
	stale, wellKnown, total := counts.Stale, counts.WellKnown, counts.Total

	return &SuggestionSummary{
		NoOSInfo: SuggestionGroup{
			Count:       noOS,
			Description: "Hosts needing OS detection or renewal",
			Action:      stageOSDetection,
		},
		NoPorts: SuggestionGroup{
			Count:       noPorts,
			Description: "Hosts with OS known but no open ports found",
			Action:      stagePortExpansion,
		},
		NoServices: SuggestionGroup{
			Count:       noServices,
			Description: "Hosts with open ports but no service identification",
			Action:      stageServiceScan,
		},
		Stale: SuggestionGroup{
			Count:       stale,
			Description: "Hosts not scanned in the last 30 days",
			Action:      stageRefresh,
		},
		WellKnown: SuggestionGroup{
			Count:       wellKnown,
			Description: "Hosts with comprehensive knowledge (score ≥ 80)",
			Action:      stageSkip,
		},
		TotalHosts:  total,
		GeneratedAt: time.Now(),
	}, nil
}

// GetProfileRecommendations returns profile suggestions for OS families with
// hosts eligible for a default port expansion batch.
func (s *SmartScanService) GetProfileRecommendations(ctx context.Context) ([]ProfileRecommendation, error) {
	if s.profileManager == nil {
		return []ProfileRecommendation{}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, smartScanQueryTimeout)
	defer cancel()

	hosts, err := s.resolveHosts(ctx, BatchFilter{}, &BatchResult{})
	if err != nil {
		return nil, fmt.Errorf("failed to load hosts for profile recommendations: %w", err)
	}
	excluded, err := s.loadExclusions(ctx, hosts)
	if err != nil {
		return nil, err
	}

	plan, err := s.plan(ctx, hosts)
	if err != nil {
		return nil, err
	}
	families := plan.portExpansionHosts(ctx, hosts, excluded)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("failed to evaluate hosts for profile recommendations: %w", err)
	}
	recs := make([]ProfileRecommendation, 0)
	for key, ids := range families {
		family := osfamily.Canonical(key)
		// The same rule a scan of such a host uses to pick its profile.
		p, err := s.profileManager.SelectBestProfile(ctx, &db.Host{OSFamily: &family})
		if err != nil {
			continue // no matching profile — skip this OS family
		}
		// Skip generic catch-all profiles (os_family = NULL/empty in DB) — they
		// match every OS family but don't represent a meaningful recommendation.
		if len(p.OSFamily) == 0 {
			continue
		}
		recs = append(recs, ProfileRecommendation{
			OSFamily:    family,
			HostCount:   len(ids),
			HostIDs:     ids,
			ProfileID:   p.ID,
			ProfileName: p.Name,
			Action:      stagePortExpansion,
		})
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].HostCount != recs[j].HostCount {
			return recs[i].HostCount > recs[j].HostCount
		}
		return recs[i].OSFamily < recs[j].OSFamily
	})
	return recs, nil
}

// portExpansionHosts returns, per OS family, the hosts whose next scan stage is
// port expansion.
func (s *scanPlan) portExpansionHosts(
	ctx context.Context, hosts []*db.Host, excluded db.ExclusionList,
) map[string][]string {
	byFamily := make(map[string][]string)
	for _, host := range hosts {
		if ctx.Err() != nil {
			break
		}
		osFamily := s.knowledge[host.ID].Family
		if osFamily == nil || skipReason(host, excluded) != "" {
			continue
		}
		family := strings.ToLower(osfamily.Canonical(*osFamily))
		if family == "" || len(byFamily[family]) >= DefaultBatchLimit {
			continue
		}
		if s.nextGapStage(ctx, host, s.needsDeviceIdentification(host)) == stagePortExpansion &&
			!s.stageInFlight(ctx, host, stagePortExpansion) {
			byFamily[family] = append(byFamily[family], host.ID.String())
		}
	}
	return byFamily
}

// EvaluateHostByID is a convenience wrapper that loads the host then calls EvaluateHost.
func (s *SmartScanService) EvaluateHostByID(ctx context.Context, hostID uuid.UUID) (*ScanStage, error) {
	host, err := s.hostRepo.GetHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	return s.EvaluateHost(ctx, host)
}

// EvaluateHost determines the next recommended scan stage for a single host.
// Returns a ScanStage with Stage == "skip" when no action is recommended.
func (s *SmartScanService) EvaluateHost(ctx context.Context, host *db.Host) (*ScanStage, error) {
	excluded, err := s.loadExclusions(ctx, []*db.Host{host})
	if err != nil {
		return nil, err
	}
	plan, err := s.plan(ctx, []*db.Host{host})
	if err != nil {
		return nil, err
	}
	return plan.evaluateHost(ctx, host, excluded)
}

// evaluateHost is EvaluateHost with the exclusions that apply to host
// already loaded, so batches load them once.
func (s *scanPlan) evaluateHost(
	ctx context.Context, host *db.Host, excluded db.ExclusionList,
) (*ScanStage, error) {
	// Hosts that are gone, ignored, excluded or without an address of their
	// own are always skipped.
	if reason := skipReason(host, excluded); reason != "" {
		return &ScanStage{Stage: stageSkip, Reason: reason}, nil
	}

	host = s.profileHint(host)
	identify := host.Status == "up" && s.needsDeviceIdentification(host)
	switch gap := s.nextGapStage(ctx, host, identify); gap {
	case stageOSDetection:
		stage := s.stageOSDetection(ctx, host)
		if s.knowledge[host.ID].HasOS() {
			stage.Reason = "OS detection is due for renewal"
		}
		return stage, nil
	case stageIdentityEnrichment:
		return s.stageIdentityEnrichment(ctx, host), nil
	case stagePortExpansion, stageServiceScan:
		return s.stageWithProfile(ctx, host, gap), nil
	}

	switch {
	case identify && !s.identificationTriedRecently(ctx, host):
		return s.identificationFor(ctx, host), nil
	case time.Since(host.LastSeen) > staleThreshold:
		refresh := s.stageRefresh(ctx, host)
		refresh.Reason = fmt.Sprintf("last seen %s ago — refreshing scan", time.Since(host.LastSeen).Round(time.Hour))
		return refresh, nil
	default:
		return &ScanStage{Stage: stageSkip, Reason: "host knowledge is sufficient"}, nil
	}
}

// nextGapStage selects the first applicable knowledge gap without resolving
// scan options. Hosts with uncertain device types can advance past a gap
// stage that finished recently so they can reach device identification.
func (s *scanPlan) nextGapStage(ctx context.Context, host *db.Host, identify bool) string {
	k := s.knowledge[host.ID]
	if k.OSDue && host.Status == "up" && (!k.OSTaken || k.OSInFlight) {
		return stageOSDetection
	}
	for _, gap := range gapStages(host, k.HasOS(), k.HasOpenPorts, k.HasServices) {
		if !identify || !s.stageCompletedRecently(ctx, host, gap) {
			return gap
		}
	}
	return ""
}

// A router can have a known role without a model. Keep this in sync
// with needsIdentificationSQL for the count of excluded hosts.
func (s *scanPlan) needsDeviceIdentification(host *db.Host) bool {
	if host.DeviceTypeSource != nil && devicetype.UserDecided(*host.DeviceTypeSource) {
		return false
	}
	if host.DeviceType == nil || *host.DeviceType == "" || *host.DeviceType == string(devicetype.Unknown) ||
		host.DeviceTypeConfidence == nil || *host.DeviceTypeConfidence < deviceTypeLowConfidence {
		return true
	}
	if *host.DeviceType != string(devicetype.Router) {
		return false
	}
	vendor := s.knowledge[host.ID].AdapterVendor
	if vendor == "" && host.Vendor != nil {
		vendor = *host.Vendor
	}
	return !identity.KnownVendor(vendor) || identity.VendorMatchesBrand(vendor, "Ubiquiti")
}

// gapStages returns the knowledge-gap stages that apply to the host, in the
// order smart scan runs them: identity enrichment, port expansion, service
// scan.
func gapStages(host *db.Host, hasOS, hasOpenPorts, hasServices bool) []string {
	gaps := make([]string, 0, 3) //nolint:mnd // one per gap stage
	if host.Status == "up" && !hasUsableHostName(host) {
		gaps = append(gaps, stageIdentityEnrichment)
	}
	if hasOS && !hasOpenPorts {
		gaps = append(gaps, stagePortExpansion)
	}
	if hasOpenPorts && !hasServices {
		gaps = append(gaps, stageServiceScan)
	}
	return gaps
}

// stageCompletedRecently reports whether stage ran and finished within
// identificationRetryInterval (not merely pending or running). If a scan of
// stage is still in flight, it returns false so evaluateHost keeps
// recommending stage — allowing in-flight deduplication to skip re-queuing
// rather than advancing to a later stage prematurely.
func (s *SmartScanService) stageCompletedRecently(ctx context.Context, host *db.Host, stage string) bool {
	if s.stageInFlight(ctx, host, stage) {
		return false
	}
	return s.stageTriedRecently(ctx, host, stage)
}

// stageInFlight reports whether a smart scan of stage for host is currently
// pending or running. On a query error it reports true so evaluateHost does
// not advance to another stage while the current one may still be running.
func (s *SmartScanService) stageInFlight(ctx context.Context, host *db.Host, stage string) bool {
	if s.inFlightFn == nil {
		return false
	}
	inFlight, err := s.scanInFlight(ctx, host.IPAddress.String(), stage)
	if err != nil {
		s.logger.Warn("Smart scan in-flight check failed", "host_id", host.ID, "stage", stage, "error", err)
		return true
	}
	return inFlight
}

// Both identification jobs cover the discovery port. Keep the same
// in-flight guard even if the host's confidence changes while queued.
func (s *SmartScanService) scanInFlight(ctx context.Context, ip, stage string) (bool, error) {
	active, err := s.inFlightFn(ctx, smartScanName(ip, stage))
	if err != nil || active || stage != stageDeviceIdentification {
		return active, err
	}
	return s.inFlightFn(ctx, smartScanName(ip, uniFiModelCheck))
}

// stageTriedRecently reports whether a smart scan of stage for the host is
// pending or running, or ran within identificationRetryInterval. On a query
// error it reports true, so the host moves on rather than being probed again.
func (s *SmartScanService) stageTriedRecently(ctx context.Context, host *db.Host, stage string) bool {
	if s.stageTakenFn == nil {
		return false
	}
	name := smartScanName(host.IPAddress.String(), stage)
	taken, err := s.stageTakenFn(ctx, name, time.Now().Add(-identificationRetryInterval))
	if err != nil {
		s.logger.Warn("Smart scan stage check failed", "host_id", host.ID, "stage", stage, "error", err)
		return true
	}
	return taken
}

// evaluateDeviceIdentification is evaluateHost for a batch limited to the
// device_identification stage. Other gaps do not affect eligibility here.
func (s *scanPlan) evaluateDeviceIdentification(
	ctx context.Context, host *db.Host, excluded db.ExclusionList,
) *ScanStage {
	if reason := skipReason(host, excluded); reason != "" {
		return &ScanStage{Stage: stageSkip, Reason: reason}
	}
	if host.Status != "up" || !s.needsDeviceIdentification(host) || s.identificationTriedRecently(ctx, host) {
		return &ScanStage{Stage: stageSkip, Reason: "device type is known or was probed recently"}
	}
	return s.identificationFor(ctx, host)
}

func confidentRouter(host *db.Host) bool {
	return host.DeviceType != nil && *host.DeviceType == string(devicetype.Router) &&
		host.DeviceTypeConfidence != nil && *host.DeviceTypeConfidence >= deviceTypeLowConfidence
}

// Full identification covers the model check. A completed model check
// cannot answer a later question about the device type.
func (s *SmartScanService) identificationTriedRecently(ctx context.Context, host *db.Host) bool {
	if s.stageTriedRecently(ctx, host, stageDeviceIdentification) {
		return true
	}
	if confidentRouter(host) {
		return s.stageTriedRecently(ctx, host, uniFiModelCheck)
	}
	return s.stageInFlight(ctx, host, uniFiModelCheck)
}

// For a confident router, only the discovery port is needed. Do not
// repeat the full service and title checks used for uncertain types.
func (s *SmartScanService) identificationFor(ctx context.Context, host *db.Host) *ScanStage {
	if confidentRouter(host) {
		return &ScanStage{
			Stage: stageDeviceIdentification, historyKey: uniFiModelCheck, ScanType: scanTypeUDP,
			Ports: fmt.Sprint(ubiquiti.Plugin().UDPPort), Reason: "check for a UniFi gateway model",
			runOptions: &db.ScanRunOptions{Timing: "polite"},
		}
	}
	return s.stageDeviceIdentification(ctx)
}

// stageDeviceIdentification returns a ScanStage that probes the device type
// classifier's ports with service detection and page titles. The ports come
// from the classifier itself, so a new port rule is probed at once; the
// built-in Device identification profile, when present, supplies the scan
// type and tuning and is recorded on the scan.
func (s *SmartScanService) stageDeviceIdentification(ctx context.Context) *ScanStage {
	stage := &ScanStage{
		Stage:    stageDeviceIdentification,
		ScanType: scanTypeSYN,
		Ports:    devicetype.IdentificationPortSpec(),
		Reason:   "device type unknown or uncertain — probing identifying ports",
		runOptions: &db.ScanRunOptions{
			Timing:           db.ScanTimingNormal,
			MaxRatePPS:       db.IdentificationMaxRatePPS,
			ServiceDetection: true,
			Scripts:          []string{"http-title"},
		},
	}
	if s.profileManager == nil {
		return stage
	}
	profile, err := s.profileManager.GetByID(ctx, db.DeviceIdentificationProfileID)
	if err != nil || profile == nil {
		s.logger.Warn("Device identification profile not found; using defaults", "error", err)
		return stage
	}
	// Only the built-in profile: a user profile could hold the same id.
	if !profile.BuiltIn {
		s.logger.Warn("Device identification profile is not built in; using defaults",
			"profile_id", profile.ID)
		return stage
	}
	profileID := profile.ID
	stage.ProfileID = &profileID
	if profile.ScanType != "" {
		stage.ScanType = profile.ScanType
	}
	stage.runOptions = runOptionsFromProfile(profile, parseProfileOptions(profile.Options))
	return stage
}

// stageIdentityEnrichment returns a ScanStage that probes the ports most
// likely to yield a host name. Post-scan enrichment (DNS, banner/TLS, SNMP)
// picks up the signals and fills hosts.hostname / hosts.mdns_name /
// host_snmp_data / certificates on the next pass.
func (s *SmartScanService) stageIdentityEnrichment(ctx context.Context, host *db.Host) *ScanStage {
	ports := portListStr(ctx, s.portListResolver, stageIdentityEnrichment, host, identityEnrichmentPorts)
	return &ScanStage{
		Stage:      stageIdentityEnrichment,
		ScanType:   scanTypeConnect,
		Ports:      ports,
		Reason:     "host has no usable name — probing identity surfaces (mDNS, SNMP, DNS, TLS)",
		runOptions: &db.ScanRunOptions{ProbeIdentitySNMP: true},
	}
}

// hasUsableHostName reports whether the host already has a name worth keeping
// as its display name, using only fields on the Host struct (no DB I/O).
// Truthy sources:
//   - custom_name non-empty (user override)
//   - mdns_name ending in .local
//   - hostname non-empty AND either typed by a user (hostname_source manual)
//     or passing enrichment.DNSNameIsUsable
//
// Cert subjects and PTR records are intentionally NOT consulted: certs need
// forward-resolution to validate, and PTR records live in host_dns_records
// with no guarantee that the latest value was promoted to hosts.hostname.
// SmartScan may therefore over-trigger identity_enrichment in the rare case
// where a usable cert exists but nothing else does — an acceptable cost.
func hasUsableHostName(host *db.Host) bool {
	if hasNonBlank(host.CustomName) {
		return true
	}
	if host.MDNSName != nil {
		name := strings.TrimSpace(*host.MDNSName)
		if strings.HasSuffix(strings.ToLower(name), ".local") {
			return true
		}
	}
	if host.Hostname != nil {
		name := strings.TrimSpace(*host.Hostname)
		manual := host.HostnameSource != nil && *host.HostnameSource == db.HostnameSourceManual
		if name != "" && (manual || enrichment.DNSNameIsUsable(name)) {
			return true
		}
	}
	return false
}

func hasNonBlank(p *string) bool {
	return p != nil && strings.TrimSpace(*p) != ""
}

// stageOSDetection returns a ScanStage configured for OS fingerprinting.
// SYN scan is required because OS detection needs raw socket access (-O flag).
func (s *SmartScanService) stageOSDetection(ctx context.Context, host *db.Host) *ScanStage {
	ports := portListStr(ctx, s.portListResolver, stageOSDetection, host, osDetectionPorts)
	return &ScanStage{
		Stage:       stageOSDetection,
		ScanType:    scanTypeSYN,
		Ports:       ports,
		OSDetection: true,
		Reason:      "no current OS information — running OS fingerprint scan",
	}
}

// stageRefresh returns a ScanStage that scans the common ports again.
func (s *SmartScanService) stageRefresh(ctx context.Context, host *db.Host) *ScanStage {
	return &ScanStage{
		Stage:    stageRefresh,
		ScanType: scanTypeConnect,
		Ports:    portListStr(ctx, s.portListResolver, stageRefresh, host, refreshPorts),
	}
}

// portListStr calls the resolver and returns the result, or fallback on nil
// resolver or empty result.
func portListStr(ctx context.Context, r portListResolverIface, stage string, host *db.Host, fallback string) string {
	if r == nil {
		return fallback
	}
	if s := r.Resolve(ctx, stage, host); s != "" {
		return s
	}
	return fallback
}

// stageWithProfile returns a ScanStage using the best matching profile,
// falling back to a generic 1-1024 connect scan if none is found.
func (s *SmartScanService) stageWithProfile(ctx context.Context, host *db.Host, stage string) *ScanStage {
	fallbackReason := map[string]string{
		stagePortExpansion: "OS known but no ports found — generic port scan",
		stageServiceScan:   "open ports found but no service banners — generic service scan",
	}
	profileReason := map[string]string{
		stagePortExpansion: fmt.Sprintf("OS known (%s) but no ports found — using profile", osFingerprintLabel(host)),
		stageServiceScan:   "open ports found but no service banners — service scan",
	}

	if s.profileManager != nil {
		profile, err := s.profileManager.SelectBestProfile(ctx, host)
		if err == nil && profile != nil {
			profileID := profile.ID
			opts := parseProfileOptions(profile.Options)
			return &ScanStage{
				Stage:       stage,
				ScanType:    profile.ScanType,
				Ports:       profile.Ports,
				OSDetection: profileOSDetection(profile, opts),
				ProfileID:   &profileID,
				Reason:      fmt.Sprintf("%s %q", profileReason[stage], profile.Name),
				runOptions:  detectServices(stage, runOptionsFromProfile(profile, opts)),
			}
		}
	}
	return &ScanStage{
		Stage:      stage,
		ScanType:   scanTypeConnect,
		Ports:      refreshPorts,
		Reason:     fallbackReason[stage],
		runOptions: detectServices(stage, nil),
	}
}

// detectServices turns on service detection for the service scan stage, whose
// purpose it is, whatever the profile says. Other stages keep opts as is.
func detectServices(stage string, opts *db.ScanRunOptions) *db.ScanRunOptions {
	if stage != stageServiceScan {
		return opts
	}
	if opts == nil {
		opts = &db.ScanRunOptions{}
	}
	opts.ServiceDetection = true
	return opts
}

// osFingerprintLabel falls back to the match name when nmap found a
// fingerprint but its classes disagree on the OS family.
func osFingerprintLabel(host *db.Host) string {
	if host.OSFamily != nil && *host.OSFamily != "" {
		return *host.OSFamily
	}
	if host.OSName != nil {
		return *host.OSName
	}
	return ""
}

// QueueSmartScan evaluates a single host and queues the recommended scan.
// Returns the created scan UUID and an error. If the stage is "skip" a nil
// UUID is returned with no error, unless the host may not be scanned at all
// (see skipReason): that is a conflict error carrying the reason.
func (s *SmartScanService) QueueSmartScan(ctx context.Context, hostID uuid.UUID) (uuid.UUID, error) {
	host, err := s.hostRepo.GetHost(ctx, hostID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to load host: %w", err)
	}
	if err := scanning.ValidateTargetFamilies(host.IPAddress.String()); err != nil {
		return uuid.Nil, err
	}

	stage, err := s.EvaluateHost(ctx, host)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to evaluate host: %w", err)
	}
	if stage.Stage == stageSkip {
		switch stage.Reason {
		case reasonHostIgnored, reasonHostExcluded, reasonHostVacated:
			return uuid.Nil, apierrors.NewScanError(apierrors.CodeConflict, stage.Reason)
		}
		return uuid.Nil, nil
	}

	return s.createAndQueueScan(ctx, host, stage, db.ScanSourceAPI)
}

// QueueIdentityEnrichment queues an identity_enrichment scan for a host
// unconditionally — bypassing EvaluateHost's usability check. Used by the
// "Refresh identity now" button in the Identity tab; the user has asked
// explicitly, so the fact that the host may already have a usable name is
// irrelevant. Returns the created scan UUID, or a conflict error when the
// host may not be scanned (see skipReason).
func (s *SmartScanService) QueueIdentityEnrichment(ctx context.Context, hostID uuid.UUID) (uuid.UUID, error) {
	host, err := s.hostRepo.GetHost(ctx, hostID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to load host: %w", err)
	}
	if err := scanning.ValidateTargetFamilies(host.IPAddress.String()); err != nil {
		return uuid.Nil, err
	}
	excluded, err := s.loadExclusions(ctx, []*db.Host{host})
	if err != nil {
		return uuid.Nil, err
	}
	if reason := skipReason(host, excluded); reason != "" {
		return uuid.Nil, apierrors.NewScanError(apierrors.CodeConflict, reason)
	}
	plan, err := s.plan(ctx, []*db.Host{host})
	if err != nil {
		return uuid.Nil, err
	}
	stage := s.stageIdentityEnrichment(ctx, plan.profileHint(host))
	stage.runOptions.ExplicitIdentityRefresh = true
	return s.createAndQueueScan(ctx, host, stage, db.ScanSourceAPI)
}

// ValidateScanHosts checks the full selection before the first job is queued.
func ValidateScanHosts(hosts []*db.Host) error {
	for _, host := range hosts {
		if err := scanning.ValidateTargetFamilies(host.IPAddress.String()); err != nil {
			return err
		}
	}
	return nil
}

func (s *SmartScanService) batchTargets(
	ctx context.Context, filter BatchFilter, result *BatchResult,
) (*scanPlan, []*db.Host, error) {
	if err := scanning.ValidateTargetFamilies(filter.NetworkCIDR); err != nil {
		return nil, nil, err
	}
	hosts, err := s.resolveHosts(ctx, filter, result)
	if err != nil {
		return nil, nil, err
	}
	plan, err := s.plan(ctx, hosts)
	if err != nil {
		return nil, nil, err
	}
	if filter.ScoreThreshold > 0 || filter.MaxStalenessHours > 0 {
		hosts = plan.applyKnowledgeFilter(hosts, filter)
	}
	if filter.OSFamily != "" {
		hosts = plan.filterByOSFamily(hosts, filter.OSFamily)
	}
	if err := ValidateScanHosts(hosts); err != nil {
		return nil, nil, err
	}
	return plan, hosts, nil
}

// QueueBatch queues smart scans for all eligible hosts matching the filter.
func (s *SmartScanService) QueueBatch(ctx context.Context, filter BatchFilter) (*BatchResult, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = DefaultBatchLimit
	}
	limit = min(limit, MaxBatchLimit)

	source := filter.Source
	if source == "" {
		source = db.ScanSourceAPI
	}

	result := &BatchResult{Details: []BatchDetailEntry{}}
	if filter.Selected && len(filter.HostIDs) == 0 {
		return result, nil
	}
	plan, hosts, err := s.batchTargets(ctx, filter, result)
	if err != nil {
		return nil, err
	}
	excluded, err := s.loadExclusions(ctx, hosts)
	if err != nil {
		return nil, err
	}

	for _, host := range hosts {
		if result.Queued >= limit {
			break
		}

		stage, err := plan.evaluateBatchHost(ctx, host, excluded, filter)
		if err != nil {
			s.logger.Warn("Failed to evaluate host for batch smart scan",
				"host_id", host.ID, "error", err)
			result.Skipped++
			result.Failed++
			continue
		}
		if stage.Stage == stageSkip {
			result.addSkip(host, stage)
			continue
		}
		if filter.Stage != "" && stage.Stage != filter.Stage {
			result.Skipped++
			continue
		}

		entry, queued := s.queueBatchHost(ctx, host, stage, source)
		switch {
		case queued:
			result.Queued++
		case entry.Reason == reasonStageInFlight:
			result.Skipped++
			result.InFlight++
		default:
			result.Skipped++
			result.Failed++
		}
		result.Details = append(result.Details, entry)
	}

	return result, nil
}

const (
	reasonScheduledSkip = "host is excluded from scheduled scans"
	reasonSlowSkip      = "this batch excludes slow targets"
)

// addSkip counts host as skipped for stage.Reason. The details name the hosts
// an exclusion covers and those whose address another host holds.
func (r *BatchResult) addSkip(host *db.Host, stage *ScanStage) {
	r.Skipped++
	switch {
	case isBatchExclusion(stage.Reason):
		r.Excluded++
	case stage.Reason == reasonHostVacated:
		r.Vacated++
	case stage.Reason == reasonHostNotUp || stage.Reason == reasonHostIgnored:
		r.Unavailable++
		return
	default:
		return
	}
	r.Details = append(r.Details, BatchDetailEntry{
		HostID: host.ID.String(), Stage: stage.Stage, Reason: stage.Reason,
	})
}

// addScopeSkips counts the hosts a batch over a scope skips. Only the vacated
// ones are named in the details.
func (r *BatchResult) addScopeSkips(skips []db.BatchSkip) {
	r.Skipped += len(skips)
	for _, skip := range skips {
		if !skip.Vacated {
			r.Excluded++
			continue
		}
		r.Vacated++
		r.Details = append(r.Details, BatchDetailEntry{
			HostID: skip.HostID.String(), Stage: stageSkip, Reason: reasonHostVacated,
		})
	}
}

func isBatchExclusion(reason string) bool {
	return reason == reasonHostExcluded || reason == reasonScheduledSkip || reason == reasonSlowSkip
}

// evaluateBatchHost evaluates host for a batch. A batch limited to the
// device_identification stage asks for that stage directly, so hosts with
// earlier gaps are reached too. A vacated host is skipped as such even when an
// exclusion covers it too, as in BatchSkips.
func (s *scanPlan) evaluateBatchHost(
	ctx context.Context, host *db.Host, excluded db.ExclusionList, filter BatchFilter,
) (*ScanStage, error) {
	if host.IPVacated {
		return &ScanStage{Stage: stageSkip, Reason: reasonHostVacated}, nil
	}
	if filter.Source == db.ScanSourceScheduled && host.ExcludeScheduledScans {
		return &ScanStage{Stage: stageSkip, Reason: reasonScheduledSkip}, nil
	}
	if filter.ExcludeSlow && host.SlowScan {
		return &ScanStage{Stage: stageSkip, Reason: reasonSlowSkip}, nil
	}
	// The user picked these hosts, so no query has left out the ones that are
	// not up. Every stage skips them, "the next step" included.
	if filter.Selected && host.Status != db.HostStatusUp {
		reason := skipReason(host, excluded)
		if reason == "" {
			reason = reasonHostNotUp
		}
		return &ScanStage{Stage: stageSkip, Reason: reason}, nil
	}
	if filter.Selected && filter.Stage != "" {
		return s.evaluateSelectedStage(ctx, s.profileHint(host), excluded, filter.Stage), nil
	}
	if filter.Stage == stageDeviceIdentification {
		return s.evaluateDeviceIdentification(ctx, host, excluded), nil
	}
	if filter.Stage == stageFullTCP {
		return s.evaluateFullTCP(ctx, host, excluded), nil
	}
	stage, err := s.evaluateHost(ctx, host, excluded)
	if err != nil || !filter.FillGaps {
		return stage, err
	}
	return s.limitRefresh(ctx, host, stage), nil
}

// limitRefresh skips a refresh tried recently. The default schedule takes an
// unidentified host on every run, whatever its score.
func (s *SmartScanService) limitRefresh(ctx context.Context, host *db.Host, stage *ScanStage) *ScanStage {
	if stage.Stage == stageRefresh && s.stageTriedRecently(ctx, host, stageRefresh) {
		return &ScanStage{Stage: stageSkip, Reason: "host was refreshed recently"}
	}
	return stage
}

// reasonStageInFlight explains why a batch skipped a host: a scan of the
// same stage is already pending or running for it.
const reasonStageInFlight = "a scan of this stage is already pending or running for this host"

// queueBatchHost queues stage for host as part of a batch, unless a scan of
// that host and stage is already in flight from any source: batches and
// smart-scan schedules overlap with each other and with auto-progression, and
// a second scan would only repeat the first (#1292). It returns the batch
// detail for the host and whether a scan was queued. The per-host lock shared
// with autoQueueStage makes the check and the insert atomic in this process.
func (s *SmartScanService) queueBatchHost(
	ctx context.Context, host *db.Host, stage *ScanStage, source string,
) (BatchDetailEntry, bool) {
	entry := BatchDetailEntry{HostID: host.ID.String(), Stage: stage.Stage}
	ip := host.IPAddress.String()

	mu, _ := s.autoQueueLocks.LoadOrStore(ip, &sync.Mutex{})
	lock := mu.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()

	if s.inFlightFn != nil {
		inFlight, err := s.scanInFlight(ctx, ip, stage.Stage)
		if err != nil {
			// Skipping one scan is cheaper than queuing a duplicate.
			s.logger.Warn("Batch smart scan skipped: in-flight check failed",
				"host_id", host.ID, "stage", stage.Stage, "error", err)
			entry.Reason = err.Error()
			return entry, false
		}
		if inFlight {
			entry.Reason = reasonStageInFlight
			return entry, false
		}
	}

	scanID, err := s.createAndQueueScan(ctx, host, stage, source)
	if err != nil {
		s.logger.Warn("Failed to queue smart scan for host", "host_id", host.ID, "error", err)
		entry.Reason = err.Error()
		return entry, false
	}
	entry.ScanID = scanID.String()
	return entry, true
}

// ReEvaluateHosts is the PostScanHook callback. It recalculates knowledge
// scores and device types for the given hosts and evaluates their next scan
// stage. With auto-progression enabled it queues that stage for hosts still
// below the knowledge threshold (see autoQueueStage).
func (s *SmartScanService) ReEvaluateHosts(_ *db.DB, hostIDs []uuid.UUID) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	hosts := make([]*db.Host, 0, len(hostIDs))
	for _, id := range hostIDs {
		if err := s.hostRepo.RecalculateKnowledgeScore(ctx, id); err != nil {
			s.logger.Warn("Post-scan knowledge score update failed", "host_id", id, "error", err)
		}
		if err := s.hostRepo.RefreshDeviceType(ctx, id); err != nil {
			s.logger.Warn("Post-scan device type classification failed", "host_id", id, "error", err)
		}
		if host, err := s.hostRepo.GetHost(ctx, id); err == nil {
			hosts = append(hosts, host)
		}
	}

	excluded, err := s.loadExclusions(ctx, hosts)
	if err != nil {
		s.logger.Warn("Post-scan stage evaluation skipped", "error", err)
		return
	}
	plan, err := s.plan(ctx, hosts)
	if err != nil {
		s.logger.Warn("Post-scan stage evaluation skipped", "error", err)
		return
	}
	for _, host := range hosts {
		id := host.ID
		stage, err := plan.evaluateHost(ctx, host, excluded)
		if err != nil {
			continue
		}
		s.logger.Debug("Post-scan stage evaluation", "host_id", id, "stage", stage.Stage, "reason", stage.Reason)

		if !s.autoProgressEnabled {
			continue
		}
		if stage.Stage != stageSkip && host.KnowledgeScore < s.autoProgressThreshold {
			if s.autoQueueStage(ctx, host, stage) || s.stageInFlight(ctx, host, stage.Stage) {
				continue
			}
		}
		s.maybeAutoQueueFullTCP(ctx, host, excluded)
	}
}

// autoQueueStage queues stage for host as an auto-progression scan unless the
// loop guard is hit or the same stage needs no new run for this host: one is
// pending or running, or one already ran within the window, whoever queued it. A
// stage that ran and left the gap open (an identity scan that found no name,
// an OS scan that got no fingerprint) would only find the same next time, and
// its own completion triggers this evaluation again, so without the check a
// host was queued the same stage up to the loop-guard limit in a row (#1278).
//
// The per-host lock makes the check and the insert atomic against other
// post-scan hooks in this process, which is the only place auto scans are
// queued from.
func (s *SmartScanService) autoQueueStage(ctx context.Context, host *db.Host, stage *ScanStage) bool {
	return s.autoQueueStageWithWindow(ctx, host, stage, s.effectiveAutoWindow())
}

func (s *SmartScanService) autoQueueStageWithWindow(
	ctx context.Context, host *db.Host, stage *ScanStage, window time.Duration,
) bool {
	id := host.ID
	ip := host.IPAddress.String()

	mu, _ := s.autoQueueLocks.LoadOrStore(ip, &sync.Mutex{})
	lock := mu.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()

	if s.autoProgressMaxPerWin > 0 && s.exceedsAutoQueueLimit(ctx, ip) {
		s.logger.Debug("Auto-progression skipped: loop guard triggered",
			"host_id", id, "max_per_window", s.autoProgressMaxPerWin)
		return false
	}
	key := cmp.Or(stage.historyKey, stage.Stage)
	if s.stageInFlight(ctx, host, stage.Stage) || s.stageTakenWithin(ctx, ip, key, window) {
		s.logger.Debug("Auto-progression skipped: stage already queued or tried",
			"host_id", id, "stage", stage.Stage)
		return false
	}
	if _, err := s.createAndQueueScan(ctx, host, stage, db.ScanSourceAuto); err != nil {
		s.logger.Warn("Auto-progression queue failed", "host_id", id, "error", err)
		return false
	}
	s.logger.Info("Auto-progression queued next scan stage",
		"host_id", id, "stage", stage.Stage, "score", host.KnowledgeScore)
	return true
}

func (s *SmartScanService) effectiveAutoWindow() time.Duration {
	if s.autoProgressWindow > 0 {
		return s.autoProgressWindow
	}
	return time.Duration(AutoProgressDefaultWindowHours) * time.Hour
}

// stageTakenWithin reports whether a smart scan of stage for hostIP is pending
// or running, or ran within window. On a query error it reports true: skipping
// one follow-up scan is cheaper than queuing duplicates.
func (s *SmartScanService) stageTakenWithin(
	ctx context.Context, hostIP, stage string, window time.Duration,
) bool {
	if s.stageTakenFn == nil {
		return false
	}
	taken, err := s.stageTakenFn(ctx, smartScanName(hostIP, stage), time.Now().Add(-window))
	if err != nil {
		s.logger.Warn("Auto-progression skipped: stage check failed", "host", hostIP, "stage", stage, "error", err)
		return true
	}
	return taken
}

// exceedsAutoQueueLimit returns true when the host has already been auto-queued
// autoProgressMaxPerWin times within the rolling autoProgressWindow. This
// prevents runaway re-queuing when a host is stuck below the threshold.
// hostIP is the dotted-decimal IP address stored in execution_details.scan_targets.
func (s *SmartScanService) exceedsAutoQueueLimit(ctx context.Context, hostIP string) bool {
	if s.smartRepo == nil {
		return false
	}
	windowStart := time.Now().Add(-s.effectiveAutoWindow())
	count, err := s.smartRepo.AutoQueuedScanCount(ctx, hostIP, windowStart)
	if err != nil {
		// On query error, allow the queue to proceed (fail open).
		return false
	}
	return count >= s.autoProgressMaxPerWin
}

// ── internal helpers ──────────────────────────────────────────────────────────

// reasonHostExcluded explains why an excluded host gets no smart scan.
const reasonHostExcluded = "host address is covered by a network exclusion"

// reasonHostIgnored explains why a gone or ignored host gets no smart scan.
const reasonHostIgnored = "host is gone or excluded from scanning"

// reasonHostVacated explains why a host whose last known address another host
// holds gets no smart scan.
const reasonHostVacated = "host address has been taken over by another host"

// skipReason returns why host must never be scanned, or "" when it may be:
// another host holds its address, it is gone, marked to be ignored, or its
// address is in excluded.
func skipReason(host *db.Host, excluded db.ExclusionList) string {
	switch {
	case host.IPVacated:
		return reasonHostVacated
	case host.Status == hostStatusGone || host.IgnoreScanning:
		return reasonHostIgnored
	case excluded.Contains(host.IPAddress.IP):
		return reasonHostExcluded
	default:
		return ""
	}
}

// loadExclusions returns the network exclusions that apply to hosts, with
// the same time bound as the other per-host queries.
func (s *SmartScanService) loadExclusions(ctx context.Context, hosts []*db.Host) (db.ExclusionList, error) {
	if s.exclusionsFn == nil || len(hosts) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, hostHasServicesQueryTimeout)
	defer cancel()

	targets := make([]string, len(hosts))
	for i, host := range hosts {
		targets[i] = host.IPAddress.String()
	}
	excluded, err := s.exclusionsFn(ctx, targets)
	if err != nil {
		return nil, fmt.Errorf("failed to load exclusions: %w", err)
	}
	return excluded, nil
}

func (s *SmartScanService) loadKnowledge(
	ctx context.Context, hosts []*db.Host,
) (map[uuid.UUID]db.ScanKnowledge, error) {
	ids := make([]uuid.UUID, len(hosts))
	for i, host := range hosts {
		ids[i] = host.ID
	}
	return s.smartRepo.Knowledge(ctx, ids)
}

func (s *SmartScanService) plan(ctx context.Context, hosts []*db.Host) (*scanPlan, error) {
	plan := &scanPlan{SmartScanService: s}
	if len(hosts) == 0 {
		return plan, nil
	}
	knowledge, err := s.knowledgeFn(ctx, hosts)
	if err != nil {
		return nil, fmt.Errorf("read smart scan evidence: %w", err)
	}
	plan.knowledge = knowledge
	return plan, nil
}

// profileHint prefers the current answer. Only a profile or port choice
// may fall back to what the host page still shows.
func (s *scanPlan) profileHint(host *db.Host) *db.Host {
	k := s.knowledge[host.ID]
	if !k.HasOS() {
		return host
	}
	hint := *host
	hint.OSFamily, hint.OSName, hint.OSConfidence = k.Family, k.Name, k.Accuracy
	return &hint
}

// resolveHosts returns the list of active hosts for a batch operation.
// When filter.HostIDs is non-empty only those hosts are returned; otherwise
// all up hosts are returned, capped at maxBatchHostsQuery.
// The plan applies the score, staleness and OS filters after reading evidence.
func (s *SmartScanService) resolveHosts(
	ctx context.Context, filter BatchFilter, result *BatchResult,
) ([]*db.Host, error) {
	if len(filter.HostIDs) > 0 {
		hosts := make([]*db.Host, 0, len(filter.HostIDs))
		for _, id := range filter.HostIDs {
			h, err := s.hostRepo.GetHost(ctx, id)
			if err != nil {
				s.logger.Warn("Could not load host for batch", "host_id", id, "error", err)
				result.Skipped++
				result.Failed++
				continue
			}
			hosts = append(hosts, h)
		}
		return hosts, nil
	}

	// Decide which hosts are skipped in one read and leave exactly those out of
	// the list, rather than testing the same flags again: a flag that changes in
	// between would count its host twice or not at all.
	skips, err := s.hostRepo.BatchSkips(ctx, db.HostFilters{
		Status:        db.HostStatusUp,
		Network:       filter.NetworkCIDR,
		OSFamily:      filter.OSFamily,
		ScheduledScan: filter.Source == db.ScanSourceScheduled,
		FillGaps:      filter.FillGaps,
		ExcludeSlow:   filter.ExcludeSlow,
	}, filter.ScoreThreshold, batchCutoff(filter))
	if err != nil {
		return nil, err
	}
	result.addScopeSkips(skips)

	// Fetch only up hosts to avoid wasting the query budget on gone/ignored entries.
	scope := db.HostFilters{Status: db.HostStatusUp, Network: filter.NetworkCIDR}
	for _, skip := range skips {
		scope.ExcludeIDs = append(scope.ExcludeIDs, skip.HostID)
	}
	hosts, _, err := s.hostRepo.ListHosts(ctx, &scope, 0, maxBatchHostsQuery)
	if err != nil {
		return nil, err
	}

	return hosts, nil
}

// filterByOSFamily retains only hosts whose OS family matches the given value.
// Both sides go through osfamily.Equal, so a filter saved before families
// were normalized ("FreeBSD", "Mac OS X", "linux") still matches.
func (s *scanPlan) filterByOSFamily(hosts []*db.Host, family string) []*db.Host {
	out := make([]*db.Host, 0, len(hosts))
	for _, h := range hosts {
		if current := s.knowledge[h.ID].Family; current != nil && *current != "" && osfamily.Equal(*current, family) {
			out = append(out, h)
		}
	}
	return out
}

func batchCutoff(filter BatchFilter) *time.Time {
	if filter.MaxStalenessHours <= 0 {
		return nil
	}
	cutoff := time.Now().Add(-time.Duration(filter.MaxStalenessHours) * time.Hour)
	return &cutoff
}

// A stale host or a score below threshold qualifies. The default schedule also
// takes hosts with a high score that lack a current OS or a certain device type.
func (s *scanPlan) applyKnowledgeFilter(hosts []*db.Host, filter BatchFilter) []*db.Host {
	cutoff := batchCutoff(filter)
	out := make([]*db.Host, 0, len(hosts))
	for _, h := range hosts {
		scoreMatch := filter.ScoreThreshold > 0 && h.KnowledgeScore < filter.ScoreThreshold
		staleMatch := cutoff != nil && h.LastSeen.Before(*cutoff)
		k := s.knowledge[h.ID]
		if scoreMatch || staleMatch || (filter.FillGaps && (k.OSDue && !k.OSTaken || s.needsDeviceIdentification(h))) {
			out = append(out, h)
		}
	}
	return out
}

// failUnqueued marks the scan failed if it never got queued or started. It
// uses its own context: the caller's may be what just failed.
func (s *SmartScanService) failUnqueued(id uuid.UUID) {
	if s.failUnqueuedFn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), failUnqueuedTimeout)
	defer cancel()
	if err := s.failUnqueuedFn(ctx, id); err != nil {
		s.logger.Warn("Failed to mark unqueued smart scan failed", "scan_id", id, "error", err)
	}
}

// smartScanName is the name of a smart scan of stage for the host at ip. It
// is also how auto-progression finds earlier scans of the same host and stage.
func smartScanName(ip, stage string) string {
	return fmt.Sprintf("Smart Scan: %s [%s]", ip, stage)
}

// createAndQueueScan builds a scan record from the stage recommendation and
// submits it to the queue. source is one of db.ScanSourceAPI / ScanSourceAuto /
// ScanSourceScheduled and is stored on the scan_jobs row for audit purposes.
func (s *SmartScanService) createAndQueueScan(
	ctx context.Context, host *db.Host, stage *ScanStage, source string,
) (uuid.UUID, error) {
	ip := host.IPAddress.String()
	if err := scanning.ValidateTargetFamilies(ip); err != nil {
		return uuid.Nil, err
	}
	scanName := smartScanName(ip, cmp.Or(stage.historyKey, stage.Stage))
	src := source

	input := db.CreateScanInput{
		Name:          scanName,
		Targets:       []string{ip},
		TargetHostIDs: map[string]uuid.UUID{ip: host.ID},
		ScanType:      stage.ScanType,
		// Stored profiles and settings may hold empty entries; record what runs.
		Ports:       scanning.CompactPortList(stage.Ports),
		OSDetection: stage.OSDetection,
		ProfileID:   stage.ProfileID,
		RunOptions:  stage.runOptions,
		Source:      &src,
	}

	scan, err := s.scanRepo.CreateScan(ctx, input)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to create smart scan record: %w", err)
	}

	// With a dispatcher the scan waits as pending until a worker is free;
	// a full queue is not an error.
	if s.dispatcher != nil {
		if _, err := s.dispatcher.Enqueue(ctx, scan.ID); err != nil {
			s.failUnqueued(scan.ID)
			return uuid.Nil, fmt.Errorf("failed to queue smart scan: %w", err)
		}
		return scan.ID, nil
	}

	if err := s.scanRepo.StartScan(ctx, scan.ID); err != nil {
		s.failUnqueued(scan.ID)
		return uuid.Nil, fmt.Errorf("failed to start smart scan: %w", err)
	}

	scanID := scan.ID
	if scan.RunOptions == nil {
		scan.RunOptions = stage.runOptions
	}
	scanConfig := scanning.ConfigFromScan(scan, stage.ScanType)
	scanConfig.OSDetection = stage.OSDetection

	repo := s.scanRepo
	logger := s.logger
	database := s.database
	go func() {
		bgCtx := context.Background()
		if _, execErr := scanning.RunScanWithContext(bgCtx, scanConfig, database); execErr != nil {
			logger.Error("Async smart scan failed", "scan_id", scanID, "error", execErr)
			_ = repo.StopScan(bgCtx, scanID, execErr.Error())
		} else {
			_ = repo.CompleteScan(bgCtx, scanID)
		}
	}()

	return scan.ID, nil
}
