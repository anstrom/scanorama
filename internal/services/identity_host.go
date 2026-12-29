package services

import (
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

// HostIdentityInputs builds an IdentityInputs snapshot using only fields that
// live on the Host row itself, plus the PTR names, DNS zone names, SNMP sysName
// and DNS-verified certificate names the host repository batch-loads for lists.
//
// Those are not set on a single host. A caller that has fetched its DNS
// records, certificates and SNMP data, such as the GetHost handler, adds them
// to the result.
func HostIdentityInputs(host *db.Host) IdentityInputs {
	in := IdentityInputs{
		Floating:   host.IsVIP,
		IPAddress:  host.IPAddress.String(),
		CustomName: host.CustomName,
		MDNSName:   host.MDNSName,
		MDNSSeenAt: host.LastSeen,

		Hostname:       host.Hostname,
		HostnameSeenAt: host.LastSeen,
	}
	if host.HostnameSource != nil {
		in.HostnameSource = Source(*host.HostnameSource)
	}
	for _, name := range host.PTRNames {
		in.PTRRecords = append(in.PTRRecords, PTRObservation{Name: name, ObservedAt: host.LastSeen})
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
