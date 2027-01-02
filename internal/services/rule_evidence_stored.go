package services

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/structured"
)

const (
	// ruleEvidenceScope is the one inventory that all stored hosts belong to.
	ruleEvidenceScope = "local"

	mdnsDeviceSource  = "mdns.device"
	mdnsServiceSource = "mdns.service"
	mdnsServiceType   = "type"
)

// ruleInventory is the part of db.HostRepository that rules read.
type ruleInventory interface {
	ListHostIDsAfter(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error)
	NamedEvidence(ctx context.Context, ids []uuid.UUID, at time.Time) (map[uuid.UUID]*db.NamedEvidence, error)
}

type storedRuleEvidence struct{ hosts ruleInventory }

// NewRuleEvidenceReader reads the evidence that db.HostRepository.HostEvidence
// finds eligible. Display names and aliases are only for contribution checks.
func NewRuleEvidenceReader(hosts ruleInventory) RuleEvidenceReader {
	return storedRuleEvidence{hosts: hosts}
}

func (s storedRuleEvidence) HostIDs(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	return s.hosts.ListHostIDsAfter(ctx, after, limit)
}

func (s storedRuleEvidence) RuleEvidence(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]HostRuleEvidence, error) {
	hosts, err := s.hosts.NamedEvidence(ctx, ids, at)
	if err != nil {
		return nil, fmt.Errorf("load host evidence: %w", err)
	}
	out := make(map[uuid.UUID]HostRuleEvidence, len(hosts))
	for id, stored := range hosts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out[id] = HostRuleEvidence{
			Observations: ruleObservations(id, stored.HostEvidence),
			Period:       stored.Period,
			Names:        append(storedHostNames(stored.Host), stored.Aliases...),
			UserDecided:  devicetype.UserDecided(stored.Source),
		}
	}
	return out, nil
}

// ruleObservations keeps every listener, read, certificate and reply apart, so
// the values of two reads are never taken for one. What no rule can match is
// left out.
func ruleObservations(id uuid.UUID, host *db.HostEvidence) []evidencerules.Observation {
	// Leave room for mDNS, the OS detection, SNMP and the adapter.
	const hostReads = 4
	hostID := id.String()
	observations := make([]evidencerules.Observation, 0,
		len(host.Listeners)+len(host.Reads)+len(host.Certificates)+len(host.Replies)+len(host.ReverseNames)+hostReads)
	add := func(from *db.EvidenceEndpoint, o evidencerules.Observation) {
		if len(o.Signals) == 0 {
			return
		}
		o.ID = fmt.Sprintf("%s-%d", from.Source, len(observations))
		o.Subject = identity.Subject{
			Scope: ruleEvidenceScope, HostID: hostID,
			Address: from.Address, Transport: from.Transport, Port: from.Port,
		}
		o.ObservedAt, o.Source = from.ObservedAt.UTC(), from.Source
		observations = append(observations, o)
	}
	for i := range host.Listeners {
		port := &host.Listeners[i]
		add(&port.EvidenceEndpoint, evidencerules.Observation{Signals: listenerSignals(port)})
	}
	for i := range host.Reads {
		add(&host.Reads[i].EvidenceEndpoint, readObservation(host.Reads[i]))
	}
	for _, cert := range host.Certificates {
		signals := make(evidencerules.Signals)
		signals.AddCertificateNames(cert.SubjectCN, cert.SANs)
		add(&cert.EvidenceEndpoint, evidencerules.Observation{Signals: signals})
	}
	for i := range host.Replies {
		reply := &host.Replies[i]
		add(&db.EvidenceEndpoint{
			Source: reply.Source, Address: reply.Target.Endpoint.Addr().String(), ObservedAt: reply.ObservedAt,
		}, evidencerules.Observation{Signals: replySignals(reply)})
	}
	addHostReads(host, add)
	return observations
}

