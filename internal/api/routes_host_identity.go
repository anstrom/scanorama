package api

import (
	"context"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

// hostIdentityService identifies hosts by the catalog with the local rules. Without
// authentication anyone can read the hosts, so nothing private takes part.
func (s *Server) hostIdentityService(rules ruleAccessor) *services.HostIdentityService {
	if s.database == nil || s.database.DB == nil {
		return services.NewHostIdentityService(nil, nil, nil)
	}
	inputs, decisions := s.identityRepository(), db.NewDecisionRepository(s.database)
	if !s.config.API.AuthEnabled {
		return services.NewHostIdentityService(inputs, decisions, services.PublicIdentityCatalog)
	}
	active := func(ctx context.Context) (*services.IdentityCatalog, error) {
		local, err := rules()
		if err != nil {
			return nil, err
		}
		return local.IdentityCatalog(ctx)
	}
	return services.NewHostIdentityService(inputs, decisions, active).
		WithReadFallback(services.BundledIdentityCatalog)
}
