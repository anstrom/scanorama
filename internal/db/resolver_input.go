package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/structured"
)

// ResolverRules tell what stored evidence means.
type ResolverRules struct {
	Catalog *identity.Catalog
	Devices *identity.DeviceRecognition
	Match   RuleMatcher // nil for none
}

// RuleMatcher finds products in the text evidence of a host, such as banners. Each
// report has the endpoint and time of the evidence that identifies the product, and
// the rule as its source. It only suggests: a strength other than hint counts as
// private. For a host with an operator's choice it is called again with the evidence
// from before the observation window, which tells when the product was last seen.
type RuleMatcher func(host uuid.UUID, evidence *HostEvidence) ([]identity.Report, error)

// ResolverPage has all that is known about some hosts at one time.
type ResolverPage struct {
	At       time.Time
	Hosts    map[uuid.UUID]*identity.ResolverInput
	policy   identity.Policy
	schedule lifecycle.Snapshot
}

// Resolver returns the resolver for the hosts of the page. It uses the support
// schedule that was active when the page was read.
func (p *ResolverPage) Resolver(products identity.ProductLookup) *identity.Resolver {
	return &identity.Resolver{
		Products: products, Window: p.policy.ObservationWindow(),
		Assess: func(in lifecycle.Input) lifecycle.Result {
			return lifecycle.Evaluate(p.schedule, in, p.At, p.policy.SnapshotMaxAge)
		},
	}
}

// ResolverInputs reads what the resolver needs about the hosts at a time. The
// number of queries does not depend on the hosts, and all see the same data. Only
// evidence that belongs to a host now is included (see evidenceAt.eligible). A host
// that does not exist is left out.
func (r *IdentityRepository) ResolverInputs(
	ctx context.Context, ids []uuid.UUID, at time.Time, rules ResolverRules,
) (*ResolverPage, error) {
	if len(ids) == 0 {
		return &ResolverPage{At: newEvidenceWindow(at, r.Policy).until}, nil
	}
	tx, err := r.database.beginSnapshot(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin identity read", err)
	}
	defer func() { _ = tx.Rollback() }()
	return r.readResolverInputs(ctx, tx, ids, at, rules)
}

// DecisionHistory reads a part of the decisions of a host, newest first, how many
// there are, and what the resolver needs to tell which of the live ones are inactive.
// All of it is from one snapshot. A host that does not exist is not found.
func (r *IdentityRepository) DecisionHistory(
	ctx context.Context, host uuid.UUID, at time.Time, offset, limit int, rules ResolverRules,
) (decisions []StoredDecision, total int, page *ResolverPage, err error) {
	tx, err := r.database.beginSnapshot(ctx)
	if err != nil {
		return nil, 0, nil, sanitizeDBError("begin decision history", err)
	}
	defer func() { _ = tx.Rollback() }()
	if decisions, total, err = decisionHistory(ctx, tx, host, offset, limit); err != nil {
		return nil, 0, nil, err
	}
	if page, err = r.readResolverInputs(ctx, tx, []uuid.UUID{host}, at, rules); err != nil {
		return nil, 0, nil, err
	}
	return decisions, total, page, nil
}

