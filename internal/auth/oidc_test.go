package auth_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/auth/oidctest"
)

const redirectURL = "https://scanorama.test/api/v1/auth/oidc/callback"

type discoveryLog chan string

func (l discoveryLog) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

func TestOIDCSecurity_DiscoveryDiagnosticsOmitProviderText(t *testing.T) {
	const marker = "discovery-response-marker"
	for _, tc := range []struct {
		name, diagnostic string
		status           int
	}{
		{"wrong URL", "HTTP 404", http.StatusNotFound},
		{"outage", "HTTP 503", http.StatusServiceUnavailable},
		{"wrong issuer", "issuer mismatch", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := oidctest.New(t)
			p.DiscoveryIssuer = "https://example.com/" + marker
			if tc.status != http.StatusOK {
				p.Responses = map[string]http.HandlerFunc{
					oidctest.DiscoveryPath: func(w http.ResponseWriter, _ *http.Request) {
						http.Error(w, marker, tc.status)
					},
				}
			}
			logs := make(discoveryLog, 2)
			o, err := auth.NewOIDC(auth.OIDCSettings{
				Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
				RedirectURL: redirectURL,
			}, slog.New(slog.NewTextHandler(logs, nil)))
			require.NoError(t, err)
			err = o.Discover(t.Context())
			require.ErrorContains(t, err, "discovery")
			assert.Contains(t, err.Error(), tc.diagnostic)
			assert.NotContains(t, err.Error(), marker)

			_, _, err = o.BeginLogin(t.Context(), false)
			require.ErrorIs(t, err, auth.ErrOIDCNotReady)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			o.StartDiscovery(ctx)
			for _, message := range []string{"OIDC provider unavailable", "OIDC discovery failed; retrying"} {
				select {
				case line := <-logs:
					assert.Contains(t, line, message)
					assert.Contains(t, line, p.Issuer())
					assert.Contains(t, line, tc.diagnostic)
					assert.NotContains(t, line, marker)
				case <-time.After(3 * time.Second):
					t.Fatal("missing log", message)
				}
			}
		})
	}
}

func TestOIDCSecurity_VerificationErrorsOmitTokenAndKeyData(t *testing.T) {
	const marker = "verification-response-marker"
	p := oidctest.New(t)
	o := newOIDC(t, p)
	_, err := login(t, p, o, oidctest.TokenOptions{Claims: map[string]any{"aud": marker}})
	require.ErrorIs(t, err, auth.ErrOIDCInvalidToken)
	assert.Contains(t, err.Error(), "verification")
	assert.NotContains(t, err.Error(), marker)

	p = oidctest.New(t)
	p.Responses = map[string]http.HandlerFunc{
		oidctest.KeysPath: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, marker, http.StatusBadGateway)
		},
	}
	_, err = login(t, p, newOIDC(t, p), oidctest.TokenOptions{})
	require.ErrorIs(t, err, auth.ErrOIDCInvalidToken)
	assert.Contains(t, err.Error(), "key fetch")
	assert.Contains(t, err.Error(), "502")
	assert.NotContains(t, err.Error(), marker)
}

func newOIDC(t *testing.T, p *oidctest.Provider, mutate ...func(*auth.OIDCSettings)) *auth.OIDC {
	t.Helper()
	s := auth.OIDCSettings{
		Issuer:       p.Issuer(),
		ClientID:     oidctest.ClientID,
		ClientSecret: oidctest.ClientSecret,
		RedirectURL:  redirectURL,
	}
	for _, m := range mutate {
		m(&s)
	}
	o, err := auth.NewOIDC(s, nil)
	require.NoError(t, err)
	require.NoError(t, o.Discover(context.Background()))
	return o
}

// login runs a whole sign-in against the fake provider with opts shaping
// the ID token.
func login(t *testing.T, p *oidctest.Provider, o *auth.OIDC, opts oidctest.TokenOptions) (*auth.OIDCLogin, error) {
	t.Helper()
	ctx := context.Background()
	authURL, cookie, err := o.BeginLogin(ctx, true)
	require.NoError(t, err)
	code, state := p.Authorize(t, authURL, opts)
	return o.FinishLogin(ctx, cookie, state, code)
}

func roles(r ...string) map[string]any {
	out := make([]any, 0, len(r))
	for _, v := range r {
		out = append(out, v)
	}
	return map[string]any{"roles": out}
}

