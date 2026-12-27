package api

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

func (s *Server) setupPrivateCatalogRoutes(api *mux.Router, hosts *apihandlers.HostHandler) {
	// Capture the configured path at construction without creating directories
	// or reading catalog files before the first authenticated request.
	workDir := s.config.Daemon.WorkDir
	var pathErr error
	if workDir != "" {
		workDir, pathErr = filepath.Abs(workDir)
	}
	var mu sync.Mutex
	var service *services.PrivateCatalogService
	get := func() (*services.PrivateCatalogService, error) {
		mu.Lock()
		defer mu.Unlock()
		if service != nil {
			return service, nil
		}
		if pathErr != nil {
			return nil, pathErr
		}
		if s.database == nil || s.database.DB == nil {
			return nil, errors.New("private catalog requires a host repository")
		}
		store, err := products.OpenStore(workDir, products.AdminCatalogDir)
		if err != nil {
			return nil, err
		}
		service = services.NewPrivateCatalogService(store, s.deps.hostRepo, s.deps.bannerRepo)
		return service, nil
	}
	s.setupProductRoutes(api, get, hosts)
	private := func() (apihandlers.PrivateCatalogServicer, error) { return get() }
	handler := apihandlers.NewPrivateCatalogHandler(private, s.config.API.AuthEnabled, s.config.API.AllowCatalogWrites)
	api.HandleFunc("/private-catalog", handler.List).Methods(httpMethodGET)
	api.HandleFunc("/private-catalog/hosts/"+uuidID, handler.Lookup).Methods(httpMethodGET)
	api.HandleFunc("/private-catalog/preview", handler.Preview).Methods(httpMethodPOST)
	api.HandleFunc("/private-catalog/confirm", handler.Confirm).Methods(httpMethodPOST)
}

func (s *Server) setupProductRoutes(
	api *mux.Router, get func() (*services.PrivateCatalogService, error), hosts *apihandlers.HostHandler,
) {
	h := &apihandlers.ProductsHandler{AuthEnabled: s.config.API.AuthEnabled,
		Catalog: sync.OnceValues(products.LoadEmbedded),
		Signals: func(ctx context.Context, id uuid.UUID) (products.Signals, error) {
			if s.database == nil || s.database.DB == nil {
				return nil, errors.New("host repository unavailable")
			}
			return services.ProductSignals(ctx, id, s.deps.hostRepo, s.deps.bannerRepo)
		}}
	if h.AuthEnabled {
		h.Catalog = func() (*products.Catalog, error) {
			svc, err := get()
			if err != nil {
				return nil, err
			}
			return svc.ActiveCatalog(), nil
		}
		h.Diagnostics = func() []products.Diagnostic {
			svc, err := get()
			if err != nil {
				return nil // The catalog request before this one reported it.
			}
			return svc.ActiveDiagnostics()
		}
	}
	if s.database != nil && s.database.DB != nil {
		h.Confirmations = s.deps.hostRepo
		hosts.WithHostProducts(s.identityRepository(), h)
	}
	api.HandleFunc("/products", h.List).Methods(httpMethodGET)
	api.HandleFunc("/hosts/"+uuidID+"/products", h.Host).Methods(httpMethodGET)
	api.HandleFunc("/hosts/"+uuidID+"/product", h.SetHostProduct).Methods(httpMethodPUT)
	api.HandleFunc("/hosts/"+uuidID+"/product", h.ClearHostProduct).Methods(httpMethodDELETE)
}
