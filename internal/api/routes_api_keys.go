package api

import (
	"net/http"

	"github.com/gorilla/mux"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/auth"
)

func (s *Server) setupAPIKeyRoutes(api *mux.Router) {
	var h *apihandlers.APIKeysHandler
	if s.database != nil && s.database.DB != nil {
		h = apihandlers.NewAPIKeysHandler(auth.NewAPIKeyRepository(s.database),
			s.authenticator.Enabled(), len(s.config.API.APIKeys), s.logger)
	} else {
		h = apihandlers.NewAPIKeysHandler(nil, s.authenticator.Enabled(), len(s.config.API.APIKeys), s.logger)
	}
	api.HandleFunc("/apikeys", h.List).Methods(http.MethodGet)
	api.HandleFunc("/apikeys", h.Create).Methods(http.MethodPost)
	api.HandleFunc("/apikeys/{id}", h.Update).Methods(http.MethodPut)
	api.HandleFunc("/apikeys/{id}", h.Revoke).Methods(http.MethodDelete)
}
