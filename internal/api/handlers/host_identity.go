package handlers

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

// HostDNSZoneRecordLister lists the DNS zone records matched to a host;
// *db.DNSZoneRepository implements it.
type HostDNSZoneRecordLister interface {
	ListHostDNSRecords(ctx context.Context, hostID uuid.UUID) ([]*db.HostDNSRecord, error)
}

// basicIdentityInputs builds an IdentityInputs snapshot using only fields that
// live on the Host row itself, plus the DNS zone names, SNMP sysName and
// DNS-verified certificate names ListHosts batch-loads for each row — no joins against host_dns_records or
// certificates. hosts.hostname is passed as a PTR
// observation because that's the historical source (the DNS enricher was the
// sole writer before migration 027 added hostname_source). The quality filter
// (DNSNameIsUsable) still gates it, so garbage ISP PTR values are rejected
// correctly even if hostname_source is NULL.
//
// Use fullIdentityInputs when the caller has already fetched DNS records,
// cert subjects and SNMP data (e.g. GetHost).
func basicIdentityInputs(host *db.Host) services.IdentityInputs {
	in := services.IdentityInputs{
		IPAddress:  host.IPAddress.String(),
		CustomName: host.CustomName,
		MDNSName:   host.MDNSName,
		MDNSSeenAt: host.LastSeen,
	}
	if host.Hostname != nil && *host.Hostname != "" {
		in.PTRRecords = []services.PTRObservation{
			{Name: *host.Hostname, ObservedAt: host.LastSeen},
		}
	}
	if host.SNMPName != nil {
		setSNMPName(&in, &host.SNMPName.SysName, host.SNMPName.CollectedAt)
	}
	for _, name := range host.CertDNSNames {
		in.CertSubjects = append(in.CertSubjects, services.CertSubject{
			Name: name, ObservedAt: host.LastSeen, ForwardMatchesIP: true, Checked: true,
		})
	}
	if len(host.DNSZoneNames) > 0 {
		in.DNSZoneRecords = make([]services.DNSZoneObservation, 0, len(host.DNSZoneNames))
		for _, n := range host.DNSZoneNames {
			in.DNSZoneRecords = append(in.DNSZoneRecords, services.DNSZoneObservation{
				FQDN: n.FQDN, RecordType: n.RecordType, ZoneName: n.ZoneName, ObservedAt: n.LastSeen,
			})
		}
	}
	return in
}

// setSNMPName sets the SNMP name candidate, unless sysName is empty.
func setSNMPName(in *services.IdentityInputs, sysName *string, collectedAt time.Time) {
	if sysName == nil || *sysName == "" {
		return
	}
	in.SNMPSysName = sysName
	in.SNMPSeenAt = collectedAt
}

// identityRelations is the related-table data GetHost loads for a host's
// identity: its DNS lookups, DNS zone records, certificates and SNMP data.
type identityRelations struct {
	dnsRecords     []db.DNSRecord
	dnsZoneRecords []*db.HostDNSRecord
	certs          []*db.Certificate
	snmp           *db.HostSNMPData
}

// fullIdentityInputs layers the related-table data fetched by GetHost on top
// of basicIdentityInputs so the Identity tab can render every observed name
// candidate — including the unusable ones with explanations.
//
// Cert subjects match the host's IP when the lookup that runs after banner
// grabbing found them resolving to it (Certificate.DNSNames); GetHost does
// no live DNS. The other names appear in the candidate list as unusable,
// with the reason.
func fullIdentityInputs(host *db.Host, rel identityRelations) services.IdentityInputs {
	in := basicIdentityInputs(host)
	dnsRecords, snmp := rel.dnsRecords, rel.snmp

	if ptrs := ptrObservationsFromDNS(dnsRecords); len(ptrs) > 0 {
		// Replace the single hostname-as-PTR fallback from basicIdentityInputs
		// with the authoritative list from host_dns_records.
		in.PTRRecords = ptrs
	}

	if snmp != nil {
		setSNMPName(&in, snmp.SysName, snmp.CollectedAt)
	}

	if rel.dnsZoneRecords != nil {
		// The detail view's zone records are the authoritative set; they
		// replace any names batch-loaded onto the host row.
		in.DNSZoneRecords = dnsZoneObservations(rel.dnsZoneRecords)
	}

	in.CertSubjects = certSubjectsFromCerts(rel.certs)
	return in
}

