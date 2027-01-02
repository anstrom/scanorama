package api

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/services"
)

// ruleRetryInterval limits how often a rejected rule file is read again without
// anyone listing the rules. Each attempt logs why it failed.
const ruleRetryInterval = 10 * time.Second

type (
	openRuleStore func(workDir, adminDir string) (*evidencerules.Store, error)
	ruleAccessor  func() (*services.LocalRuleService, error)
)

// ruleEvidence is nil without a database.
func (s *Server) ruleEvidence() services.LocalRuleReader {
	if s.database == nil || s.database.DB == nil {
		return nil
	}
	return services.NewLocalRuleReader(s.deps.hostRepo, s.identityRepository())
}

// localRules captures the work directory before the daemon can change it.
// Retry failed opens, but retain one store and preview cache after success.
// All routes share one accessor, so a saved rule applies to the next host
// response. A rejected file is read again after ruleRetryInterval.
func (s *Server) localRules(evidence services.LocalRuleReader, open openRuleStore) ruleAccessor {
	work := s.config.Daemon.WorkDir
	var pathErr error
	if work != "" {
		work, pathErr = filepath.Abs(work)
	}
	var mu sync.Mutex
	var store *evidencerules.Store
	var svc *services.LocalRuleService
	var retryAt time.Time
	var logged string
	return func() (*services.LocalRuleService, error) {
		mu.Lock()
		defer mu.Unlock()
		if svc != nil {
			if active := store.Snapshot(); active.LayerFailed() && !time.Now().Before(retryAt) {
				retryAt = time.Now().Add(ruleRetryInterval)
				_ = store.Reload() // the store logs the failure and keeps its last valid state
			}
			return svc, nil
		}
		if pathErr != nil {
			return nil, pathErr
		}
		if evidence == nil {
			return nil, errors.New("local rules require a host repository")
		}
		opened, err := open(work, evidencerules.AdministratorDir)
		if err != nil {
			if reason := evidencerules.FailureReason(err); logged != reason {
				logged = reason
				s.logger.Warn("Local product rules are not available", "error", reason)
			}
			return nil, err
		}
		store, retryAt = opened, time.Now().Add(ruleRetryInterval)
		svc = services.NewLocalRuleService(store, evidence)
		return svc, nil
	}
}

func (s *Server) setupCatalogRoutes(api *mux.Router, rules ruleAccessor) {
	h := &handlers.CatalogHandler{AuthEnabled: s.config.API.AuthEnabled, AllowWrites: s.config.API.AllowCatalogWrites}
	if s.database != nil && s.database.DB != nil {
		h.Names = s.deps.hostNames
		h.Counts = func(ctx context.Context, catalog db.SupportCatalog) (map[string]int, error) {
			repo := s.identityRepository()
			repo.SupportCatalog = func(context.Context) (db.SupportCatalog, error) { return catalog, nil }
			read, err := repo.BeginInventory(ctx)
			if err != nil {
				return nil, err
			}
			defer read.Close()
			return s.deps.hostRepo.ProductCounts(read.Context(ctx))
		}
	}
	// Do not even supply a local reader to an auth-disabled server.
	h.Catalog = func() (handlers.CatalogReader, error) { return services.BundledCatalog() }
	if h.AuthEnabled {
		if evidence := s.ruleEvidence(); evidence != nil {
			h.Contributions = services.NewRuleContributionService(evidence)
		}
		h.Rules = func() (handlers.LocalRuleServicer, error) { return rules() }
		h.Catalog = func() (handlers.CatalogReader, error) {
			svc, err := rules()
			if err != nil {
				return services.CatalogWithoutLocalRules()
			}
			return svc.ActiveCatalog()
		}
	}
	registerCatalogRoutes(api, h)
}

func registerCatalogRoutes(api *mux.Router, h *handlers.CatalogHandler) {
	api.HandleFunc("/catalog/product-counts", h.ProductCounts).Methods(httpMethodGET)
	api.HandleFunc("/catalog/products", h.ListProducts).Methods(httpMethodGET)
	api.HandleFunc("/catalog/products/{id}", h.Product).Methods(httpMethodGET)
	api.HandleFunc("/local-rules", h.ListRules).Methods(httpMethodGET)
	api.HandleFunc("/local-rules/hosts/{id}", h.Lookup).Methods(httpMethodGET)
	api.HandleFunc("/local-rules/preview", h.Preview).Methods(httpMethodPOST)
	api.HandleFunc("/local-rules/confirm", h.Confirm).Methods(httpMethodPOST)
	api.HandleFunc("/catalog/contributions/preview", h.Contribution).Methods(httpMethodPOST)
}
