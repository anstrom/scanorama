package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
)

const (
	oidcKeyAddress = "key address"
	oidcHTTPS      = "https"
	oidcHTTP       = "http"
)

// OIDCConnection is the latest provider check. Discovery can show that
// the provider has recovered after a discovery failure.
type OIDCConnection struct {
	CheckedAt time.Time
	Reason    string
	FullCheck bool

	discoveryFailed bool
}

// Connection returns a snapshot of the latest check without contacting the provider.
func (o *OIDC) Connection() OIDCConnection {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.connection
}

// TestConnection reads discovery and signing keys. It sends no credentials
// and uses the sign-in time budget and the caller's cancellation.
func (o *OIDC) TestConnection(ctx context.Context) OIDCConnection {
	checkCtx, cancel := context.WithTimeout(ctx, o.settings.SignInTimeout)
	defer cancel()
	client := *o.settings.HTTPClient
	client.Jar = nil
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client.Transport = limitedOIDCTransport{transport}
	provider, err := o.probeProvider(checkCtx, &client)
	return o.recordConnection(ctx, provider, err, true)
}

func (o *OIDC) probeProvider(ctx context.Context, client *http.Client) (*oidc.Provider, error) {
	issuer, err := url.Parse(o.settings.Issuer)
	if err != nil || !validOIDCProbeURL(issuer) || issuer.RawQuery != "" {
		return nil, &oidcDiagnostic{step: "issuer address"}
	}
	discoveryClient := *client
	discoveryClient.CheckRedirect = checkDiscoveryRedirect
	provider, err := o.discover(ctx, &discoveryClient)
	if err == nil {
		err = checkSigningKeys(ctx, client, provider)
	}
	if err == nil && !providerHasSignInEndpoints(provider) {
		err = &oidcDiagnostic{step: "sign-in addresses"}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return provider, &oidcDiagnostic{step: "connection timeout"}
	}
	return provider, err
}

func (o *OIDC) recordConnection(
	ctx context.Context, provider *oidc.Provider, err error, fullCheck bool,
) OIDCConnection {
	o.mu.Lock()
	defer o.mu.Unlock()
	if errors.Is(ctx.Err(), context.Canceled) {
		return o.connection
	}
	result := OIDCConnection{CheckedAt: o.now().UTC(), FullCheck: fullCheck}
	if err != nil {
		result.Reason = connectionReason(err)
		result.discoveryFailed = provider == nil
	} else if o.verifier == nil {
		o.installProvider(ctx, provider)
	}
	// Discovery can clear a discovery failure, but cannot check the keys.
	if fullCheck || !o.connection.FullCheck || (err == nil && o.connection.discoveryFailed) {
		o.connection = result
	}
	return result
}

func connectionReason(err error) string {
	var diagnostic *oidcDiagnostic
	if !errors.As(err, &diagnostic) {
		return "The provider could not be reached."
	}
	switch diagnostic.step {
	case "issuer address":
		return "The issuer address is invalid."
	case "connection timeout":
		return "The provider did not answer in time."
	case "oidc discovery: issuer mismatch":
		return "The provider reported a different issuer."
	case "oidc discovery":
		return providerAnswerReason("discovery document", diagnostic.status)
	case "sign-in addresses":
		return "The discovery document is missing valid sign-in addresses."
	case oidcKeyAddress:
		return "The provider did not specify a valid signing key address."
	case "empty keys":
		return "The provider did not return any supported public signing keys."
	case oidcKeyFetch:
		return providerAnswerReason("signing keys", diagnostic.status)
	default:
		return "The provider could not be reached."
	}
}

func providerAnswerReason(document string, status int) string {
	switch status {
	case 0:
		return "No answer for the " + document + "."
	case http.StatusOK:
		return "The " + document + " could not be read."
	default:
		return "The " + document + " request returned HTTP " + strconv.Itoa(status) + "."
	}
}

// checkSigningKeys reads the provider's advertised JWKS. Its client does not
// send credentials or follow redirects.
func checkSigningKeys(ctx context.Context, client *http.Client, provider *oidc.Provider) error {
	var metadata struct {
		KeysURL string `json:"jwks_uri"`
	}
	if provider.Claims(&metadata) != nil {
		return &oidcDiagnostic{step: oidcKeyAddress}
	}
	keysURL, err := url.Parse(metadata.KeysURL)
	if err != nil || !validOIDCProbeURL(keysURL) {
		return &oidcDiagnostic{step: oidcKeyAddress}
	}
	diagnostic := &oidcDiagnostic{step: oidcKeyFetch}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, keysURL.String(), http.NoBody)
	if err != nil {
		return diagnostic
	}
	resp, err := client.Do(req)
	if err != nil {
		return diagnostic
	}
	defer func() { _ = resp.Body.Close() }()
	diagnostic.status = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		return diagnostic
	}
	var keys jose.JSONWebKeySet
	body, err := io.ReadAll(resp.Body)
	if err != nil || json.Unmarshal(body, &keys) != nil {
		return diagnostic
	}
	for i := range keys.Keys {
		if isOIDCSigningKey(&keys.Keys[i]) {
			return nil
		}
	}
	return &oidcDiagnostic{step: "empty keys"}
}

func isOIDCSigningKey(key *jose.JSONWebKey) bool {
	if !key.IsPublic() || !key.Valid() || key.Use != "" && key.Use != "sig" ||
		key.Algorithm != "" && !slices.Contains(oidcSigningAlgs, key.Algorithm) {
		return false
	}
	switch key.Key.(type) {
	case *rsa.PublicKey, *ecdsa.PublicKey:
		return true
	default:
		return false
	}
}

func validOIDCProbeURL(address *url.URL) bool {
	host := address.Hostname()
	if host == "" || address.User != nil || address.Fragment != "" {
		return false
	}
	return address.Scheme == oidcHTTPS || (address.Scheme == oidcHTTP &&
		(strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()))
}

func checkDiscoveryRedirect(req *http.Request, via []*http.Request) error {
	const maxDiscoveryRedirects = 3
	from, to := via[0].URL, req.URL
	if len(via) > maxDiscoveryRedirects || !validOIDCProbeURL(to) || to.Scheme != from.Scheme ||
		!strings.EqualFold(to.Hostname(), from.Hostname()) || oidcURLPort(to) != oidcURLPort(from) {
		return http.ErrUseLastResponse
	}
	return nil
}

func oidcURLPort(address *url.URL) string {
	if port := address.Port(); port != "" {
		return port
	}
	if address.Scheme == oidcHTTPS {
		return "443"
	}
	return "80"
}

func providerHasSignInEndpoints(provider *oidc.Provider) bool {
	endpoints := provider.Endpoint()
	for _, raw := range []string{endpoints.AuthURL, endpoints.TokenURL} {
		address, err := url.Parse(raw)
		if err != nil || address.Host == "" || address.User != nil ||
			(address.Scheme != oidcHTTPS && address.Scheme != oidcHTTP) {
			return false
		}
	}
	return true
}

// Keep provider responses bounded, including go-oidc's discovery read.
type limitedOIDCTransport struct{ http.RoundTripper }

func (t limitedOIDCTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	const maxProviderResponseBytes = 1 << 20
	resp, err := t.RoundTripper.RoundTrip(req)
	if resp != nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, maxProviderResponseBytes)
	}
	return resp, err
}
