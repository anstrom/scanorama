// Package api — OpenID Connect sign-in wiring.
package api

import (
	"fmt"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/config"
)

// setupOIDC builds the OIDC client when api.oidc is enabled and accepts its
// sessions. It does not contact the provider; Start runs discovery.
func (s *Server) setupOIDC(cfg *config.Config) error {
	if cfg == nil || !cfg.API.AuthEnabled || !cfg.API.OIDC.Enabled {
		return nil
	}
	o := &cfg.API.OIDC
	secret, err := o.ResolveClientSecret()
	if err != nil {
		return err
	}
	client, err := auth.NewOIDC(auth.OIDCSettings{
		Issuer:       o.Issuer,
		ClientID:     o.ClientID,
		ClientSecret: secret,
		RedirectURL:  o.RedirectURL,
		Scopes:       o.Scopes,
		RoleClaim:    o.RoleClaim,
		RoleMap:      o.RoleMap,
	}, s.logger)
	if err != nil {
		return fmt.Errorf("api.oidc: %w", err)
	}
	s.oidc = client
	s.authenticator.WithOIDCIssuer(o.Issuer)
	return nil
}
