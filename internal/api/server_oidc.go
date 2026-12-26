// Package api — OpenID Connect sign-in wiring.
package api

import (
	"fmt"
	"time"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/config"
)

// The provider gets oidcSignInShare/oidcSignInParts of the write timeout; the
// rest is left to store the session and write the page.
const (
	oidcSignInShare = 4
	oidcSignInParts = 5
)

// oidcSignInTimeout is how long one sign-in request may wait for the provider.
// It ends before writeTimeout, after which net/http drops the response and the
// browser shows a connection error instead of the sign-in error page.
func oidcSignInTimeout(writeTimeout time.Duration) time.Duration {
	if writeTimeout <= 0 { // no write deadline
		return auth.DefaultOIDCSignInTimeout
	}
	return min(auth.DefaultOIDCSignInTimeout, writeTimeout*oidcSignInShare/oidcSignInParts)
}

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
		Issuer:        o.Issuer,
		ClientID:      o.ClientID,
		ClientSecret:  secret,
		RedirectURL:   o.RedirectURL,
		Scopes:        o.Scopes,
		RoleClaim:     o.RoleClaim,
		RoleMap:       o.RoleMap,
		SignInTimeout: oidcSignInTimeout(cfg.API.WriteTimeout),
	}, s.logger)
	if err != nil {
		return fmt.Errorf("api.oidc: %w", err)
	}
	s.oidc = client
	s.authenticator.WithOIDCIssuer(o.Issuer)
	return nil
}
