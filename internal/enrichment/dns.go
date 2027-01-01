// Package enrichment provides post-scan host enrichment: reverse DNS lookup,
// DNS record collection, and related operations.
package enrichment

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
)

// netLookups is the subset of *net.Resolver used by forwardRecords. It allows
// tests to inject a fake resolver without starting a real DNS server.
type netLookups interface {
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupMX(ctx context.Context, host string) ([]*net.MX, error)
	LookupTXT(ctx context.Context, host string) ([]string, error)
	LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error)
}

// DNSEnricher enriches hosts with DNS records collected after discovery or scanning.
//
// It performs:
//   - A PTR (reverse) lookup for the host IP to discover its hostname.
//   - hosts.hostname follows that name when it came from a PTR record or is not set.
//   - Forward A/AAAA lookups on the discovered hostname.
//   - TXT and MX record collection on the discovered hostname.
//
// Positive results replace the previous records in host_dns_records.
type DNSEnricher struct {
	resolver    *internaldns.Resolver
	netResolver netLookups
	dnsRepo     *db.DNSRepository
	hostRepo    *db.HostRepository
	logger      *slog.Logger
}

// NewDNSEnricher creates a DNSEnricher.
func NewDNSEnricher(
	resolver *internaldns.Resolver,
	dnsRepo *db.DNSRepository,
	hostRepo *db.HostRepository,
) *DNSEnricher {
	return &DNSEnricher{
		resolver:    resolver,
		netResolver: net.DefaultResolver,
		dnsRepo:     dnsRepo,
		hostRepo:    hostRepo,
		logger:      slog.Default(),
	}
}

// WithNetResolver overrides the net.Resolver used for CNAME, MX, TXT, and SRV
// lookups. The primary use-case is unit tests.
func (e *DNSEnricher) WithNetResolver(r netLookups) *DNSEnricher {
	e.netResolver = r
	return e
}

// EnrichHost performs DNS enrichment for a single host. ctx should carry a
// suitable deadline (the caller is responsible for timeout management).
// An empty answer can use names retained for the current address period.
func (e *DNSEnricher) EnrichHost(ctx context.Context, host *db.Host) error {
	ip := host.IPAddress.String()

	hostname, keep, err := e.ptrName(ctx, host)
	if keep {
		return err
	}
	// The PTR record keeps the name as resolved; the hostname drops .local.
	if !e.updateHostname(ctx, host, StripMDNSSuffix(hostname)) {
		return nil
	}

	var records []db.DNSRecord
	// Forward lookups only make sense if we have a resolved hostname.
	if hostname != "" {
		records = append(records, db.DNSRecord{
			RecordType: "PTR",
			Value:      hostname,
		})
		records = append(records, e.forwardRecords(ctx, host.ID, hostname)...)
	}

	written, err := e.dnsRepo.UpsertDNSRecords(ctx, host.ID, host.IPAddress, records)
	if err != nil {
		return err
	}
	if !written {
		e.logger.Debug("enrichment: host moved or has a pending MAC conflict, records dropped",
			"host_id", host.ID, "ip", ip)
	}
	return nil
}

// EnrichHosts runs EnrichHost for each host in the slice. Errors from
// individual hosts are logged but do not abort the remaining enrichments.
func (e *DNSEnricher) EnrichHosts(ctx context.Context, hosts []*db.Host) {
	for _, h := range hosts {
		if ctx.Err() != nil {
			return
		}
		// Per-host timeout so one slow host can't block the whole batch.
		hCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if err := e.EnrichHost(hCtx, h); err != nil {
			e.logger.Warn("enrichment: DNS enrichment failed",
				"ip", h.IPAddress.String(), "error", err)
		}
		cancel()
	}
}

