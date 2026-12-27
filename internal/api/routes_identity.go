package api

import (
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/handlers"
)

func (s *Server) setupIdentityRoutes(api *mux.Router) {
	h := &handlers.ProductIdentityHandler{AuthEnabled: s.config.API.AuthEnabled}
	if s.database != nil && s.database.DB != nil {
		h.Repository = s.identityRepository()
	}
	const host = "/hosts/" + uuidID + "/identities"
	const snapshot = "/admin/identity/snapshot"
	api.HandleFunc("/identity/catalog", h.Catalog).Methods(httpMethodGET)
	api.HandleFunc(host, h.Host).Methods(httpMethodGET)
	api.HandleFunc(host+"/manual", h.Manual).Methods(httpMethodPOST)
	api.HandleFunc(host+"/decisions", h.Decide).Methods(httpMethodPOST)
	api.HandleFunc("/admin/identity/hosts/"+uuidID+"/observations", h.Import).Methods(httpMethodPOST)
	api.HandleFunc(snapshot, h.ExportSnapshot).Methods(httpMethodGET)
	api.HandleFunc(snapshot, h.ImportSnapshot).Methods(httpMethodPUT)
	api.HandleFunc("/admin/identity/refresh", h.Refresh).Methods(httpMethodPOST)
}
