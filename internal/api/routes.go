// Package api - HTTP route configuration for the Scanorama API server.
package api

import (
	"strings"

	"github.com/gorilla/mux"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/enrichment"
	"github.com/anstrom/scanorama/internal/enrichment/dnszone"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/frontend"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/scheduler"
	"github.com/anstrom/scanorama/internal/services"
)

// uuidID is the {id} path variable of a collection that also has fixed
// paths, such as /networks/stats or /scans/export. Matching only UUIDs keeps
// a fixed path out of the {id} routes, so DELETE /networks/stats is 405, not
// a 400 "invalid id: stats". A malformed ID in these collections is 404.
const uuidID = "{id:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}}"

// uuidOtherID is the second host ID in a pair route, constrained like uuidID.
const uuidOtherID = "{otherId:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}}"

// routeLabel returns a route template without its variables' patterns,
// "/networks/{id}" for "/networks/{id:[0-9a-fA-F]{8}-...}", to label metrics
// with.
func routeLabel(tmpl string) string {
	var b strings.Builder
	depth := 0
	for _, c := range tmpl {
		switch {
		case c == '{':
			if depth == 0 {
				b.WriteRune(c)
			}
			depth++
		case c == '}':
			depth--
			switch depth {
			case 0: // a variable without a pattern ends
				b.WriteRune(c)
			case 1: // a variable's pattern ends
				b.WriteRune(c)
				depth = 0
			}
		case c == ':' && depth == 1:
			depth = 2 // a pattern starts: skip it, and the braces in it
		case depth <= 1:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// webhookPublisher returns the webhook service as an interface value, or a
// true nil when event delivery is off (see scanEnqueuer).
func (s *Server) webhookPublisher() apihandlers.WebhookPublisher {
	if s.webhooks == nil {
		return nil
	}
	return s.webhooks
}

// scanEnqueuer returns the scan dispatcher as an interface value, or a true
// nil when there is none (a nil *ScanDispatcher in an interface is non-nil).
func (s *Server) scanEnqueuer() services.ScanEnqueuer {
	if s.scanDispatcher == nil {
		return nil
	}
	return s.scanDispatcher
}

// setupRoutes registers all HTTP routes on the server's router.
func (s *Server) setupRoutes() {
	api := s.apiRouter()

	s.setupSystemRoutes(api)

	d := s.deps
	scanHandler := s.newScanHandler()
	localRules := s.localRules(s.ruleEvidence(), evidencerules.OpenStore)
	hostHandler := s.newHostHandler(localRules)
	s.hostHandler = hostHandler
	discoveryHandler := apihandlers.NewDiscoveryHandler(d.discoveryRepo, s.logger, s.metrics).
		WithEngine(s.discoveryEngine).
		WithHostNames(d.hostNames)
	profileHandler := apihandlers.NewProfileHandler(
		services.NewProfileService(d.profileRepo, s.logger), s.logger, s.metrics)
	networkHandler := apihandlers.NewNetworkHandler(d.networkSvc, s.logger, s.metrics).
		WithDiscovery(d.discoveryRepo, s.discoveryEngine).
		WithDiscoveryRuns(discoveryHandler.Runs()).
		WithHostService(d.hostSvc).
		WithScanService(d.scanSvc)
	groupHandler := apihandlers.NewGroupHandler(
		services.NewGroupService(db.NewGroupRepository(s.database), s.logger), s.logger, s.metrics).
		WithHostNames(d.hostNames)
	certHandler := apihandlers.NewCertificateHandler(d.bannerRepo, s.logger, s.metrics).
		WithHostNames(d.hostNames)
	profileManager := profiles.NewManager(s.database)
	smartScanSvc := s.newSmartScanService(profileManager)
	s.wireRouterARPEnrichment()

	s.setupScheduler(profileManager, smartScanSvc)
	scheduleHandler := apihandlers.NewScheduleHandler(s.scheduleService(), s.logger, s.metrics)
	handlerManager := apihandlers.New(s.logger, s.metrics).
		WithRingBuffer(s.ringBuffer)
	webhookSvc := services.NewWebhookService(db.NewWebhookRepository(s.database), s.logger)
	if s.database != nil {
		// Without a database there are no subscribers to deliver events to.
		s.webhooks = webhookSvc
	}
	s.setupLiveRoutes(api, handlerManager)
	if s.scanQueue != nil {
		handlerManager.SetScanQueue(s.scanQueue)
		discoveryHandler = discoveryHandler.WithScanQueue(s.scanQueue)
		networkHandler = networkHandler.WithScanQueue(s.scanQueue)
	}

	searchHandler := apihandlers.NewSearchHandler(
		services.NewSearchService(d.hostRepo, d.scanRepo, d.profileRepo, d.networkSvc, d.ranking),
		s.logger,
		s.metrics,
	)

	s.setupSmartScanRoutes(api, smartScanSvc, networkHandler)
	s.setupScanRoutes(api, scanHandler.WithHostNames(d.hostNames))
	s.setupHostRoutes(api, hostHandler.WithSmartScanQueuer(smartScanSvc), localRules)
	s.setupIdentityRoutes(api)
	s.setupTagRoutes(api, hostHandler)
	s.setupGroupRoutes(api, groupHandler)
	s.setupDiscoveryRoutes(api, discoveryHandler)
	s.setupProfileRoutes(api, profileHandler)
	s.setupScheduleRoutes(api, scheduleHandler)
	s.setupNetworkRoutes(api, networkHandler)
	s.setupPortRoutes(api)
	s.setupCertificateRoutes(api, certHandler)
	s.setupServiceRoutes(api)
	api.HandleFunc("/search", s.inventory(searchHandler.Search)).Methods("GET")

	api.HandleFunc("/admin/logs", handlerManager.GetLogs).Methods("GET")
	api.HandleFunc("/admin/status", s.adminStatusHandler).Methods("GET")
	api.HandleFunc("/admin/workers", handlerManager.GetWorkerStatus).Methods("GET")

	s.setupStatsSettingsRoutes(api)
	s.setupAdminSNMPRoutes(api)
	s.setupWebhookAlertRoutes(api, webhookSvc)
	s.setupDocRoutes()
	// The web UI answers what no route claimed. mux calls NotFoundHandler only
	// when no route matched and no method mismatched, so every API status code
	// (404 for an unknown path, 405 for a known one) is unchanged. It also skips the
	// router's middleware: the UI is public static content, so auth and rate
	// limiting do not apply, and route-less request logging would label metrics
	// by raw path. Security headers are applied explicitly.
	s.router.NotFoundHandler = middleware.SecurityHeaders()(frontend.Handler())
}

// newSmartScanService constructs SmartScanService and wires its post-scan and
// post-discovery hooks.
func (s *Server) newSmartScanService(profileManager *profiles.Manager) *services.SmartScanService {
	svc := services.NewSmartScanService(s.database, profileManager, s.scanEnqueuer(), s.logger).
		WithAutoProgression(
			services.AutoProgressDefaultMaxPerWindow,
			services.AutoProgressDefaultWindowHours,
		).
		WithPortListResolver(services.NewPortListResolver(s.database, s.logger))
	scanning.SetPostScanHook(svc.ReEvaluateHosts)
	discovery.SetPostDiscoveryHook(svc.OnHostsDiscovered)
	return svc
}

// wireRouterARPEnrichment reads the gateway's ARP table after each discovery
// sweep of a network that has one, so hosts on routed subnets get MACs and
// vendors. Scheduled discoveries run through the same engine and hook.
func (s *Server) wireRouterARPEnrichment() {
	if hook := s.routerARPSweepHook(); hook != nil {
		discovery.SetSweepHook(hook)
	}
}

// routerARPSweepHook returns the discovery sweep hook that runs router ARP
// enrichment, or nil without a database.
func (s *Server) routerARPSweepHook() func(cidr string) {
	if s.database == nil {
		return nil
	}
	return enrichment.NewRouterARPEnricher(s.database, s.logger).OnSweep
}

// newScanHandler builds the scan handler with the queue that runs scans
// here and the service that imports scans run elsewhere.
func (s *Server) newScanHandler() *apihandlers.ScanHandler {
	h := apihandlers.NewScanHandler(s.deps.scanSvc, s.logger, s.metrics)
	h.SetScanDispatcher(s.scanEnqueuer())
	h.SetScanImporter(s.deps.scanSvc)
	return h
}

// newHostHandler builds the host handler with its optional enrichment
// repositories and the background device type reclassifier.
func (s *Server) newHostHandler(localRules ruleAccessor) *apihandlers.HostHandler {
	s.identities = s.hostIdentityService(localRules)
	s.prepareInventory = func() *db.InventoryRead { return s.identityRepository().PrepareInventory(nil) }
	h := apihandlers.NewHostHandler(s.deps.hostSvc, s.logger, s.metrics).
		WithHostIdentities(s.identities).
		WithDeviceEditor(s.deps.hostRepo).
		WithBannerRepository(s.deps.bannerRepo).
		WithIdentityRanking(s.deps.ranking).
		WithHostNames(s.deps.hostNames).
		WithSNMPRepository(db.NewSNMPRepository(s.database)).
		WithDNSRepository(db.NewDNSRepository(s.database)).
		WithDNSZoneRepository(db.NewDNSZoneRepository(s.database))
	if s.reclassifier != nil {
		h = h.WithDeviceTypeReclassifier(s.reclassifier)
	}
	return h
}

// setupLiveRoutes registers the WebSocket endpoints and publishes activity to
// them: job lifecycle events from the scan queue and host status changes from
// the database (listened to from Start). GET /activity serves the recent
// history. Scheduled discoveries, which the engine
// runs outside the queue, report through the engine. The same events go to
// webhook subscribers.
func (s *Server) setupLiveRoutes(api *mux.Router, hm *apihandlers.HandlerManager) {
	api.HandleFunc("/ws", hm.GeneralWebSocket).Methods("GET")
	api.HandleFunc("/ws/scans", hm.ScanWebSocket).Methods("GET")
	api.HandleFunc("/ws/logs", hm.LogsWebSocket).Methods("GET")

	s.websocket = hm.WebSocket()
	s.activity = apihandlers.NewActivityPublisher(s.websocket, s.logger).WithWebhooks(s.webhookPublisher())
	if s.discoveryEngine != nil && s.database != nil {
		// Scheduled discoveries run on the engine, outside the scan queue.
		s.activity.WithDiscoveries(s.deps.discoveryRepo)
		s.discoveryEngine.SetJobObserver(s.activity)
	}
	if s.scanQueue != nil {
		s.scanQueue.SetObserver(s.activity)
	}
	if s.scanDispatcher != nil {
		s.scanDispatcher.WithWaitObserver(s.activity)
		hm.SetWaitingJobs(s.scanDispatcher)
	}
	api.HandleFunc("/activity",
		apihandlers.NewActivityHandler(db.NewActivityRepository(s.database), s.logger).ListActivity).Methods("GET")
}

// setupSystemRoutes registers health, status, and metrics endpoints.
func (s *Server) setupSystemRoutes(api *mux.Router) {
	api.HandleFunc("/liveness", s.livenessHandler).Methods("GET")
	api.HandleFunc("/health", s.healthHandler).Methods("GET")
	api.HandleFunc("/status", s.statusHandler).Methods("GET")
	api.HandleFunc("/version", s.versionHandler).Methods("GET")
	api.HandleFunc("/metrics", s.metricsHandler).Methods("GET")

	sessions := apihandlers.NewAuthSessionHandler(s.authenticator, s.logger)
	api.HandleFunc("/auth/session", sessions.GetSession).Methods("GET")
	api.HandleFunc("/auth/session", sessions.CreateSession).Methods("POST")
	api.HandleFunc("/auth/session", sessions.DeleteSession).Methods("DELETE")
	admin := apihandlers.NewAuthSessionsHandler(s.authenticator, s.logger)
	api.HandleFunc("/auth/sessions", admin.ListSessions).Methods("GET")
	api.HandleFunc("/auth/sessions", admin.RevokeUserSessions).Methods("DELETE")
	api.HandleFunc("/auth/sessions/{id}", admin.RevokeSession).Methods("DELETE")
	// The OIDC routes always exist; without api.oidc they answer 404.
	var flow apihandlers.OIDCFlow
	if s.oidc != nil {
		flow = s.oidc
		sessions.WithOIDC(s.config.API.OIDC.Label())
	}
	s.oidcHandler = apihandlers.NewOIDCHandler(flow, s.authenticator, s.logger)
	api.HandleFunc("/auth/oidc/login", s.oidcHandler.Login).Methods("GET")
	api.HandleFunc("/auth/oidc/callback", s.oidcHandler.Callback).Methods("GET")
	s.router.Handle("/metrics", promhttp.HandlerFor(s.prom.GetRegistry(), promhttp.HandlerOpts{})).Methods("GET")
}

// setupSmartScanRoutes registers Smart Scan evaluation and trigger endpoints.
func (s *Server) setupSmartScanRoutes(
	api *mux.Router, smartScanSvc *services.SmartScanService, networkHandler *apihandlers.NetworkHandler,
) {
	s.refresh = services.NewRefreshService(s.database, smartScanSvc, networkHandler.DiscoverForRefresh)
	refresh := apihandlers.NewRefreshHandler(s.refresh, s.logger)
	api.HandleFunc("/refresh", refresh.Start).Methods("POST")
	api.HandleFunc("/refresh", refresh.Status).Methods("GET")
	api.HandleFunc("/refresh", refresh.Stop).Methods("DELETE")

	s.smartRuns = services.NewSmartRunService(s.database, smartScanSvc, s.deps.scanSvc.StopScan)
	run := apihandlers.NewSmartRunHandler(s.smartRuns, s.logger)
	api.HandleFunc("/smart-scan/hosts/{id}/run", run.Start).Methods("POST")
	api.HandleFunc("/smart-scan/hosts/{id}/run", run.Latest).Methods("GET")
	api.HandleFunc("/smart-scan/hosts/{id}/run", run.Stop).Methods("DELETE")

	h := apihandlers.NewSmartScanHandler(smartScanSvc, s.logger)
	api.HandleFunc("/smart-scan/suggestions", s.inventory(h.GetSuggestions)).Methods("GET")
	api.HandleFunc("/smart-scan/profile-recommendations", s.inventory(h.GetProfileRecommendations)).Methods("GET")
	api.HandleFunc("/smart-scan/hosts/{id}/stage", s.inventory(h.EvaluateHost)).Methods("GET")
	api.HandleFunc("/smart-scan/hosts/{id}/trigger", s.deferredInventory(h.TriggerHost)).Methods("POST")
	api.HandleFunc("/smart-scan/hosts/{id}/refresh-identity", s.deferredInventory(h.RefreshIdentity)).Methods("POST")
	api.HandleFunc("/smart-scan/trigger-batch", s.deferredInventory(h.TriggerBatch)).Methods("POST")
}

// setupScanRoutes registers scan CRUD and action endpoints.
func (s *Server) setupScanRoutes(api *mux.Router, h *apihandlers.ScanHandler) {
	// Fixed-path routes must be registered before /scans/{id} to avoid mux ambiguity.
	api.HandleFunc("/scans/diff", s.inventory(h.GetScanDiff)).Methods("GET")
	api.HandleFunc("/scans/activity", h.GetScanActivity).Methods("GET")
	api.HandleFunc("/scans/export", s.inventoryExport(h.ExportScans)).Methods("GET")
	api.HandleFunc("/scans/import", h.ImportScan).Methods("POST")
	api.HandleFunc("/scans/import/snapshot", h.GetScanImportSnapshot).Methods("GET")
	api.HandleFunc("/scans", s.deferredInventory(h.ListScans)).Methods("GET")
	api.HandleFunc("/scans", h.CreateScan).Methods("POST")
	api.HandleFunc("/scans/"+uuidID, h.GetScan).Methods("GET")
	api.HandleFunc("/scans/"+uuidID, h.UpdateScan).Methods("PUT")
	api.HandleFunc("/scans/"+uuidID, h.DeleteScan).Methods("DELETE")
	api.HandleFunc("/scans/"+uuidID+"/results", s.inventory(h.GetScanResults)).Methods("GET")
	api.HandleFunc("/scans/"+uuidID+"/start", h.StartScan).Methods("POST")
	api.HandleFunc("/scans/"+uuidID+"/stop", h.StopScan).Methods("POST")
}

// setupOverviewRoutes registers the read models behind the landing page.
func (s *Server) setupOverviewRoutes(api *mux.Router) {
	h := apihandlers.NewOverviewHandler(
		services.NewOverviewService(s.deps.hostRepo, db.NewNetworkRepository(s.database), s.deps.ranking), s.logger)
	api.HandleFunc("/networks/address-map", s.inventory(h.GetAddressMap)).Methods("GET")
	api.HandleFunc("/hosts/changes", s.inventory(h.ListHostChanges)).Methods("GET")
}

// setupHostRoutes registers host CRUD endpoints.
func (s *Server) setupHostRoutes(api *mux.Router, h *apihandlers.HostHandler, localRules ruleAccessor) {
	if s.database != nil && s.database.DB != nil {
		h.WithHostPlatform(s.identityRepository())
	}
	s.setupCatalogRoutes(api, localRules)
	s.setupOverviewRoutes(api)
	// Fixed-path routes must be registered before /hosts/{id} to avoid mux ambiguity.
	api.HandleFunc("/hosts/join", h.JoinHosts).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/separate", h.SeparateHost).Methods("POST")
	api.HandleFunc("/hosts/export", s.inventoryExport(h.ExportHosts)).Methods("GET")
	api.HandleFunc("/smart-scan/trigger-filtered", s.deferredInventory(h.TriggerFilteredSmartScan)).Methods("POST")
	api.HandleFunc("/hosts/coverage", s.inventory(h.GetHostCoverage)).Methods("GET")
	api.HandleFunc("/hosts/coverage/details", s.inventory(h.GetHostCoverageDetails)).Methods("GET")
	api.HandleFunc("/hosts", s.inventory(h.ListHosts)).Methods("GET")
	api.HandleFunc("/hosts", s.deferredInventory(h.CreateHost)).Methods("POST")
	api.HandleFunc("/hosts", h.BulkDeleteHosts).Methods("DELETE")
	api.HandleFunc("/hosts/"+uuidID, s.inventory(h.GetHost)).Methods("GET")
	api.HandleFunc("/hosts/"+uuidID, s.deferredInventory(h.UpdateHost)).Methods("PUT")
	api.HandleFunc("/hosts/"+uuidID, h.DeleteHost).Methods("DELETE")
	const decisions = "/hosts/" + uuidID + "/identity/decisions"
	api.HandleFunc(decisions, h.ListHostDecisions).Methods(httpMethodGET)
	api.HandleFunc(decisions, s.deferredInventory(h.DecideHostIdentity)).Methods(httpMethodPOST)
	api.HandleFunc("/hosts/"+uuidID+"/notes", s.deferredInventory(h.AppendHostNotes)).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/custom-name", s.deferredInventory(h.UpdateCustomName)).Methods("PATCH")
	api.HandleFunc("/hosts/"+uuidID+"/scans", s.inventory(h.GetHostScans)).Methods("GET")
	api.HandleFunc("/hosts/"+uuidID+"/networks", s.inventory(h.GetHostNetworks)).Methods("GET")
	api.HandleFunc("/hosts/"+uuidID+"/ip-history", h.GetHostIPHistory).Methods("GET")
	api.HandleFunc("/hosts/"+uuidID+"/mac-conflicts", h.GetHostMACConflicts).Methods("GET")
	api.HandleFunc("/hosts/"+uuidID+"/mac-conflicts/{mac}/resolve", h.ResolveHostMACConflict).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/duplicates", h.GetHostDuplicates).Methods("GET")
	api.HandleFunc("/hosts/"+uuidID+"/identity-preview", h.PreviewHostDecision).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/merge", h.MergeHosts).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/duplicates/"+uuidOtherID+"/dismiss", h.DismissHostDuplicate).Methods("POST")
	s.setupHostDeviceTypeRoutes(api, h)
}

// setupDiscoveryRoutes registers discovery job endpoints.
func (s *Server) setupDiscoveryRoutes(api *mux.Router, h *apihandlers.DiscoveryHandler) {
	api.HandleFunc("/discovery", h.ListDiscoveryJobs).Methods("GET")
	api.HandleFunc("/discovery", h.CreateDiscoveryJob).Methods("POST")
	api.HandleFunc("/discovery/compare", h.GetDiscoveryCompare).Methods("GET")
	api.HandleFunc("/discovery/mdns", h.ImportMDNS).Methods("POST")
	api.HandleFunc("/discovery/import", h.ImportDiscovery).Methods("POST")
	api.HandleFunc("/discovery/"+uuidID, h.GetDiscoveryJob).Methods("GET")
	api.HandleFunc("/discovery/"+uuidID+"/diff", h.GetDiscoveryDiff).Methods("GET")
	api.HandleFunc("/discovery/"+uuidID+"/start", h.StartDiscovery).Methods("POST")
	api.HandleFunc("/discovery/"+uuidID+"/stop", h.StopDiscovery).Methods("POST")
}

// setupProfileRoutes registers scan profile CRUD endpoints.
func (s *Server) setupProfileRoutes(api *mux.Router, h *apihandlers.ProfileHandler) {
	api.HandleFunc("/profiles", h.ListProfiles).Methods("GET")
	api.HandleFunc("/profiles", h.CreateProfile).Methods("POST")
	api.HandleFunc("/profiles/{id}", h.GetProfile).Methods("GET")
	api.HandleFunc("/profiles/{id}", h.UpdateProfile).Methods("PUT")
	api.HandleFunc("/profiles/{id}", h.DeleteProfile).Methods("DELETE")
	api.HandleFunc("/profiles/{id}/clone", h.CloneProfile).Methods("POST")
	api.HandleFunc("/profiles/{id}/fork", h.ForkProfile).Methods("POST")
	api.HandleFunc("/profiles/{id}/stats", h.GetProfileStats).Methods("GET")
}

// setupScheduleRoutes registers scheduled job CRUD and control endpoints.
func (s *Server) setupScheduleRoutes(api *mux.Router, h *apihandlers.ScheduleHandler) {
	// Fixed-path routes must come before the /{id} pattern.
	api.HandleFunc("/schedules/preview", h.PreviewSchedule).Methods("GET")
	api.HandleFunc("/schedules/smart-scan", h.CreateSmartScanSchedule).Methods("POST")
	api.HandleFunc("/schedules", h.ListSchedules).Methods("GET")
	api.HandleFunc("/schedules", h.CreateSchedule).Methods("POST")
	api.HandleFunc("/schedules/"+uuidID, h.GetSchedule).Methods("GET")
	api.HandleFunc("/schedules/"+uuidID, h.UpdateSchedule).Methods("PUT")
	api.HandleFunc("/schedules/"+uuidID, h.DeleteSchedule).Methods("DELETE")
	api.HandleFunc("/schedules/"+uuidID+"/enable", h.EnableSchedule).Methods("POST")
	api.HandleFunc("/schedules/"+uuidID+"/disable", h.DisableSchedule).Methods("POST")
	api.HandleFunc("/schedules/"+uuidID+"/next-run", h.GetScheduleNextRun).Methods("GET")
	api.HandleFunc("/schedules/"+uuidID+"/run", h.RunSchedule).Methods("POST")
	api.HandleFunc("/schedules/"+uuidID+"/smart-scan", h.UpdateSmartScanSchedule).Methods("PUT")
}

// setupNetworkRoutes registers network CRUD, control, and exclusion
// endpoints, and the DNS zones that feed the networks' host inventory.
func (s *Server) setupNetworkRoutes(api *mux.Router, h *apihandlers.NetworkHandler) {
	s.setupDNSZoneRoutes(api)
	api.HandleFunc("/networks", s.inventory(h.ListNetworks)).Methods("GET")
	api.HandleFunc("/networks", h.CreateNetwork).Methods("POST")
	api.HandleFunc("/networks/stats", s.inventory(h.GetNetworkStats)).Methods("GET")
	api.HandleFunc("/networks/"+uuidID, s.inventory(h.GetNetwork)).Methods("GET")
	api.HandleFunc("/networks/"+uuidID, h.UpdateNetwork).Methods("PUT")
	api.HandleFunc("/networks/"+uuidID, h.DeleteNetwork).Methods("DELETE")
	api.HandleFunc("/networks/"+uuidID+"/enable", h.EnableNetwork).Methods("POST")
	api.HandleFunc("/networks/"+uuidID+"/disable", h.DisableNetwork).Methods("POST")
	api.HandleFunc("/networks/"+uuidID+"/rename", h.RenameNetwork).Methods("PUT")
	api.HandleFunc("/networks/"+uuidID+"/exclusions", h.ListNetworkExclusions).Methods("GET")
	api.HandleFunc("/networks/"+uuidID+"/exclusions", h.CreateNetworkExclusion).Methods("POST")
	api.HandleFunc("/networks/"+uuidID+"/discover", h.StartNetworkDiscovery).Methods("POST")
	api.HandleFunc("/networks/"+uuidID+"/discovery", h.ListNetworkDiscoveryJobs).Methods("GET")
	api.HandleFunc("/networks/"+uuidID+"/scan", s.deferredInventory(h.StartNetworkScan)).Methods("POST")
	api.HandleFunc("/exclusions", h.ListGlobalExclusions).Methods("GET")
	api.HandleFunc("/exclusions/applicable", h.GetApplicableExclusions).Methods("GET")
	api.HandleFunc("/exclusions", h.CreateGlobalExclusion).Methods("POST")
	api.HandleFunc("/exclusions/{id}", h.DeleteExclusion).Methods("DELETE")
}

// setupDNSZoneRoutes wires the DNS zone service, whose periodic sync the
// maintenance loop runs, and registers its endpoints.
func (s *Server) setupDNSZoneRoutes(api *mux.Router) {
	s.dnsZones = services.NewDNSZoneService(
		db.NewDNSZoneRepository(s.database), dnszone.DefaultRegistry(), s.logger)
	h := apihandlers.NewDNSZoneHandler(s.dnsZones, s.logger)
	api.HandleFunc("/dns-zones", h.ListDNSZones).Methods("GET")
	api.HandleFunc("/dns-zones", h.CreateDNSZone).Methods("POST")
	api.HandleFunc("/dns-zones/"+uuidID, h.GetDNSZone).Methods("GET")
	api.HandleFunc("/dns-zones/"+uuidID, h.UpdateDNSZone).Methods("PUT")
	api.HandleFunc("/dns-zones/"+uuidID, h.DeleteDNSZone).Methods("DELETE")
	api.HandleFunc("/dns-zones/"+uuidID+"/sync", h.SyncDNSZone).Methods("POST")
	api.HandleFunc("/dns-zones/"+uuidID+"/records", h.ListDNSZoneRecords).Methods("GET")
}

// setupHostDeviceTypeRoutes registers the device type and OS override
// endpoints and device type reclassification.
func (s *Server) setupHostDeviceTypeRoutes(api *mux.Router, h *apihandlers.HostHandler) {
	api.HandleFunc("/hosts/bulk/device-type", s.deferredInventory(h.BulkSetDeviceType)).Methods("POST")
	api.HandleFunc("/hosts/device-type/reclassify", s.inventory(h.ReclassifyAllDeviceTypes)).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/device-type", s.deferredInventory(h.SetDeviceType)).Methods("PUT")
	api.HandleFunc("/hosts/"+uuidID+"/device-type/reclassify", s.deferredInventory(h.ReclassifyDeviceType)).
		Methods("POST")
	api.HandleFunc("/hosts/bulk/os", s.deferredInventory(h.BulkSetHostOS)).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/os", s.deferredInventory(h.SetHostOS)).Methods("PUT")
}

// setupTagRoutes registers tag management endpoints.
func (s *Server) setupTagRoutes(api *mux.Router, h *apihandlers.HostHandler) {
	api.HandleFunc("/tags", h.ListTags).Methods("GET")
	// Bulk tag endpoint must be registered BEFORE the {id} pattern to avoid mux ambiguity.
	api.HandleFunc("/hosts/bulk/tags", h.BulkUpdateTags).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/tags", s.deferredInventory(h.ReplaceHostTags)).Methods("PUT")
	api.HandleFunc("/hosts/"+uuidID+"/tags", s.deferredInventory(h.AddHostTags)).Methods("POST")
	api.HandleFunc("/hosts/"+uuidID+"/tags", s.deferredInventory(h.DeleteHostTags)).Methods("DELETE")
}

// setupGroupRoutes registers host group CRUD and membership endpoints.
func (s *Server) setupGroupRoutes(api *mux.Router, h *apihandlers.GroupHandler) {
	api.HandleFunc("/groups", s.inventory(h.ListGroups)).Methods("GET")
	api.HandleFunc("/groups", h.CreateGroup).Methods("POST")
	api.HandleFunc("/groups/{id}", s.inventory(h.GetGroup)).Methods("GET")
	api.HandleFunc("/groups/{id}", h.UpdateGroup).Methods("PUT")
	api.HandleFunc("/groups/{id}", h.DeleteGroup).Methods("DELETE")
	api.HandleFunc("/groups/{id}/hosts", s.inventory(h.ListGroupMembers)).Methods("GET")
	api.HandleFunc("/groups/{id}/hosts", h.AddGroupMembers).Methods("POST")
	api.HandleFunc("/groups/{id}/hosts", h.RemoveGroupMembers).Methods("DELETE")
}

// setupPortRoutes registers port definition lookup and browsing endpoints.
func (s *Server) setupPortRoutes(api *mux.Router) {
	h := apihandlers.NewPortHandler(db.NewPortRepository(s.database), s.logger, s.metrics)
	// Fixed-path routes must be registered before /ports/{port} to avoid mux ambiguity.
	api.HandleFunc("/ports/categories", h.ListPortCategories).Methods("GET")
	api.HandleFunc("/ports/host-counts", s.inventory(h.ListPortHostCounts)).Methods("GET")
	api.HandleFunc("/ports", h.ListPorts).Methods("GET")
	api.HandleFunc("/ports/{port}", h.GetPort).Methods("GET")
}

// setupWebhookAlertRoutes wires the webhook and alert services and registers
// their routes. webhookSvc is the service that also delivers activity events.
func (s *Server) setupWebhookAlertRoutes(api *mux.Router, webhookSvc *services.WebhookService) {
	s.setupWebhookRoutes(api, apihandlers.NewWebhookHandler(webhookSvc, s.logger, s.metrics))
	alertSvc := services.NewAlertService(db.NewAlertRepository(s.database), webhookSvc, s.logger)
	s.setupAlertRoutes(api, apihandlers.NewAlertHandler(alertSvc, s.logger, s.metrics))
	if s.database != nil {
		scanning.SetAlertEvaluator(alertSvc.EvaluateRecentAlerts)
		if s.discoveryEngine != nil {
			s.discoveryEngine.SetResultsStoredHook(alertSvc.EvaluateRecentAlerts)
		}
	}
}

// setupAlertRoutes registers alert rule CRUD and host-scoped endpoints.
func (s *Server) setupAlertRoutes(api *mux.Router, h *apihandlers.AlertHandler) {
	api.HandleFunc("/alerts", h.ListAlertRules).Methods("GET")
	api.HandleFunc("/alerts", h.CreateAlertRule).Methods("POST")
	api.HandleFunc("/alerts/{id}", h.GetAlertRule).Methods("GET")
	api.HandleFunc("/alerts/{id}", h.UpdateAlertRule).Methods("PATCH")
	api.HandleFunc("/alerts/{id}", h.DeleteAlertRule).Methods("DELETE")
	api.HandleFunc("/hosts/"+uuidID+"/alerts", h.ListAlertRulesForHost).Methods("GET")
}

// setupWebhookRoutes registers webhook CRUD, test, and delivery log endpoints.
func (s *Server) setupWebhookRoutes(api *mux.Router, h *apihandlers.WebhookHandler) {
	api.HandleFunc("/webhooks", h.ListWebhooks).Methods("GET")
	api.HandleFunc("/webhooks", h.CreateWebhook).Methods("POST")
	api.HandleFunc("/webhooks/{id}", h.GetWebhook).Methods("GET")
	api.HandleFunc("/webhooks/{id}", h.UpdateWebhook).Methods("PATCH")
	api.HandleFunc("/webhooks/{id}", h.DeleteWebhook).Methods("DELETE")
	api.HandleFunc("/webhooks/{id}/test", h.TestWebhook).Methods("POST")
	api.HandleFunc("/webhooks/{id}/logs", h.ListDeliveryLogs).Methods("GET")
}

// setupServiceRoutes registers the service inventory endpoints.
func (s *Server) setupServiceRoutes(api *mux.Router) {
	h := apihandlers.NewServiceInventoryHandler(db.NewServiceInventoryRepository(s.database), s.logger).
		WithHostNames(s.deps.hostNames)
	api.HandleFunc("/services/reports/{kind}/{key}/devices", s.inventory(h.ListReportDevices)).Methods("GET")
	api.HandleFunc("/services/reports/{kind}", s.inventory(h.ListReport)).Methods("GET")
	api.HandleFunc("/services/summary", s.inventory(h.GetServiceSummary)).Methods("GET")
	api.HandleFunc("/services/export", s.inventoryExport(h.ExportServices)).Methods("GET")
	api.HandleFunc("/services/hosts", s.inventory(h.ListServiceHosts)).Methods("GET")
	api.HandleFunc("/services", s.inventory(h.ListServices)).Methods("GET")
}

// setupCertificateRoutes registers TLS certificate endpoints.
func (s *Server) setupCertificateRoutes(api *mux.Router, h *apihandlers.CertificateHandler) {
	api.HandleFunc("/certificates/expiring", h.GetExpiringCertificates).Methods("GET")
}

// setupStatsSettingsRoutes registers stats summary and settings endpoints.
func (s *Server) setupStatsSettingsRoutes(api *mux.Router) {
	statsHandler := apihandlers.NewStatsHandler(db.NewStatsRepository(s.database), s.logger)
	settingsHandler := apihandlers.NewSettingsHandler(db.NewSettingsRepository(s.database), s.logger)
	api.HandleFunc("/stats/summary", s.inventory(statsHandler.GetStatsSummary)).Methods("GET")
	api.HandleFunc("/admin/settings", settingsHandler.GetSettings).Methods("GET")
	api.HandleFunc("/admin/settings", settingsHandler.UpdateSettings).Methods("PUT")
}

// setupAdminSNMPRoutes registers SNMP credential management endpoints.
func (s *Server) setupAdminSNMPRoutes(api *mux.Router) {
	h := apihandlers.NewSNMPCredentialsHandler(
		db.NewSNMPCredentialsRepository(s.database), s.logger)
	api.HandleFunc("/admin/snmp/credentials", h.ListSNMPCredentials).Methods("GET")
	api.HandleFunc("/admin/snmp/credentials", h.UpsertSNMPCredential).Methods("PUT")
	api.HandleFunc("/admin/snmp/credentials/{id}", h.DeleteSNMPCredential).Methods("DELETE")
}

// setupScheduler constructs and wires the cron scheduler when a database is available.
func (s *Server) setupScheduler(
	profileManager *profiles.Manager, smartScanSvc *services.SmartScanService,
) {
	if s.database == nil {
		return
	}
	sched := scheduler.NewScheduler(s.database, s.discoveryEngine, profileManager).WithScanRunner(s.scanRunner)
	if s.scanQueue != nil {
		sched = sched.WithScanQueue(s.scanQueue)
	}
	s.scheduler = sched.WithSmartScanService(smartScanSvc)
	s.deps.networkSvc.WithScheduler(s.scheduler)
}

// scheduleService returns the schedule service, attached to the scheduler so
// that a schedule change reaches it without a restart. It must be called
// after setupScheduler.
func (s *Server) scheduleService() *services.ScheduleService {
	svc := services.NewScheduleService(db.NewScheduleRepository(s.database), s.logger).
		WithReferences(db.NewNetworkRepository(s.database), db.NewProfileRepository(s.database))
	if s.scheduler != nil {
		svc.WithScheduler(s.scheduler)
	}
	return svc
}

// setupDocRoutes registers Swagger documentation and alias endpoints.
func (s *Server) setupDocRoutes() {
	s.router.PathPrefix("/swagger/").Handler(newSwaggerHandler())
	s.router.HandleFunc("/docs", s.redirectToSwagger).Methods("GET")
	s.router.HandleFunc("/docs/", s.redirectToSwagger).Methods("GET")
	s.router.HandleFunc("/api-docs", s.redirectToSwagger).Methods("GET")
}