// ptrName returns the name in the PTR record of the host's address. The keep
// result tells EnrichHost to leave the stored name and records alone.
//
// When the address has several PTR records, matchingName picks one, the same
// whatever order DNS returns them in.
//
// Check cached answers against retained evidence before using them. A scan may
// have read a newer name during the negative cache interval.
func (e *DNSEnricher) ptrName(ctx context.Context, host *db.Host) (name string, keep bool, err error) {
	ip, current := host.IPAddress.String(), ptrHostname(host)
	runCheck(ctx, CheckDNS, 0, checkAsked, "")
	names, fromCache, err := e.resolver.LookupAddrNames(ctx, ip)
	name = matchingName(names, current)
	if fromCache && (err == nil || errors.Is(err, internaldns.ErrNoRecords)) {
		kept, checkErr := e.hostRepo.EligibleReverseNames(ctx, host.ID, host.IPAddress)
		if checkErr != nil {
			return "", true, checkErr
		}
		if err == nil && slices.Contains(kept, name) && matchesPTRHostname(name, current) {
			runNameCheck(ctx, CheckDNS, name)
			return name, false, nil
		}
		if errors.Is(err, internaldns.ErrNoRecords) && matchesPTRHostname(matchingName(kept, current), current) {
			return retainedPTR(host, kept)
		}
		names, err = e.resolver.LookupAddrLive(ctx, ip)
		name = matchingName(names, current)
	}
	if err == nil {
		runNameCheck(ctx, CheckDNS, name)
	}
	empty := errors.Is(err, internaldns.ErrNoRecords)
	if err != nil && !empty {
		e.logger.Debug("enrichment: PTR lookup failed", "ip", ip, "error", err)
		return e.unnamedPTRAfterFailure(ctx, host)
	}
	kept, checkErr := e.hostRepo.EligibleReverseNames(ctx, host.ID, host.IPAddress)
	if checkErr != nil {
		return "", true, checkErr
	}
	if empty {
		return retainedPTR(host, kept)
	}
	// A live lookup can also cross a transfer or share an in-flight result
	// with another caller. Write only names the current period owns.
	return name, !slices.Contains(kept, name), nil
}

// A transient failure can leave an eligible name for a still-unnamed host.
// Preserve existing names and records when the failed lookup offers no update.
func (e *DNSEnricher) unnamedPTRAfterFailure(ctx context.Context, host *db.Host) (name string, keep bool, err error) {
	if host.Hostname != nil && *host.Hostname != "" {
		return "", true, nil
	}
	kept, err := e.hostRepo.EligibleReverseNames(ctx, host.ID, host.IPAddress)
	return matchingName(kept, ""), len(kept) == 0 || err != nil, err
}

func matchesPTRHostname(name, current string) bool {
	return current == "" || StripMDNSSuffix(name) == current
}

// retainedPTR picks the kept name for a host whose address has no PTR record now.
// It replaces a PTR hostname that the kept names do not confirm.
func retainedPTR(host *db.Host, names []string) (name string, keep bool, err error) {
	current := ptrHostname(host)
	if len(names) == 0 {
		return "", false, nil
	}
	if current == "" && host.Hostname != nil && *host.Hostname != "" {
		return "", true, nil // another source named the host
	}
	name = matchingName(names, current)
	return name, current != "" && StripMDNSSuffix(name) == current, nil
}

// matchingName returns the name that gives the hostname current, else the first
// in comparePTRNames order, or "" without names. It leaves names as it is: the
// resolver shares the slice between concurrent callers.
func matchingName(names []string, current string) string {
	if len(names) == 0 {
		return ""
	}
	sorted := slices.SortedFunc(slices.Values(names), comparePTRNames)
	for _, name := range sorted {
		if StripMDNSSuffix(name) == current {
			return name
		}
	}
	return sorted[0]
}

// comparePTRNames orders names without regard to case, as DNS does. Names that
// differ only in case are ordered by their bytes.
func comparePTRNames(a, b string) int {
	return cmp.Or(cmp.Compare(strings.ToLower(a), strings.ToLower(b)), cmp.Compare(a, b))
}

// ptrHostname returns the host's hostname if it came from a PTR record.
func ptrHostname(host *db.Host) string {
	if host.Hostname == nil || host.HostnameSource == nil || *host.HostnameSource != db.HostnameSourcePTR {
		return ""
	}
	return *host.Hostname
}

