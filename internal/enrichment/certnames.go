// Package enrichment — DNS verification of TLS certificate names.
package enrichment

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// certNameLookupTimeout bounds one name's address lookup.
const certNameLookupTimeout = 5 * time.Second

// CertNameStore reads a host's certificates and records which of their
// names resolve to it; *db.BannerRepository implements it.
type CertNameStore interface {
	ListCertificates(ctx context.Context, hostID uuid.UUID) ([]*db.Certificate, error)
	SetCertificateDNSNames(ctx context.Context, ip string, c *db.Certificate, names []string) (bool, error)
}

// HostLookup resolves a name to its addresses; *net.Resolver implements it.
type HostLookup interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// CNAMELookup returns a name's canonical name; *net.Resolver implements it.
type CNAMELookup interface {
	LookupCNAME(ctx context.Context, host string) (string, error)
}

// CertNameVerifier looks up the CN and SANs of a host's certificates and
// records the names that resolve to the host's address. Such a name is the
// host's: it is on the certificate the host serves and DNS points it at the
// host, so it settles the host's display name.
type CertNameVerifier struct {
	store  CertNameStore
	hosts  HostLookup
	cnames CNAMELookup
	logger *slog.Logger
}

// NewCertNameVerifier returns a verifier that asks the system resolver.
// Lookups are live, not through the scanorama DNS cache: until its entry
// expires, the cache can hold addresses a name no longer has, which would
// record a wrong result.
func NewCertNameVerifier(store CertNameStore) *CertNameVerifier {
	return &CertNameVerifier{
		store: store, hosts: net.DefaultResolver, cnames: net.DefaultResolver, logger: slog.Default(),
	}
}

// WithLookups replaces the address and canonical-name lookups, for tests.
func (v *CertNameVerifier) WithLookups(hosts HostLookup, cnames CNAMELookup) *CertNameVerifier {
	v.hosts, v.cnames = hosts, cnames
	return v
}

// VerifyHost checks every certificate stored for the host at ip. A
// certificate whose lookups could not all be answered keeps its earlier
// result; a lookup that finds no records counts as an answer. A result is dropped
// when the host has left ip or a MAC conflict holds it by the time it is written.
func (v *CertNameVerifier) VerifyHost(ctx context.Context, hostID uuid.UUID, ip string) error {
	hostIP := net.ParseIP(ip)
	if hostIP == nil {
		return errors.New("cert names: invalid host address " + ip)
	}
	certs, err := v.store.ListCertificates(ctx, hostID)
	if err != nil {
		return err
	}
	dropped := false
	for _, c := range certs {
		if c == nil {
			continue
		}
		names, ok := v.resolvingNames(ctx, certNames(c), hostIP)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !ok {
			continue
		}
		updated, err := v.store.SetCertificateDNSNames(ctx, ip, c, names)
		if err != nil {
			return err
		}
		dropped = dropped || !updated
	}
	if dropped {
		// The next scan checks what is stored then.
		v.logger.Info("cert names: result dropped, the host moved or has a pending MAC conflict "+
			"or its certificate changed", "host_id", hostID, "ip", ip)
	}
	return nil
}

// resolvingNames returns the names whose addresses include hostIP, names
// that resolve directly before CNAME aliases. ok is false when a lookup
// failed without an answer, so the result would be incomplete.
func (v *CertNameVerifier) resolvingNames(ctx context.Context, names []string, hostIP net.IP) (
	resolving []string, ok bool,
) {
	var direct, aliases []string
	for _, name := range names {
		addrs, err := v.lookupHost(ctx, name)
		if err != nil {
			if !isNoSuchName(err) {
				v.logger.Debug("cert names: lookup failed", "name", name, "error", err)
				return nil, false
			}
			continue
		}
		if onlyLoopback(addrs) {
			// /etc/hosts maps the scanner's own name to 127.0.1.1 before
			// DNS is asked: no answer about the name in DNS.
			return nil, false
		}
		if !containsIP(addrs, hostIP) {
			continue
		}
		if v.isAlias(ctx, name) {
			aliases = append(aliases, name)
		} else {
			direct = append(direct, name)
		}
	}
	resolving = make([]string, 0, len(direct)+len(aliases))
	return append(append(resolving, direct...), aliases...), true
}

func (v *CertNameVerifier) lookupHost(ctx context.Context, name string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, certNameLookupTimeout)
	defer cancel()
	return v.hosts.LookupHost(ctx, name)
}

// isAlias reports whether name is a CNAME for another name.
func (v *CertNameVerifier) isAlias(ctx context.Context, name string) bool {
	canonical, err := v.cnames.LookupCNAME(ctx, name)
	if err != nil {
		return false
	}
	return !strings.EqualFold(strings.TrimSuffix(canonical, "."), name)
}

// isNoSuchName reports whether a lookup error says the name has no
// addresses, as opposed to a failure to get an answer.
func isNoSuchName(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// onlyLoopback reports whether addrs holds addresses, all of them loopback.
func onlyLoopback(addrs []string) bool {
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	return len(addrs) > 0
}

func containsIP(addrs []string, ip net.IP) bool {
	for _, a := range addrs {
		if parsed := net.ParseIP(a); parsed != nil && parsed.Equal(ip) {
			return true
		}
	}
	return false
}

// CertNameIsLookupable reports whether a certificate name is looked up in
// DNS: dot-separated labels of letters, digits, hyphens and underscores,
// case and a trailing dot ignored. That leaves out wildcards, IP addresses,
// CNs that are not DNS names, such as "Plex Media Server", and mDNS names
// (label.local), which are not DNS names either.
func CertNameIsLookupable(name string) bool {
	return isHostName(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), ".")))
}

// isHostName is CertNameIsLookupable for a lowercase name without a
// trailing dot.
func isHostName(name string) bool {
	if name == "" || net.ParseIP(name) != nil || StripMDNSSuffix(name) != name {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
				return false
			}
		}
	}
	return true
}

// certNames returns a certificate's DNS SANs followed by its legacy CN, each
// once (case ignored), in lowercase without a trailing dot.
func certNames(c *db.Certificate) []string {
	candidates := make([]string, 0, len(c.SANs)+1)
	candidates = append(candidates, c.SANs...)
	if c.SubjectCN != nil {
		candidates = append(candidates, *c.SubjectCN)
	}

	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, n := range candidates {
		name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(n), "."))
		if !isHostName(name) || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}