func (r *IdentityRepository) readResolverInputs(
	ctx context.Context, tx *sql.Tx, ids []uuid.UUID, at time.Time, rules ResolverRules,
) (page *ResolverPage, err error) {
	window := newEvidenceWindow(at, r.Policy)
	page = &ResolverPage{
		At: window.until, Hosts: make(map[uuid.UUID]*identity.ResolverInput, len(ids)), policy: r.Policy,
	}
	if page.schedule, err = activeIdentitySnapshot(ctx, tx); err != nil {
		return nil, fmt.Errorf("read support schedule: %w", err)
	}
	hosts, err := readResolverHosts(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	if err := hosts.readDecisions(ctx, tx, ids); err != nil {
		return nil, err
	}
	// Reports from before the window tell when a chosen product was last seen. They say
	// nothing about the other hosts, whose history is not read. The window comes last,
	// since it has to tell the form of the host.
	var chosen []uuid.UUID
	for id, host := range hosts {
		if slices.ContainsFunc(host.Decisions, func(d identity.OperatorDecision) bool {
			return d.Action == identity.ActionSelect
		}) {
			chosen = append(chosen, id)
		}
	}
	if len(chosen) > 0 {
		if err := hosts.readReports(ctx, tx, chosen, evidenceWindow{until: window.since}, rules); err != nil {
			return nil, err
		}
	}
	if err := hosts.readReports(ctx, tx, ids, window, rules); err != nil {
		return nil, err
	}
	for id, host := range hosts {
		page.Hosts[id] = &host.ResolverInput
	}
	return page, nil
}

type resolverHosts map[uuid.UUID]*resolverHost

// resolverHost is the input of a host with what its form and adapter are told by.
type resolverHost struct {
	identity.ResolverInput
	answer      string // the hardware form the operator set, or ""
	form        devicetype.HardwareSignals
	adapterSeen time.Time // zero if not in this period
}

// mdnsName is the name a host gave over mDNS, "" if none counts.
type mdnsName struct {
	name       string
	observedAt time.Time
}

// Only a port result or collected reply in this period with the same known
// MAC dates the adapter. The host's last answer may be from a retired address.
const resolverHostsSQL = `
	SELECT h.id, CASE WHEN h.ip_vacated THEN '' ELSE host(h.ip_address) END, COALESCE(held.period, 0),
	       h.is_vip, h.ip_vacated, COALESCE(h.hardware_override, ''), COALESCE(h.mac_address::text, ''),
	       CASE WHEN h.hostname_source IN ('mdns', 'snmp') THEN '' ELSE COALESCE(h.hostname, '') END, ` +
	sharedMACSQL + `,
	       (SELECT GREATEST(
	           (SELECT max(p.observed_at) FROM address_ports p
	            WHERE p.ip_address = h.ip_address AND p.period = held.period AND p.mac = h.mac_address),
	           (SELECT max(o.observed_at) FROM identity_observations o
	            WHERE o.host_id = h.id AND o.address = h.ip_address AND o.state = 'collected'
	              AND o.period = held.period AND o.observed_mac = h.mac_address))
	        FROM hosts WHERE hosts.id = h.id AND NOT h.ip_vacated AND h.mac_address IS NOT NULL
	          AND (` + noMACConflictSQL + `))
	FROM hosts h
	LEFT JOIN address_periods held ON held.ip_address = h.ip_address
	WHERE h.id = ANY($1::uuid[])`

func readResolverHosts(
	ctx context.Context, q rowsQueryer, ids []uuid.UUID,
) (resolverHosts, error) {
	rows, err := q.QueryContext(ctx, resolverHostsSQL, pq.Array(ids))
	if err != nil {
		return nil, sanitizeDBError("read hosts to identify", err)
	}
	defer closeRows(rows)
	hosts := make(resolverHosts, len(ids))
	for rows.Next() {
		var id uuid.UUID
		h := &resolverHost{}
		var seen sql.NullTime
		if err := rows.Scan(&id, &h.Host.Address, &h.Host.Period, &h.Host.Floating, &h.form.Vacated, &h.answer,
			&h.form.MAC, &h.form.Hostname, &h.form.SharedMAC, &seen); err != nil {
			return nil, sanitizeDBError("read host to identify", err)
		}
		h.form.VIP, h.adapterSeen = h.Host.Floating, seen.Time
		hosts[id] = h
	}
	return hosts, sanitizeDBError("read hosts to identify", rows.Err())
}

// decidedPortsSQL selects the ports that decisions are about. No other port matters:
// evidence that a closure ended is not read.
const decidedPortsSQL = `
	WITH selected AS MATERIALIZED (
		SELECT id, ip_address FROM hosts
		WHERE id = ANY($1::uuid[]) AND NOT ip_vacated AND (` + noMACConflictSQL + `)
	)
	SELECT DISTINCT h.id, host(p.ip_address), p.transport, p.port, p.period, p.opened_at, p.closed_at
	FROM selected h
	JOIN address_periods held ON held.ip_address = h.ip_address
	JOIN identity_live_decisions l ON l.host_id = h.id
	JOIN identity_decisions d ON d.id = l.decision_id AND d.kind = 'software'
	JOIN address_ports p ON p.ip_address = h.ip_address AND p.period = held.period
		AND p.ip_address = d.address AND p.port = d.port AND p.transport = d.transport`

func (hosts resolverHosts) readDecisions(ctx context.Context, q rowsQueryer, ids []uuid.UUID) error {
	live, err := liveDecisions(ctx, q, ids)
	if err != nil {
		return err
	}
	for id, decisions := range live {
		if host := hosts[id]; host != nil {
			host.Decisions = decisions
		}
	}
	rows, err := q.QueryContext(ctx, decidedPortsSQL, pq.Array(ids))
	if err != nil {
		return sanitizeDBError("read ports of decisions", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var p identity.PortState
		var opened, closed sql.NullTime
		if err := rows.Scan(&id, &p.Address, &p.Transport, &p.Port, &p.Period, &opened, &closed); err != nil {
			return sanitizeDBError("read port of a decision", err)
		}
		p.OpenedAt, p.ClosedAt = opened.Time, closed.Time
		if host := hosts[id]; host != nil {
			host.Ports = append(host.Ports, p)
		}
	}
	return sanitizeDBError("read ports of decisions", rows.Err())
}

// readReports adds the reports about the hosts from the window.
func (hosts resolverHosts) readReports(
	ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow, rules ResolverRules,
) error {
	if err := hosts.readObserved(ctx, q, ids, window, rules.Catalog); err != nil {
		return err
	}
	names := make(map[uuid.UUID]mdnsName)
	err := readMDNSNames(ctx, q, ids, window, func(id uuid.UUID, name string, observedAt time.Time) {
		names[id] = mdnsName{name, observedAt}
	})
	if err != nil {
		return err
	}
	evidence, err := readHostEvidence(ctx, q, ids, window)
	if err != nil {
		return err
	}
	for id, found := range evidence {
		host := hosts[id]
		if host == nil {
			continue
		}
		host.Host.Virtual = host.virtual(found, names[id].name)
		host.addName(names[id], found, rules.Devices)
		host.addHints(found, window, rules.Devices)
		if err := host.addMatches(id, found, rules.Match); err != nil {
			return err
		}
	}
	return nil
}

func (h *resolverHost) addMatches(id uuid.UUID, e *HostEvidence, match RuleMatcher) error {
	if match == nil {
		return nil
	}
	matches, err := match(id, e)
	if err != nil {
		return fmt.Errorf("match rules: %w", err)
	}
	for i := range matches {
		if matches[i].Strength != identity.StrengthHint {
			matches[i].Strength = identity.StrengthPrivate
		}
		h.add(&matches[i])
	}
	return nil
}

func (h *resolverHost) add(report *identity.Report) {
	report.Period, report.ObservedAt = h.Host.Period, report.ObservedAt.UTC()
	h.Reports = append(h.Reports, *report)
}

// hardwareAt is a report about the host itself, found at an endpoint.
func hardwareAt(at *EvidenceEndpoint, target identity.Target, strength identity.Strength) *identity.Report {
	return &identity.Report{
		Kind: productcatalog.Hardware, Target: target, Source: at.Source, Strength: strength,
		Endpoint:   identity.Endpoint{Address: at.Address, Transport: at.Transport, Port: at.Port},
		ObservedAt: at.ObservedAt,
	}
}

// observedSQL selects the structured reports: ports with a product, detected OSes
// and imports. A detection of an OS has no state: those with one are what operators
// set, as earlier versions stored it, and so is the source operator.
//
// Of the reports of one source at one endpoint that name the same things, only the
// newest is read, however long the history. The resolver chooses between the others,
// which takes the catalog. Whole reports are ranked before checking whether they
// count, so that one that does not never brings back an older one.
//
// The reports are read host by host. PostgreSQL expects almost none of them to count,
// and could otherwise compare the reports of all hosts with each host.
var observedSQL = `
	SELECT hosts.id, latest.id, host(latest.address), latest.port, latest.transport, latest.virtual_host,
	       latest.state, latest.source, latest.observed_at, latest.evidence
	FROM hosts CROSS JOIN LATERAL (
		SELECT DISTINCT ON (o.source, o.transport, o.port, o.virtual_host,
				jsonb_path_query_array(o.evidence, '$[*].signal'), jsonb_path_query_array(o.evidence, '$[*].name')) o.*
		FROM identity_observations o
		WHERE o.host_id = hosts.id AND o.address = hosts.ip_address
		  AND o.state IN ('', 'open') AND o.source <> 'operator' AND o.observed_at > $2 AND o.observed_at <= $3
		ORDER BY o.source, o.transport, o.port, o.virtual_host,
			jsonb_path_query_array(o.evidence, '$[*].signal'), jsonb_path_query_array(o.evidence, '$[*].name'),
			o.period DESC NULLS LAST, o.observed_at DESC, o.id DESC
	) latest
	WHERE hosts.id = ANY($1::uuid[]) AND ` + latestObservation("latest.transport", "latest.port").eligible()

func (hosts resolverHosts) readObserved(
	ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow, catalog *identity.Catalog,
) error {
	rows, err := q.QueryContext(ctx, observedSQL, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("read observations", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var o identity.Observation
		var evidence []byte
		if err := rows.Scan(&id, &o.ID, &o.Subject.Address, &o.Subject.Port, &o.Subject.Transport,
			&o.Subject.VirtualHost, &o.State, &o.Source, &o.ObservedAt, &evidence); err != nil {
			return sanitizeDBError("read observation", err)
		}
		var items []identity.ObservedItem
		if err := json.Unmarshal(evidence, &items); err != nil {
			return fmt.Errorf("decode observation %s: %w", o.ID, err)
		}
		host := hosts[id]
		if host == nil {
			continue
		}
		o.Subject.HostID = id.String()
		reports := catalog.ObservedReports(&o, items)
		for i := range reports {
			host.add(&reports[i])
		}
	}
	return sanitizeDBError("read observations", rows.Err())
}

func (h *resolverHost) virtual(e *HostEvidence, name string) bool {
	if h.answer != "" {
		return h.answer == devicetype.Virtual
	}
	signals := h.form
	signals.MDNSName = name
	signals.OSFamily, signals.OSManual = e.OSFamily, e.OSManual
	signals.Vendor, signals.MDNSModel = e.Vendor, e.MDNSModel
	for _, p := range e.OpenPorts {
		signals.OpenPorts = append(signals.OpenPorts, fmt.Sprintf("%d/%s", p.Number, p.Protocol))
	}
	return devicetype.ClassifyHardware(signals).Hardware == devicetype.Virtual
}

// addName adds the hardware that reviewed hints name for the mDNS name.
func (h *resolverHost) addName(n mdnsName, e *HostEvidence, devices *identity.DeviceRecognition) {
	at := &EvidenceEndpoint{Source: mdnsNameSource, Address: h.Host.Address, ObservedAt: n.observedAt}
	for _, product := range devices.NameProducts(string(e.Type), n.name, e.Vendor) {
		h.add(hardwareAt(at, identity.Target{ProductID: product}, identity.StrengthHint))
	}
}

// addHints adds the hardware that reviewed hints name for the evidence. The hostname is
// not among it: nothing tells in which period it was collected.
func (h *resolverHost) addHints(e *HostEvidence, window evidenceWindow, devices *identity.DeviceRecognition) {
	role := string(e.Type)
	for i := range e.Replies {
		// One that names no product still replaces what the source said before.
		if reply, service, ok := hardwareReply(&e.Replies[i]); ok {
			target := devices.ReplyTarget(reply, e.Vendor)
			report := hardwareAt(replyEndpoint(&e.Replies[i]), target, identity.StrengthHint)
			report.Service = service
			h.add(report)
		}
	}
	for _, cert := range e.Certificates {
		for _, product := range devices.CertificateProducts(role, h.issuer(cert), cert.DNSNames, e.Vendor) {
			h.add(hardwareAt(&cert.EvidenceEndpoint, identity.Target{ProductID: product}, identity.StrengthHint))
		}
	}
	h.addCompany(e, devices)
	if product := devices.AdapterProduct(role, e.Vendor); product != "" && window.contains(h.adapterSeen) {
		h.add(&identity.Report{
			Kind: productcatalog.Hardware, Endpoint: identity.Endpoint{Address: h.Host.Address},
			Target: identity.Target{ProductID: product}, Source: SourceAdapter, Strength: identity.StrengthVendor,
			ObservedAt: h.adapterSeen,
		})
	}
}

// addCompany adds the brand that a company behind the certificates is best known for.
func (h *resolverHost) addCompany(e *HostEvidence, devices *identity.DeviceRecognition) {
	role := string(e.Type)
	issuers := make([]string, 0, len(e.Certificates))
	for _, cert := range e.Certificates {
		issuers = append(issuers, h.issuer(cert))
	}
	company := devices.CorporateProduct(role, issuers)
	if company == "" {
		return
	}
	for i, cert := range e.Certificates {
		if devices.CorporateProduct(role, issuers[i:i+1]) == company {
			h.add(hardwareAt(&cert.EvidenceEndpoint, identity.Target{ProductID: company}, identity.StrengthCompany))
		}
	}
}

// issuer is empty for a floating address, which can present the certificate of a
// service instead of a device.
func (h *resolverHost) issuer(cert *CurrentCertificate) string {
	if h.Host.Floating {
		return ""
	}
	return cert.Issuer
}

// replyEndpoint is where a reply came from. Replies of the host itself have no port.
func replyEndpoint(o *probe.Observation) *EvidenceEndpoint {
	at := o.Target.Endpoint
	e := &EvidenceEndpoint{
		Source: o.Source, Address: at.Addr().String(), Port: int(at.Port()), ObservedAt: o.ObservedAt,
	}
	if e.Port != 0 {
		e.Transport = ProtocolUDP
	}
	return e
}

// hardwareReply is what a reply says about the host itself, and the service it
// advertises, if any. The model of a service counts only if the service is one of the
// device.
func hardwareReply(o *probe.Observation) (reply structured.Reply, service string, ok bool) {
	reply, ok = structured.FromFacts(o.Source, o.Facts)
	if !ok || reply.ReportsHardware() {
		return reply, "", ok
	}
	if reply.Source == mdnsServiceSource {
		service = reply.Fields["type"] + ":" + reply.Fields["port"]
	}
	fields := map[string]string{"model": hardwareModel(&reply)}
	return structured.Reply{Source: mdnsDeviceSource, Fields: fields}, service, true
}