// updateHostname makes hosts.hostname follow the PTR name, "" for none. Names
// from other sources stay; see db.HostRepository.SetPTRHostname. It returns
// false if the host moved, was renamed or has a pending MAC conflict. A write failure is only logged.
func (e *DNSEnricher) updateHostname(ctx context.Context, host *db.Host, ptrName string) bool {
	current, err := e.hostRepo.SetPTRHostname(ctx, host, ptrName)
	if err != nil {
		e.logger.Warn("enrichment: failed to write PTR hostname",
			"host_id", host.ID, "hostname", ptrName, "error", err)
		return true
	}
	if !current {
		e.logger.Debug("enrichment: host changed or has a pending MAC conflict, answer dropped",
			"host_id", host.ID, "ptr_name", ptrName)
	}
	return current
}

// forwardRecords collects A, AAAA, CNAME, MX, TXT, and SRV records for the given hostname.
func (e *DNSEnricher) forwardRecords(ctx context.Context, hostID uuid.UUID, hostname string) []db.DNSRecord {
	var records []db.DNSRecord

	// A / AAAA — use the cached resolver for deduplication across concurrent enrichments.
	addrs, err := e.resolver.LookupHost(ctx, hostname)
	if err == nil {
		for _, addr := range addrs {
			rtype := "A"
			if strings.Contains(addr, ":") {
				rtype = "AAAA"
			}
			records = append(records, db.DNSRecord{
				HostID:     hostID,
				RecordType: rtype,
				Value:      addr,
			})
		}
	}

	// CNAME — the canonical name; omit if it equals the query name (no alias).
	cname, err := e.netResolver.LookupCNAME(ctx, hostname)
	if err == nil {
		cname = strings.TrimSuffix(cname, ".")
		if cname != "" && cname != hostname {
			records = append(records, db.DNSRecord{
				HostID:     hostID,
				RecordType: "CNAME",
				Value:      cname,
			})
		}
	}

	// MX
	mxRecords, err := e.netResolver.LookupMX(ctx, hostname)
	if err == nil {
		for _, mx := range mxRecords {
			records = append(records, db.DNSRecord{
				HostID:     hostID,
				RecordType: "MX",
				Value:      strings.TrimSuffix(mx.Host, "."),
			})
		}
	}

	// TXT
	txts, err := e.netResolver.LookupTXT(ctx, hostname)
	if err == nil {
		for _, txt := range txts {
			records = append(records, db.DNSRecord{
				HostID:     hostID,
				RecordType: "TXT",
				Value:      txt,
			})
		}
	}

	// SRV — probe well-known service prefixes. We deliberately skip "service"
	// and "proto" discovery; the goal is best-effort population for common services.
	//
	// net.Resolver.LookupSRV prepends underscores automatically, so the service
	// and proto values must NOT include a leading underscore.
	srvServices := []struct{ service, proto string }{
		{serviceHTTP, srvProtoTCP},
		{serviceHTTPS, srvProtoTCP},
		{serviceSMTP, srvProtoTCP},
		{serviceIMAP, srvProtoTCP},
		{"imaps", srvProtoTCP},
		{"ldap", srvProtoTCP},
		{"ldaps", srvProtoTCP},
		{"xmpp-client", srvProtoTCP},
		{"xmpp-server", srvProtoTCP},
	}
	for _, s := range srvServices {
		_, addrs, err := e.netResolver.LookupSRV(ctx, s.service, s.proto, hostname)
		if err != nil {
			continue
		}
		for _, srv := range addrs {
			records = append(records, db.DNSRecord{
				HostID:     hostID,
				RecordType: "SRV",
				Value: fmt.Sprintf("_%s._%s.%s %d %d %d",
					s.service, s.proto, strings.TrimSuffix(srv.Target, "."),
					srv.Priority, srv.Weight, srv.Port),
			})
		}
	}

	return records
}
