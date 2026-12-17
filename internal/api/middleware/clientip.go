package middleware

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
)

const (
	headerForwardedFor = "X-Forwarded-For"
	headerRealIP       = "X-Real-IP"
	bitsPerByte        = 8
)

// clientIPKey is the context key for the resolved client IP.
type clientIPKey struct{}

// TrustedProxies is the set of networks whose X-Forwarded-For and X-Real-IP
// headers are honored. The zero value, and a nil pointer, trust nobody.
type TrustedProxies struct {
	nets []*net.IPNet
}

// ParseTrustedProxies parses CIDR blocks or bare IP addresses into a
// TrustedProxies set. A bare address trusts that single host.
func ParseTrustedProxies(entries []string) (*TrustedProxies, error) {
	tp := &TrustedProxies{nets: make([]*net.IPNet, 0, len(entries))}
	for _, entry := range entries {
		n, err := parseProxyEntry(entry)
		if err != nil {
			return nil, err
		}
		tp.nets = append(tp.nets, n)
	}
	return tp, nil
}

// parseProxyEntry parses one trusted-proxy entry: a CIDR block or a bare IP.
func parseProxyEntry(entry string) (*net.IPNet, error) {
	entry = strings.TrimSpace(entry)
	if strings.Contains(entry, "/") {
		_, n, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy %q: %w", entry, err)
		}
		return n, nil
	}
	ip := net.ParseIP(entry)
	if ip == nil {
		return nil, fmt.Errorf("invalid trusted proxy %q: not an IP address or CIDR block", entry)
	}
	if v4 := ip.To4(); v4 != nil {
		return &net.IPNet{IP: v4, Mask: net.CIDRMask(net.IPv4len*bitsPerByte, net.IPv4len*bitsPerByte)}, nil
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(net.IPv6len*bitsPerByte, net.IPv6len*bitsPerByte)}, nil
}

// contains reports whether ip is inside one of the trusted networks.
func (t *TrustedProxies) contains(ip net.IP) bool {
	if t == nil || ip == nil {
		return false
	}
	for _, n := range t.nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP resolves the client IP once per request and stores it in the
// request context, where the rate limiter and the log lines read it.
// Forwarded headers are honored only when the direct peer is a trusted proxy.
func ClientIP(trusted *TrustedProxies) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := resolveClientIP(r, trusted)
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientIPKey{}, ip)))
		})
	}
}

// ClientIPFromRequest returns the client IP that ClientIP stored, or the
// direct peer's address when the request did not pass through ClientIP.
func ClientIPFromRequest(r *http.Request) string {
	if ip, ok := r.Context().Value(clientIPKey{}).(string); ok && ip != "" {
		return ip
	}
	return resolveClientIP(r, nil)
}

// getClientIP is the package-internal name for ClientIPFromRequest.
func getClientIP(r *http.Request) string {
	return ClientIPFromRequest(r)
}

// resolveClientIP derives the client IP. A request from an untrusted peer is
// keyed by its RemoteAddr whatever headers it sends. From a trusted proxy,
// X-Forwarded-For wins over X-Real-IP.
func resolveClientIP(r *http.Request, trusted *TrustedProxies) string {
	peer := parseHostIP(r.RemoteAddr)
	if peer == nil {
		return unknownValue
	}
	if !trusted.contains(peer) {
		return peer.String()
	}
	if ip := forwardedForClient(r.Header.Values(headerForwardedFor), trusted); ip != nil {
		return ip.String()
	}
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get(headerRealIP))); ip != nil {
		return ip.String()
	}
	return peer.String()
}

// forwardedForClient walks the X-Forwarded-For chain from the right, the end
// the trusted proxies wrote, and returns the first address that is not itself
// a trusted proxy. The left end is whatever the client sent, so it is never
// taken on its own word. When every hop is trusted, the leftmost one is the
// client. A malformed entry ends the walk: nothing to its left is reliable.
func forwardedForClient(values []string, trusted *TrustedProxies) net.IP {
	hops := make([]string, 0, len(values))
	for _, v := range values {
		hops = append(hops, strings.Split(v, ",")...)
	}

	var candidate net.IP
	for i := len(hops) - 1; i >= 0; i-- {
		ip := parseHostIP(strings.TrimSpace(hops[i]))
		if ip == nil {
			break
		}
		candidate = ip
		if !trusted.contains(ip) {
			break
		}
	}
	return candidate
}

// parseHostIP parses an address that may carry a port ("1.2.3.4:80",
// "[::1]:80") or be a bare IP ("1.2.3.4", "::1"). An IPv6 zone
// ("fe80::1%en0") is dropped.
func parseHostIP(addr string) net.IP {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	addr = strings.Trim(addr, "[]")
	if i := strings.IndexByte(addr, '%'); i >= 0 {
		addr = addr[:i]
	}
	return net.ParseIP(addr)
}