// dnsZoneObservations converts a host's zone records to resolver input. The
// resolver keeps the forward types (A, AAAA, CNAME) and ignores the rest.
func dnsZoneObservations(records []*db.HostDNSRecord) []services.DNSZoneObservation {
	out := make([]services.DNSZoneObservation, 0, len(records))
	for _, r := range records {
		if r == nil || strings.TrimSpace(r.FQDN) == "" {
			continue
		}
		out = append(out, services.DNSZoneObservation{
			FQDN:       r.FQDN,
			RecordType: r.RecordType,
			ZoneName:   r.ZoneName,
			ObservedAt: r.LastSeen,
		})
	}
	return out
}

// ptrObservationsFromDNS extracts PTR records from the host's DNS record set.
// Non-PTR rows and PTR rows with empty values are skipped.
func ptrObservationsFromDNS(dnsRecords []db.DNSRecord) []services.PTRObservation {
	out := make([]services.PTRObservation, 0, len(dnsRecords))
	for i := range dnsRecords {
		r := dnsRecords[i]
		if r.RecordType != "PTR" || r.Value == "" {
			continue
		}
		out = append(out, services.PTRObservation{
			Name:       r.Value,
			ObservedAt: r.ResolvedAt,
		})
	}
	return out
}

// certSubjectsFromCerts flattens certs into subject entries, each name once
// (case ignored): first the names DNS resolves to the host (Certificate.
// DNSNames, in their stored order), then the rest, CN before SANs. A name is
// checked when its certificate's names have been looked up.
func certSubjectsFromCerts(certs []*db.Certificate) []services.CertSubject {
	out := make([]services.CertSubject, 0, len(certs))
	seen := make(map[string]bool)
	add := func(name, kind string, c *db.Certificate, resolves bool) {
		key := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, services.CertSubject{
			Name:             name,
			Kind:             kind,
			ObservedAt:       c.ScannedAt,
			ForwardMatchesIP: resolves,
			Checked:          c.DNSCheckedAt != nil,
		})
	}

	for _, c := range certs {
		if c == nil {
			continue
		}
		for _, name := range c.DNSNames {
			add(name, certNameKind(c, name), c, true)
		}
	}
	for _, c := range certs {
		if c == nil {
			continue
		}
		if c.SubjectCN != nil {
			add(*c.SubjectCN, "cn", c, false)
		}
		for _, san := range c.SANs {
			add(san, "san", c, false)
		}
	}
	return out
}

// certNameKind says whether name is the certificate's CN or one of its SANs.
func certNameKind(c *db.Certificate, name string) string {
	if c.SubjectCN != nil && strings.EqualFold(strings.TrimSuffix(*c.SubjectCN, "."), name) {
		return "cn"
	}
	return "san"
}

// toNameCandidateResponses converts resolver candidates to the API shape,
// converting zero-valued ObservedAt timestamps to nil so they serialize as
// omitted rather than "0001-01-01T00:00:00Z".
func toNameCandidateResponses(cs []services.NameCandidate) []NameCandidateResponse {
	out := make([]NameCandidateResponse, 0, len(cs))
	for _, c := range cs {
		r := NameCandidateResponse{
			Name:            c.Name,
			Source:          string(c.Source),
			Usable:          c.Usable,
			NotUsableReason: c.NotUsableReason,
		}
		if !c.ObservedAt.IsZero() {
			t := c.ObservedAt
			r.ObservedAt = &t
		}
		out = append(out, r)
	}
	return out
}

// resolveAndListCandidates builds the display_name / candidate list pair for
// a host given its related data, and writes them onto the response. Intended
// for the GET /hosts/{id} path where all identity-related tables are joined.
func (h *HostHandler) augmentWithFullIdentity(resp *HostResponse, host *db.Host, rel identityRelations) {
	inputs := fullIdentityInputs(host, rel)
	resolution := services.ResolveDisplayName(inputs, services.DefaultIdentityRankOrder)
	resp.DisplayName = resolution.Name
	resp.DisplayNameSource = string(resolution.Source)
	resp.NameCandidates = toNameCandidateResponses(services.ListNameCandidates(inputs))
}