func TestOIDC_HappyPath(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)

	claims := roles("Scanorama.Reader", "Scanorama.Operator")
	claims["oid"] = "00000000-aaaa"
	claims["name"] = "Ada Lovelace"
	claims["email"] = "ada@example.com"
	got, err := login(t, p, o, oidctest.TokenOptions{Claims: claims})
	require.NoError(t, err)
	assert.True(t, got.Remember)
	assert.Equal(t, auth.OIDCIdentity{
		Issuer: p.Issuer(), Subject: "00000000-aaaa", DisplayName: "Ada Lovelace", Role: auth.RoleOperator,
	}, got.Identity)
}

func TestOIDC_KeepsPreferredUsername(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)
	claims := roles("Scanorama.Reader")
	claims["name"] = "Ada Lovelace"
	claims["preferred_username"] = "ada@contoso.example"
	got, err := login(t, p, o, oidctest.TokenOptions{Claims: claims})
	require.NoError(t, err)
	assert.Equal(t, "Ada Lovelace", got.Identity.DisplayName)
	assert.Equal(t, "ada@contoso.example", got.Identity.Username)
}

func TestOIDC_SubjectAndDisplayNameFallbacks(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)

	claims := roles("Scanorama.Admin")
	claims["preferred_username"] = "ada@contoso.example"
	got, err := login(t, p, o, oidctest.TokenOptions{Claims: claims})
	require.NoError(t, err)
	assert.Equal(t, oidctest.Subject, got.Identity.Subject, "sub is used without oid")
	assert.Equal(t, "ada@contoso.example", got.Identity.DisplayName)
	assert.Equal(t, auth.RoleAdmin, got.Identity.Role)
}

func TestOIDC_RoleMapping(t *testing.T) {
	p := oidctest.New(t)

	t.Run("custom claim and map", func(t *testing.T) {
		o := newOIDC(t, p, func(s *auth.OIDCSettings) {
			s.RoleClaim = "groups"
			s.RoleMap = map[string]string{"gid-ops": auth.RoleOperator}
		})
		got, err := login(t, p, o, oidctest.TokenOptions{Claims: map[string]any{"groups": []any{"x", "gid-ops"}}})
		require.NoError(t, err)
		assert.Equal(t, auth.RoleOperator, got.Identity.Role)
	})
	t.Run("string claim", func(t *testing.T) {
		o := newOIDC(t, p)
		got, err := login(t, p, o, oidctest.TokenOptions{Claims: map[string]any{"roles": "Scanorama.Reader"}})
		require.NoError(t, err)
		assert.Equal(t, auth.RoleReadonly, got.Identity.Role)
	})
	t.Run("no matching role", func(t *testing.T) {
		o := newOIDC(t, p)
		_, err := login(t, p, o, oidctest.TokenOptions{Claims: roles("Other.App")})
		assert.ErrorIs(t, err, auth.ErrOIDCNoRole)
	})
	t.Run("no role claim", func(t *testing.T) {
		o := newOIDC(t, p)
		_, err := login(t, p, o, oidctest.TokenOptions{})
		assert.ErrorIs(t, err, auth.ErrOIDCNoRole)
	})
}

func TestOIDC_RejectsBadTokens(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)
	base := roles("Scanorama.Admin")
	with := func(k string, v any) map[string]any {
		c := map[string]any{}
		for key, val := range base {
			c[key] = val
		}
		c[k] = v
		return c
	}
	tests := []struct {
		name string
		opts oidctest.TokenOptions
	}{
		{"wrong audience", oidctest.TokenOptions{Claims: with("aud", "someone-else")}},
		{"wrong issuer", oidctest.TokenOptions{Claims: with("iss", "https://evil.example")}},
		{"expired beyond skew", oidctest.TokenOptions{Claims: with("exp", time.Now().Add(-2*time.Minute).Unix())}},
		{"bad nonce", oidctest.TokenOptions{Claims: with("nonce", "replayed")}},
		{"no nonce", oidctest.TokenOptions{Claims: with("nonce", nil)}},
		{"alg none", oidctest.TokenOptions{Claims: base, Alg: "none"}},
		{"alg HS256 with the client secret", oidctest.TokenOptions{Claims: base, Alg: "HS256"}},
		{"RS256 signed by a foreign key with the provider's kid",
			oidctest.TokenOptions{Claims: base, SigningKey: oidctest.ForeignKey(t)}},
		{"several audiences without azp", oidctest.TokenOptions{
			Claims: with("aud", []any{oidctest.ClientID, "other-app"}),
		}},
		{"several audiences, azp names another client", oidctest.TokenOptions{Claims: func() map[string]any {
			c := with("aud", []any{oidctest.ClientID, "other-app"})
			c["azp"] = "other-app"
			return c
		}()}},
		{"no subject", oidctest.TokenOptions{Claims: with("sub", nil)}},
		{"no id_token in the token response", oidctest.TokenOptions{Claims: base, OmitIDToken: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := login(t, p, o, tt.opts)
			assert.ErrorIs(t, err, auth.ErrOIDCInvalidToken)
		})
	}
}