// The SNMP port determines eligibility in the repository. Like the OS,
// its description and OID describe the host as a whole.
func addHostReads(host *db.HostEvidence, add func(*db.EvidenceEndpoint, evidencerules.Observation)) {
	emit := func(source string, at time.Time, signals evidencerules.Signals) {
		if at.IsZero() || host.Address == "" {
			return
		}
		add(&db.EvidenceEndpoint{Source: source, Address: host.Address, ObservedAt: at},
			evidencerules.Observation{Signals: signals})
	}
	name := func(source string, n db.ObservedName) {
		signals := make(evidencerules.Signals)
		signals.AddText(evidencerules.SignalHostname, n.Name)
		emit(source, n.ObservedAt, signals)
	}
	if !host.MDNS.ObservedAt.IsZero() {
		name("mdns.name", host.MDNS)
	}
	for _, ptr := range host.ReverseNames {
		name("dns.reverse", ptr)
	}
	if os := host.Detection; !os.ObservedAt.IsZero() {
		signals := make(evidencerules.Signals)
		signals.AddText(evidencerules.SignalOSText, os.Name)
		signals.AddText(evidencerules.SignalOSFamily, osfamily.Refine(os.Family, os.Name))
		signals.AddText(evidencerules.SignalOSClass, os.Class)
		emit("host-os", os.ObservedAt, signals)
	}
	if !host.Adapter.ObservedAt.IsZero() && host.Adapter.Vendor != "" && host.Address != "" {
		signals := make(evidencerules.Signals)
		signals.AddText(evidencerules.SignalMACVendor, host.Adapter.Vendor)
		add(&db.EvidenceEndpoint{Source: db.SourceAdapter, Address: host.Address, ObservedAt: host.Adapter.ObservedAt},
			evidencerules.Observation{Signals: signals, PrivateAdapter: oui.IsLocallyAdministered(host.Adapter.MAC)})
	}
	if !host.SNMPObservedAt.IsZero() {
		signals := make(evidencerules.Signals)
		signals.AddText(evidencerules.SignalSNMPText, host.SNMPSysDescr)
		signals.AddText(evidencerules.SignalSNMPOID, host.SNMPSysObjectID)
		emit("snmp", host.SNMPObservedAt, signals)
	}
}

func listenerSignals(port *db.Listener) evidencerules.Signals {
	signals := evidencerules.Signals{
		evidencerules.SignalPort: {evidencerules.PortSignal(port.Port, port.Transport)},
	}
	if port.Category != "" {
		signals[evidencerules.SignalPortCategory] = []string{port.Category}
	}
	return signals
}

func readObservation(read db.PortRead) evidencerules.Observation {
	signals := make(evidencerules.Signals)
	observed := evidencerules.Observation{Signals: signals}
	if read.ServiceGuessed {
		read.Service = "" // the usual service of the port, which nothing reported
	}
	if text := read.Text(); text != "" {
		signals[evidencerules.SignalServiceBanner] = []string{text}
		if text != read.Banner {
			observed.RawBanner = read.Banner
		}
		if read.BannerCut() {
			observed.Cut = append(observed.Cut, evidencerules.SignalServiceBanner)
		}
	}
	if read.HTTPTitle != "" {
		signals[evidencerules.SignalHTTPTitle] = []string{read.HTTPTitle}
		if read.TitleCut() {
			observed.Cut = append(observed.Cut, evidencerules.SignalHTTPTitle)
		}
	}
	signals.AddHTTPHeaders(read.HTTPHeaders)
	return observed
}

// replySignals exposes the service type or model announced over mDNS.
// An announcement describes the host without proving that a port is open.
func replySignals(reply *probe.Observation) evidencerules.Signals {
	fields, ok := structured.FromFacts(reply.Source, reply.Facts)
	if !ok {
		return nil
	}
	signals := make(evidencerules.Signals)
	switch fields.Source {
	case mdnsServiceSource:
		service, model := fields.Fields[mdnsServiceType], fields.Fields["model"]
		signals.AddText(evidencerules.SignalMDNSService, service)
		if devicetype.MDNSHardwareModel(service, model) {
			signals.AddText(evidencerules.SignalMDNSModel, devicetype.MDNSModelName(model))
		}
	case mdnsDeviceSource:
		signals.AddText(evidencerules.SignalMDNSModel, devicetype.MDNSModelName(fields.Fields["model"]))
	}
	return signals
}

func storedHostNames(host *db.Host) []string {
	names := append([]string{host.IPAddress.String()}, host.PTRNames...)
	names = append(names, host.CertDNSNames...)
	for _, name := range []*string{host.Hostname, host.MDNSName, host.CustomName} {
		if name != nil && *name != "" {
			names = append(names, *name)
		}
	}
	for i := range host.DNSZoneNames {
		names = append(names, host.DNSZoneNames[i].FQDN)
	}
	if host.SNMPName != nil {
		names = append(names, host.SNMPName.SysName)
	}
	return names
}
