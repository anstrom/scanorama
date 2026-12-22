package api

import (
	"errors"
	"path/filepath"
	"sync"

	"github.com/gorilla/mux"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

func (s *Server) setupPrivateCatalogRoutes(api *mux.Router) {
	// Capture the configured path at construction without creating directories
	// or reading catalog files before the first authenticated request.
	workDir := s.config.Daemon.WorkDir
	var pathErr error
	if workDir != "" {
		workDir, pathErr = filepath.Abs(workDir)
	}
	var mu sync.Mutex
	var service *services.PrivateCatalogService
	get := func() (apihandlers.PrivateCatalogServicer, error) {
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
		service = services.NewPrivateCatalogService(store, s.deps.hostRepo)
		return service, nil
	}
	handler := apihandlers.NewPrivateCatalogHandler(get, s.config.API.AuthEnabled, s.config.API.AllowCatalogWrites)
	api.HandleFunc("/private-catalog", handler.List).Methods(httpMethodGET)
	api.HandleFunc("/private-catalog/hosts/"+uuidID, handler.Lookup).Methods(httpMethodGET)
	api.HandleFunc("/private-catalog/preview", handler.Preview).Methods(httpMethodPOST)
	api.HandleFunc("/private-catalog/confirm", handler.Confirm).Methods(httpMethodPOST)
}