func TestOIDC_AcceptsExpiryWithinSkew(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)
	claims := roles("Scanorama.Reader")
	claims["exp"] = time.Now().Add(-30 * time.Second).Unix()
	_, err := login(t, p, o, oidctest.TokenOptions{Claims: claims})
	assert.NoError(t, err)
}

func TestOIDC_BadState(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)
	ctx := context.Background()
	authURL, cookie, err := o.BeginLogin(ctx, false)
	require.NoError(t, err)
	code, state := p.Authorize(t, authURL, oidctest.TokenOptions{Claims: roles("Scanorama.Admin")})

	t.Run("state mismatch", func(t *testing.T) {
		_, err := o.FinishLogin(ctx, cookie, state+"x", code)
		assert.ErrorIs(t, err, auth.ErrOIDCBadState)
	})
	t.Run("missing cookie", func(t *testing.T) {
		_, err := o.FinishLogin(ctx, "", state, code)
		assert.ErrorIs(t, err, auth.ErrOIDCBadState)
	})
	t.Run("tampered cookie", func(t *testing.T) {
		body, sig, _ := strings.Cut(cookie, ".")
		_, err := o.FinishLogin(ctx, body+"x."+sig, state, code)
		assert.ErrorIs(t, err, auth.ErrOIDCBadState)
	})
	t.Run("cookie from another client secret", func(t *testing.T) {
		other, err := auth.NewOIDC(auth.OIDCSettings{
			Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: "different", RedirectURL: redirectURL,
		}, nil)
		require.NoError(t, err)
		_, err = other.FinishLogin(ctx, cookie, state, code)
		assert.ErrorIs(t, err, auth.ErrOIDCBadState)
	})
	assert.Zero(t, p.TokenRequests, "no code is exchanged without a valid state")
}

func TestOIDC_BeginLoginURL(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)
	authURL, _, err := o.BeginLogin(context.Background(), false)
	require.NoError(t, err)
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	q := u.Query()
	assert.Equal(t, redirectURL, q.Get("redirect_uri"))
	assert.Equal(t, "openid profile email", q.Get("scope"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.Equal(t, p.Issuer(), o.Issuer())
}

func TestOIDC_NotReady(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(down.Close)
	o, err := auth.NewOIDC(auth.OIDCSettings{
		Issuer: down.URL, ClientID: "c", ClientSecret: "s", RedirectURL: redirectURL,
	}, nil)
	require.NoError(t, err)
	assert.False(t, o.Ready())
	_, _, err = o.BeginLogin(context.Background(), false)
	assert.ErrorIs(t, err, auth.ErrOIDCNotReady)
}

func TestOIDC_StartDiscoveryRecovers(t *testing.T) {
	p := oidctest.New(t)
	o, err := auth.NewOIDC(auth.OIDCSettings{
		Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret, RedirectURL: redirectURL,
	}, nil)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	o.StartDiscovery(ctx)
	assert.Eventually(t, o.Ready, 5*time.Second, 10*time.Millisecond)
}

func TestNewOIDC_Validation(t *testing.T) {
	ok := auth.OIDCSettings{Issuer: "https://i", ClientID: "c", ClientSecret: "s", RedirectURL: "https://r"}
	_, err := auth.NewOIDC(ok, nil)
	require.NoError(t, err)

	missing := ok
	missing.Issuer = ""
	_, err = auth.NewOIDC(missing, nil)
	assert.Error(t, err)

	noSecret := ok
	noSecret.ClientSecret = ""
	_, err = auth.NewOIDC(noSecret, nil)
	assert.Error(t, err)

	badRole := ok
	badRole.RoleMap = map[string]string{"x": "root"}
	_, err = auth.NewOIDC(badRole, nil)
	assert.ErrorIs(t, err, auth.ErrUnknownRole)
}

func TestOIDC_SeveralAudiencesWithOurAZP(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)
	claims := roles("Scanorama.Reader")
	claims["aud"] = []any{oidctest.ClientID, "other-app"}
	claims["azp"] = oidctest.ClientID
	_, err := login(t, p, o, oidctest.TokenOptions{Claims: claims})
	assert.NoError(t, err)
}

