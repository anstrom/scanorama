package services

import (
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

// OtherName keeps the spelling of the highest-ranked usable candidate.
type OtherName struct {
	Name    string   `json:"name" validate:"required"`
	Sources []string `json:"sources" validate:"required"`
}

// OtherHostNames walks sources before addresses so the ranking applies to
// the whole device. Each candidate is checked against its own address.
func OtherHostNames(host *db.Host, display string, order []string) []OtherName {
	members := []*db.Host{host}
	if host.Device != nil {
		members = host.Device.Members
	}
	names := make([]OtherName, 0)
	index := make(map[string]int)
	key := func(name string) string { return strings.ToLower(strings.TrimSuffix(name, ".")) }
	shown := key(display)
	add := func(name string, source Source) {
		k := key(name)
		if k == "" || k == shown {
			return
		}
		i, exists := index[k]
		if !exists {
			index[k] = len(names)
			names = append(names, OtherName{Name: name, Sources: []string{string(source)}})
		} else if !slices.Contains(names[i].Sources, string(source)) {
			names[i].Sources = append(names[i].Sources, string(source))
		}
	}
	inputs := make([]IdentityInputs, len(members))
	for i, member := range members {
		inputs[i] = HostIdentityInputs(member)
		if name, ok := trimmedCustomName(member.CustomName); ok {
			add(name, SourceCustom)
		}
	}
	for _, source := range rankedSources(order) {
		for i := range inputs {
			for _, candidate := range candidatesFrom(inputs[i], source) {
				if candidate.Usable {
					add(candidate.Name, candidate.Source)
				}
			}
		}
	}
	return names
}

// HostIdentityInputs builds an IdentityInputs snapshot using only fields that
// live on the Host row itself, plus the PTR names, DNS zone names, SNMP sysName
// and DNS-verified certificate names the host repository batch-loads for lists.
//
// Those are not set on a single host. A caller that has fetched its DNS
// records, certificates and SNMP data, such as the GetHost handler, adds them
// to the result.
func HostIdentityInputs(host *db.Host) IdentityInputs {
	in := IdentityInputs{
		Floating:           host.IsVIP,
		IPAddress:          host.IPAddress.String(),
		CustomName:         host.CustomName,
		MDNSName:           host.MDNSName,
		MDNSSeenAt:         host.LastSeen,
		DeviceReportedName: host.DeviceReportedName,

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
