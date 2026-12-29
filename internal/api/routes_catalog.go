package api

import (
	"errors"
	"path/filepath"
	"sync"

	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/services"
)

type openRuleStore func(workDir, adminDir string) (*evidencerules.Store, error)

// localRules captures the work directory before the daemon can change it.
// Retry failed opens, but retain one store and preview cache after success.
func (s *Server) localRules(
	evidence services.RuleEvidenceReader, open openRuleStore,
) func() (*services.LocalRuleService, error) {
	work := s.config.Daemon.WorkDir
	var pathErr error
	if work != "" {
		work, pathErr = filepath.Abs(work)
	}
	var mu sync.Mutex
	var svc *services.LocalRuleService
	return func() (*services.LocalRuleService, error) {
		mu.Lock()
		defer mu.Unlock()
		if svc != nil {
			return svc, nil
		}
		if pathErr != nil {
			return nil, pathErr
		}
		if evidence == nil {
			return nil, errors.New("local rules require a host repository")
		}
		store, err := open(work, evidencerules.AdministratorDir)
		if err != nil {
			return nil, err
		}
		svc = services.NewLocalRuleService(store, evidence)
		return svc, nil
	}
}

func (s *Server) setupCatalogRoutes(api *mux.Router, open openRuleStore) {
	h := &handlers.CatalogHandler{AuthEnabled: s.config.API.AuthEnabled, AllowWrites: s.config.API.AllowCatalogWrites}
	// Do not even supply a local reader to an auth-disabled server.
	h.Catalog = func() (handlers.CatalogReader, error) { return services.BundledCatalog() }
	if h.AuthEnabled {
		var evidence services.RuleEvidenceReader
		if s.database != nil && s.database.DB != nil {
			evidence = services.NewRuleEvidenceReader(s.deps.hostRepo)
			h.Contributions = services.NewRuleContributionService(evidence)
		}
		get := s.localRules(evidence, open)
		h.Rules = func() (handlers.LocalRuleServicer, error) { return get() }
		h.Catalog = func() (handlers.CatalogReader, error) {
			svc, err := get()
			if err != nil {
				return nil, err
			}
			return svc.ActiveCatalog()
		}
	}
	registerCatalogRoutes(api, h)
}

func registerCatalogRoutes(api *mux.Router, h *handlers.CatalogHandler) {
	api.HandleFunc("/catalog/products", h.ListProducts).Methods(httpMethodGET)
	api.HandleFunc("/catalog/products/{id}", h.Product).Methods(httpMethodGET)
	api.HandleFunc("/local-rules", h.ListRules).Methods(httpMethodGET)
	api.HandleFunc("/local-rules/hosts/{id}", h.Lookup).Methods(httpMethodGET)
	api.HandleFunc("/local-rules/preview", h.Preview).Methods(httpMethodPOST)
	api.HandleFunc("/local-rules/confirm", h.Confirm).Methods(httpMethodPOST)
	api.HandleFunc("/catalog/contributions/preview", h.Contribution).Methods(httpMethodPOST)
}