func TestOIDC_ExpiredLoginState(t *testing.T) {
	p := oidctest.New(t)
	now := time.Now()
	o := newOIDC(t, p, func(s *auth.OIDCSettings) { s.Now = func() time.Time { return now } })
	ctx := context.Background()
	authURL, cookie, err := o.BeginLogin(ctx, false)
	require.NoError(t, err)
	code, state := p.Authorize(t, authURL, oidctest.TokenOptions{Claims: roles("Scanorama.Admin")})

	now = now.Add(auth.OIDCLoginTTL + time.Second)
	_, err = o.FinishLogin(ctx, cookie, state, code)
	assert.ErrorIs(t, err, auth.ErrOIDCBadState)
	assert.Zero(t, p.TokenRequests)
}

func TestOIDC_DiscoveryIssuerMismatch(t *testing.T) {
	p := oidctest.New(t)
	p.DiscoveryIssuer = "https://login.example/other-tenant/v2.0"
	o, err := auth.NewOIDC(auth.OIDCSettings{
		Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret, RedirectURL: redirectURL,
	}, nil)
	require.NoError(t, err)
	require.Error(t, o.Discover(context.Background()))
	assert.False(t, o.Ready())
	_, _, err = o.BeginLogin(context.Background(), false)
	assert.ErrorIs(t, err, auth.ErrOIDCNotReady)
}

func TestOIDC_CodeExchangeFailures(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)
	ctx := context.Background()
	authURL, cookie, err := o.BeginLogin(ctx, false)
	require.NoError(t, err)
	_, state := p.Authorize(t, authURL, oidctest.TokenOptions{Claims: roles("Scanorama.Admin")})

	_, err = o.FinishLogin(ctx, cookie, state, "unknown-code")
	require.ErrorIs(t, err, auth.ErrOIDCInvalidToken)
	assert.Contains(t, err.Error(), "invalid_grant")
	assert.NotContains(t, err.Error(), "unknown-code", "the code is never echoed")

	_, err = o.FinishLogin(ctx, cookie, state, "")
	assert.ErrorIs(t, err, auth.ErrOIDCInvalidToken)
}

func TestOIDC_MalformedLoginCookie(t *testing.T) {
	p := oidctest.New(t)
	o := newOIDC(t, p)
	for _, cookie := range []string{"no-dot", "!!!.sig", "e30.!!!"} {
		_, err := o.FinishLogin(context.Background(), cookie, "state", "code")
		assert.ErrorIs(t, err, auth.ErrOIDCBadState, cookie)
	}
}

func TestOIDC_HangingProviderEndsWithinSignInTimeout(t *testing.T) {
	const timeout = 200 * time.Millisecond
	short := func(s *auth.OIDCSettings) { s.SignInTimeout = timeout }

	t.Run("login while discovery hangs", func(t *testing.T) {
		p := oidctest.New(t)
		p.Hang = map[string]bool{oidctest.DiscoveryPath: true}
		o, err := auth.NewOIDC(auth.OIDCSettings{
			Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
			RedirectURL: redirectURL, SignInTimeout: timeout,
		}, nil)
		require.NoError(t, err)
		_, _, err = o.BeginLogin(context.Background(), false)
		assert.ErrorIs(t, err, auth.ErrOIDCNotReady)
	})
	for _, path := range []string{oidctest.TokenPath, oidctest.KeysPath} {
		t.Run("callback while "+path+" hangs", func(t *testing.T) {
			p := oidctest.New(t)
			o := newOIDC(t, p, short)
			p.Hang = map[string]bool{path: true}
			_, err := login(t, p, o, oidctest.TokenOptions{Claims: roles("Scanorama.Admin")})
			assert.ErrorIs(t, err, auth.ErrOIDCNotReady)
			assert.NotErrorIs(t, err, auth.ErrOIDCInvalidToken)
		})
	}
	t.Run("discovery during a sign-in outlives it", func(t *testing.T) {
		p := oidctest.New(t)
		o, err := auth.NewOIDC(auth.OIDCSettings{
			Issuer: p.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
			RedirectURL: redirectURL, SignInTimeout: 5 * time.Second,
		}, nil)
		require.NoError(t, err)
		// Discovery runs inside BeginLogin, whose context ends with the call;
		// the verifier it built must still fetch keys afterward.
		_, err = login(t, p, o, oidctest.TokenOptions{Claims: roles("Scanorama.Admin")})
		assert.NoError(t, err)
	})
}
