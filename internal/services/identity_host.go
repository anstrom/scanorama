package services

import (
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

// HostIdentityInputs builds an IdentityInputs snapshot using only fields that
// live on the Host row itself, plus the DNS zone names, SNMP sysName and
// DNS-verified certificate names the host repository batch-loads for lists: no
// joins against host_dns_records or certificates. hosts.hostname is passed as
// a PTR observation because that's the historical source (the DNS enricher was
// the sole writer before migration 027 added hostname_source). The quality
// filter (DNSNameIsUsable) still gates it, so garbage ISP PTR values are
// rejected correctly even if hostname_source is NULL.
//
// A caller that has fetched DNS records, cert subjects and SNMP data, such as
// the GetHost handler, adds them to the result.
func HostIdentityInputs(host *db.Host) IdentityInputs {
	in := IdentityInputs{
		IPAddress:  host.IPAddress.String(),
		CustomName: host.CustomName,
		MDNSName:   host.MDNSName,
		MDNSSeenAt: host.LastSeen,
	}
	if host.Hostname != nil && *host.Hostname != "" {
		in.PTRRecords = []PTRObservation{
			{Name: *host.Hostname, ObservedAt: host.LastSeen},
		}
	}
	if host.SNMPName != nil {
		in.SetSNMPName(&host.SNMPName.SysName, host.SNMPName.CollectedAt)
	}
	for _, name := range host.CertDNSNames {
		in.CertSubjects = append(in.CertSubjects, CertSubject{
			Name: name, ObservedAt: host.LastSeen, ForwardMatchesIP: true, Checked: true,
		})
	}
	if len(host.DNSZoneNames) > 0 {
		in.DNSZoneRecords = make([]DNSZoneObservation, 0, len(host.DNSZoneNames))
		for _, n := range host.DNSZoneNames {
			in.DNSZoneRecords = append(in.DNSZoneRecords, DNSZoneObservation{
				FQDN: n.FQDN, RecordType: n.RecordType, ZoneName: n.ZoneName, ObservedAt: n.LastSeen,
			})
		}
	}
	return in
}

// SetSNMPName sets the SNMP name candidate, unless sysName is empty.
func (in *IdentityInputs) SetSNMPName(sysName *string, collectedAt time.Time) {
	if sysName == nil || *sysName == "" {
		return
	}
	in.SNMPSysName = sysName
	in.SNMPSeenAt = collectedAt
}
