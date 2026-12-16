package services

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
)

// ErrLinkLocalWebhookAddress refuses a webhook or alert target in a
// link-local range (169.254.0.0/16, fe80::/10). That covers the cloud metadata
// service at 169.254.169.254, which a webhook could otherwise read from inside
// the host's network. Loopback and private ranges stay allowed: Scanorama is a
// self-hosted LAN tool and receivers often live on the same network.
var ErrLinkLocalWebhookAddress = errors.New("link-local addresses (such as 169.254.169.254) are not allowed")

// isLinkLocalHost reports whether host is a literal link-local unicast or
// multicast address. Zoned IPv6 (fe80::1%eth0) and IPv4-mapped IPv6
// (::ffff:169.254.169.254) forms count; a host name does not.
func isLinkLocalHost(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast()
}

// CheckWebhookURLAddress refuses a URL whose host is a literal link-local IP.
// A host name is not resolved here, since what it resolves to can change; the
// delivery client checks every address it actually connects to.
func CheckWebhookURLAddress(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if isLinkLocalHost(u.Hostname()) {
		return fmt.Errorf("url host %s: %w", u.Hostname(), ErrLinkLocalWebhookAddress)
	}
	return nil
}

// refuseLinkLocalDial is a net.Dialer Control hook. It runs once the address
// is resolved and before the connection is made, so a host name or redirect
// that leads to a link-local address is refused without sending anything.
func refuseLinkLocalDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if isLinkLocalHost(host) {
		return fmt.Errorf("connect to %s: %w", host, ErrLinkLocalWebhookAddress)
	}
	return nil
}

// refuseLinkLocalProxy wraps a transport's Proxy function. Through a proxy the
// dialer only sees the proxy's address, so a target URL with a literal
// link-local host is refused here. A host name the proxy resolves to a
// link-local address is the proxy's to block.
func refuseLinkLocalProxy(proxy func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if isLinkLocalHost(req.URL.Hostname()) {
			return nil, fmt.Errorf("url host %s: %w", req.URL.Hostname(), ErrLinkLocalWebhookAddress)
		}
		if proxy == nil {
			return nil, nil
		}
		return proxy(req)
	}
}

// newWebhookClient returns the HTTP client for webhook and alert deliveries:
// the default transport with a dialer that refuses link-local addresses and a
// proxy hook that refuses link-local targets.
func newWebhookClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Control: refuseLinkLocalDial}).DialContext
	transport.Proxy = refuseLinkLocalProxy(transport.Proxy)
	return &http.Client{Timeout: webhookClientTimeout, Transport: transport}
}
