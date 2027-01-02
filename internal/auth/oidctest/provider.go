// Package oidctest is a fake OpenID Connect provider for tests: an httptest
// server with discovery, JWKS and token endpoints that signs ID tokens with
// a generated RSA key. Import it from tests only.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	// ClientID and ClientSecret are the credentials the provider accepts.
	ClientID     = "scanorama-test-client"
	ClientSecret = "scanorama-test-secret"
	// Subject is the default sub claim.
	Subject = "test-subject"

	// DiscoveryPath, TokenPath and KeysPath are the endpoints Hang can name.
	DiscoveryPath = "/.well-known/openid-configuration"
	TokenPath     = "/token"
	KeysPath      = "/keys"

	keyID      = "test-key"
	rsaBits    = 3072
	tokenTTL   = time.Hour
	codeBytes  = 16
	formParse  = "invalid_request"
	badGrant   = "invalid_grant"
	badClient  = "invalid_client"
	headerType = "Content-Type"
	jsonType   = "application/json"
)

// TokenOptions shape the ID token issued for one authorization.
type TokenOptions struct {
	// Claims override the defaults (iss, aud, sub, nonce, iat, exp); a nil
	// value removes the claim.
	Claims map[string]any
	// Alg signs the token: "" or RS256 with the provider key, HS256 with the
	// client secret, or none (unsigned).
	Alg string
	// SigningKey, when set, signs an RS256 token with this key under the
	// provider's key ID: a forged token the JWKS does not vouch for.
	SigningKey *rsa.PrivateKey
	// OmitIDToken leaves id_token out of the token response.
	OmitIDToken bool
}

type grant struct {
	nonce, challenge, redirectURI string
	opts                          TokenOptions
}

// Provider is a fake OpenID Connect provider.
type Provider struct {
	Server *httptest.Server
	key    *rsa.PrivateKey

	// DiscoveryIssuer, when set, is the issuer the discovery document
	// claims instead of the provider's URL.
	DiscoveryIssuer string

	// Responses lets security tests serve marked bodies at selected endpoints.
	Responses map[string]http.HandlerFunc

	// Hang lists endpoint paths, such as TokenPath, that accept a request and
	// answer nothing until the client gives up. Set it before the request.
	Hang map[string]bool

	mu     sync.Mutex
	grants map[string]grant
	// TokenRequests counts requests to the token endpoint.
	TokenRequests int
}

// New starts a provider; it is closed when the test ends.
func New(t testing.TB) *Provider {
	t.Helper()
	key, err := signingKey()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	p := &Provider{key: key, grants: make(map[string]grant)}
	mux := http.NewServeMux()
	mux.HandleFunc(DiscoveryPath, p.discovery)
	mux.HandleFunc(KeysPath, p.ServeKeys)
	mux.HandleFunc(TokenPath, p.token)
	done := make(chan struct{})
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if respond := p.Responses[r.URL.Path]; respond != nil {
			respond(w, r)
			return
		}
		if p.Hang[r.URL.Path] {
			_, _ = io.Copy(io.Discard, r.Body) // the server notices a client leaving only once the body is read
			select {
			case <-r.Context().Done():
			case <-done:
			}
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		close(done)
		p.Server.Close()
	})
	return p
}

// signingKey generates the RSA key once per test binary; every provider
// signs with it.
var signingKey = sync.OnceValues(func() (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(rand.Reader, rsaBits)
})

// foreignKey is a second key, once per test binary, for forged tokens.
var foreignKey = sync.OnceValues(func() (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(rand.Reader, rsaBits)
})

// ForeignKey returns an RSA key the provider's JWKS does not contain.
func ForeignKey(t testing.TB) *rsa.PrivateKey {
	t.Helper()
	key, err := foreignKey()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

// Issuer is the provider's issuer URL.
func (p *Provider) Issuer() string { return p.Server.URL }

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	issuer := p.Issuer()
	if p.DiscoveryIssuer != "" {
		issuer = p.DiscoveryIssuer
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                p.Issuer() + "/authorize",
		"token_endpoint":                        p.Issuer() + TokenPath,
		"jwks_uri":                              p.Issuer() + KeysPath,
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

// ServeKeys serves the normal signing keys from a custom test handler.
func (p *Provider) ServeKeys(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key: &p.key.PublicKey, KeyID: keyID, Algorithm: string(jose.RS256), Use: "sig",
	}}})
}

// Authorize plays the browser and the user at the authorization endpoint:
// it checks the request authURL describes and returns the code and state
// the provider would redirect back with. It fails the test on a malformed
// request.
func (p *Provider) Authorize(t testing.TB, authURL string, opts TokenOptions) (code, state string) {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	q := u.Query()
	switch {
	case u.Path != "/authorize":
		t.Fatalf("auth url path = %q", u.Path)
	case q.Get("client_id") != ClientID:
		t.Fatalf("client_id = %q", q.Get("client_id"))
	case q.Get("response_type") != "code":
		t.Fatalf("response_type = %q", q.Get("response_type"))
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		t.Fatalf("missing S256 PKCE challenge")
	case q.Get("state") == "" || q.Get("nonce") == "":
		t.Fatalf("missing state or nonce")
	}
	b := make([]byte, codeBytes)
	_, _ = rand.Read(b)
	code = base64.RawURLEncoding.EncodeToString(b)
	p.mu.Lock()
	p.grants[code] = grant{
		nonce: q.Get("nonce"), challenge: q.Get("code_challenge"),
		redirectURI: q.Get("redirect_uri"), opts: opts,
	}
	p.mu.Unlock()
	return code, q.Get("state")
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.TokenRequests++
	p.mu.Unlock()
	if err := r.ParseForm(); err != nil {
		oauthError(w, formParse)
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != ClientID || secret != ClientSecret {
		oauthError(w, badClient)
		return
	}
	code := r.PostForm.Get("code")
	p.mu.Lock()
	g, found := p.grants[code]
	delete(p.grants, code)
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !found || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge ||
		r.PostForm.Get("redirect_uri") != g.redirectURI {
		oauthError(w, badGrant)
		return
	}
	resp := map[string]any{
		"access_token": "test-access-token",
		"token_type":   "Bearer",
		"expires_in":   int(tokenTTL.Seconds()),
	}
	if !g.opts.OmitIDToken {
		idToken, err := p.sign(g.nonce, g.opts)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		resp["id_token"] = idToken
	}
	writeJSON(w, http.StatusOK, resp)
}

func (p *Provider) sign(nonce string, opts TokenOptions) (string, error) {
	now := time.Now()
	claims := map[string]any{
		"iss":   p.Issuer(),
		"aud":   ClientID,
		"sub":   Subject,
		"nonce": nonce,
		"iat":   now.Unix(),
		"exp":   now.Add(tokenTTL).Unix(),
	}
	for k, v := range opts.Claims {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	var key jose.SigningKey
	switch opts.Alg {
	case "none":
		header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
		return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".", nil
	case string(jose.HS256):
		key = jose.SigningKey{Algorithm: jose.HS256, Key: []byte(ClientSecret)}
	default:
		signWith := p.key
		if opts.SigningKey != nil {
			signWith = opts.SigningKey
		}
		key = jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: signWith, KeyID: keyID}}
	}
	signer, err := jose.NewSigner(key, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return "", err
	}
	obj, err := signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return obj.CompactSerialize()
}

func oauthError(w http.ResponseWriter, code string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set(headerType, jsonType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
