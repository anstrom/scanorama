package probe

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// HTTPRequest declares one fixed GET on the checked TCP listener. Path may
// include a fixed query string.
type HTTPRequest struct {
	Port uint16
	TLS  bool
	Path string
}

func (r HTTPRequest) valid() bool {
	u, err := url.ParseRequestURI(r.Path)
	return r.Port != 0 && err == nil && u.Path != "" && strings.HasPrefix(u.Path, "/") &&
		!strings.HasPrefix(r.Path, "//") && u.Host == "" && u.Scheme == ""
}

const maxHTTPReply = 32 << 10

var errHTTPForbidden = errors.New("device declined the information request")

func exchangeHTTP(ctx context.Context, endpoint netip.AddrPort, spec HTTPRequest) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok || endpoint.Port() == 0 || !unicastIPv4(endpoint.Addr(), nil) {
		return nil, errors.New("invalid HTTP exchange")
	}
	scheme := "http"
	if spec.TLS {
		scheme = "https"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+endpoint.String()+spec.Path, http.NoBody)
	if err != nil {
		return nil, err
	}
	transport := http.Transport{
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: maxHTTPReply,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", endpoint.String())
		},
	}
	if spec.TLS {
		transport.TLSClientConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			// The device's own certificate is expected. The reply is inventory evidence only.
			InsecureSkipVerify: true, //nolint:gosec // nosemgrep
		}
	}
	// A single direct exchange uses no proxy, redirects, cookies or reused connection.
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusForbidden {
		return nil, errHTTPForbidden
	}
	if res.StatusCode != http.StatusOK || res.ContentLength > maxHTTPReply {
		return nil, errors.New("unexpected HTTP information reply")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxHTTPReply+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxHTTPReply {
		return nil, errors.New("invalid HTTP information body")
	}
	return data, nil
}
