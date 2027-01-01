package db

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/capability"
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
// private. For a host with an operator's choice it is called first with the evidence
// from before the observation window, which tells when the product was last seen.
// The call for the current window always comes last.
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

// Identities resolves a page for the inventory or a proposed change, applying
// the same catalog visibility to both.
func (p *ResolverPage) Identities(catalog SupportCatalog) map[uuid.UUID]identity.HostIdentity {
	out := make(map[uuid.UUID]identity.HostIdentity, len(p.Hosts))
	p.eachResolution(catalog, func(id uuid.UUID, result *identity.Resolution) {
		out[id] = result.Identity
	})
	return out
}

// Stream answers to aggregations without retaining the entire inventory.
func (p *ResolverPage) eachResolution(catalog SupportCatalog, visit func(uuid.UUID, *identity.Resolution)) {
	resolver := p.Resolver(catalog.Products)
	for id, input := range p.Hosts {
		if catalog.Hidden != nil {
			input.Decisions = slices.DeleteFunc(input.Decisions, catalog.Hidden)
		}
		host := resolver.Resolve(input, p.At)
		host.Identity.Diagnostics = catalog.Diagnostics
		visit(id, &host)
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
	if v := r.database.inventory(ctx); v != nil {
		return r.readResolverInputs(ctx, v.tx.Tx, ids, v.at, rules)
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
	return r.readResolverPage(ctx, tx, ids, at, rules, nil)
}

// Collection can reuse current signals without a second inventory read.
// Never expose historical evidence used to date operator decisions.
func (r *IdentityRepository) readResolverPage(
	ctx context.Context, tx *sql.Tx, ids []uuid.UUID, at time.Time, rules ResolverRules,
	visit func(uuid.UUID, *HostEvidence),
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
	if len(hosts) == 0 {
		return page, nil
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
	if err := hosts.readReportsWithFacts(ctx, tx, ids, window, rules, visit); err != nil {
		return nil, err
	}
	for id, host := range hosts {
		page.Hosts[id] = &host.ResolverInput
	}
	return page, nil
}

type resolverHosts map[uuid.UUID]*resolverHost

// resolverHost is the input of a host with the inputs for its hardware form.
type resolverHost struct {
	identity.ResolverInput
	form        devicetype.HardwareSignals
	nmapDetails []nmapServiceDetails
}

const resolverHostsSQL = `
	SELECT h.id, CASE WHEN h.ip_vacated THEN '' ELSE host(h.ip_address) END, COALESCE(held.period, 0),
	       h.is_vip, h.ip_vacated, COALESCE(h.mac_address::text, ''), ` +
	sharedMACSQL + `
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
		if err := rows.Scan(&id, &h.Host.Address, &h.Host.Period, &h.Host.Floating, &h.form.Vacated,
			&h.form.MAC, &h.form.SharedMAC); err != nil {
			return nil, sanitizeDBError("read host to identify", err)
		}
		h.form.VIP = h.Host.Floating
		h.Host.SharedMAC = h.form.SharedMAC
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
	return hosts.readReportsWithFacts(ctx, q, ids, window, rules, nil)
}

func (hosts resolverHosts) readReportsWithFacts(
	ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow, rules ResolverRules,
	visit func(uuid.UUID, *HostEvidence),
) error {
	var serviceProducts map[uuid.UUID]map[probe.Endpoint]scanProbeProduct
	if visit != nil {
		serviceProducts = make(map[uuid.UUID]map[probe.Endpoint]scanProbeProduct)
	}
	if err := hosts.readObserved(ctx, q, ids, window, rules.Catalog, serviceProducts); err != nil {
		return err
	}
	evidence, err := readHostEvidence(ctx, q, ids, window)
	if err != nil {
		return err
	}
	if visit != nil {
		for id, e := range evidence {
			e.ScanServiceProducts = serviceProducts[id]
			visit(id, e)
		}
	}
	return hosts.addEvidence(evidence, rules, false)
}

func (hosts resolverHosts) addEvidence(evidence map[uuid.UUID]*HostEvidence, rules ResolverRules,
	classifying bool,
) error {
	productRole := rules.Devices.ProductRole
	for id, stored := range evidence {
		host := hosts[id]
		if host == nil {
			continue
		}
		// Keep the saved role for the display description only. The classifier
		// still needs the original signals after the OS has been resolved.
		input := *stored
		found := &input
		// Resolve the host independently of the guess under consideration.
		// A saved inferred type may itself have come from this fingerprint.
		host.Host.ClusterAddress = found.KubernetesRole == clusterAddress || found.KubernetesRole == serviceAddress
		host.setOSDeviceType(found, classifying)
		if classifying && devicetype.ShouldApply(found.Source) {
			host.RoleSignals = &stored.Signals
			host.ProductRole = productRole
		}
		found.prepareOSContext()
		if !found.Detection.ObservedAt.IsZero() {
			found.Type = host.Host.DeviceType
		}
		host.Host.AdapterVendor = found.Adapter.Vendor
		host.Host.OpenPorts, host.Host.HasClosedTCP = found.OpenPorts, found.HasClosedPort
		host.setFormClues(found)
		host.HardwareMaker, host.HardwareDescription = describeHardware(stored)
		host.addBannerProducts(id, found.Reads, rules.Catalog)
		host.addSSHSystems(found.Reads, rules.Catalog)
		host.addNmapServiceDetails(rules.Catalog)
		host.addDiscoverySoftware(found, rules.Catalog)
		host.addAdvertisedSoftware(found, rules.Catalog)
		host.addName(found, rules.Devices)
		host.addCertificateOS(found, rules.Catalog)
		host.addHints(found, rules)
		found.hideRejectedSMB(rules.Catalog, host.Decisions)
		if err := host.addMatches(id, found, rules.Match); err != nil {
			return err
		}
	}
	return nil
}

// Keep device-controlled text out of release fields. Product names must
// match a catalog service rule exactly, just as they do for port scans.
var bannerRelease = regexp.MustCompile(`^\d[a-zA-Z0-9._+~-]*$`)

const serviceSignal = "service" // same as capture_product_observation

func (h *resolverHost) addBannerProducts(id uuid.UUID, reads []PortRead, catalog *identity.Catalog) {
	for i := range reads {
		r := &reads[i]
		if r.product == "" || r.productVersion != "" && !bannerRelease.MatchString(r.productVersion) {
			continue
		}
		o := identity.Observation{
			Subject: identity.Subject{HostID: id.String(), Address: r.Address, Port: r.Port, Transport: r.Transport},
			State:   "open", Source: r.Source, ObservedAt: r.ObservedAt,
		}
		item := identity.ObservedItem{Evidence: identity.Evidence{
			Signal: serviceSignal, Name: r.product, Version: r.productVersion,
		}}
		reports := catalog.ObservedReports(&o, []identity.ObservedItem{item})
		for j := range reports {
			h.add(&reports[j])
		}
	}
}

// addSSHSystems recognizes what the SSH listener says about its package.
func (h *resolverHost) addSSHSystems(reads []PortRead, catalog *identity.Catalog) {
	if h.Host.Floating {
		return
	}
	for i := range reads {
		read := &reads[i]
		if read.Source != SourceBannerGrab || read.ServiceGuessed || read.Transport != ProtocolTCP {
			continue
		}
		target, release := catalog.SSHDistribution(read.Banner)
		if target.ProductID == "" {
			continue
		}
		h.add(&identity.Report{
			Kind: productcatalog.OS, Target: target, Release: release, Strength: identity.StrengthObserved,
			Source: "ssh-banner", ObservedAt: read.ObservedAt, ListenerOS: true,
			Endpoint: identity.Endpoint{Address: read.Address, Transport: read.Transport, Port: read.Port},
		})
	}
}

// A direct reply establishes its own listener. Its advertised ports remain
// facts and are not treated as listeners that were contacted.
func (h *resolverHost) addDiscoverySoftware(e *HostEvidence, catalog *identity.Catalog) {
	for i := range e.Replies {
		o := &e.Replies[i]
		if !capability.ReportsUDPSoftware(o.Source) {
			continue
		}
		reply, ok := structured.FromFacts(o.Source, o.Facts)
		if !ok {
			continue
		}
		at := o.Target.Endpoint
		observed := identity.Observation{
			Source: o.Source, ObservedAt: o.ObservedAt, State: PortStateOpen,
			Subject: identity.Subject{Address: at.Addr().String(), Transport: o.Target.Protocol, Port: int(at.Port())},
		}
		item := identity.ObservedItem{Evidence: identity.Evidence{
			Signal: o.Source, Name: reply.Fields["port"],
			Version: reply.Fields["version"], Build: reply.Fields["build"],
		}}
		reports := catalog.ObservedReports(&observed, []identity.ObservedItem{item})
		for j := range reports {
			h.add(&reports[j])
		}
	}
}

// A DNS-SD announcement cannot open a port. Require the same current
// listener, not found closed since the announcement, so reopening a port
// cannot revive the previous occupant's advertisement.
func (h *resolverHost) addAdvertisedSoftware(e *HostEvidence, catalog *identity.Catalog) {
	for i := range e.Replies {
		o := &e.Replies[i]
		if o.Source != mdnsServiceSource {
			continue
		}
		reply, ok := structured.FromFacts(o.Source, o.Facts)
		if !ok {
			continue
		}
		service := reply.Fields["type"]
		_, transport, _ := strings.Cut(service, "._")
		port, err := strconv.Atoi(reply.Fields["port"])
		if err != nil || port <= 0 || strconv.Itoa(port) != reply.Fields["port"] {
			continue
		}
		address := o.Target.Endpoint.Addr().String()
		if !slices.ContainsFunc(e.Listeners, func(l Listener) bool {
			return l.Port == port && l.Transport == transport && l.Address == address &&
				(!l.ClosedAt.Valid || l.ClosedAt.Time.Before(o.ObservedAt))
		}) {
			continue
		}
		observed := identity.Observation{
			Source: o.Source, ObservedAt: o.ObservedAt, State: PortStateOpen,
			Subject: identity.Subject{Address: address, Transport: transport, Port: port},
		}
		item := identity.ObservedItem{Evidence: identity.Evidence{
			Signal: "mdns-service", Name: service, Version: capability.MDNSApplicationVersion(reply.Fields),
		}}
		reports := catalog.ObservedReports(&observed, []identity.ObservedItem{item})
		for j := range reports {
			h.add(&reports[j])
		}
	}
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
// A recognized name supersedes earlier scan products at that listener. Only
// hosts with scan-product observations need the confirmed listener lookup.
// Legacy product-only reports and virtual hosts can describe software without
// naming the service on the listener.
// For other reports of one source at one endpoint that name the same things, only the
// newest is read, however long the history. The resolver chooses between the others,
// which takes the catalog. Whole reports are ranked before checking whether they
// count, so that one that does not never brings back an older one.
//
// Older standalone SMB reports shared the host-os source. Group them
// separately so a later fingerprint with the same name cannot replace them.
//
// Read the latest reports host by host, then match services once for the batch.
// The full join prevents a nested loop over confirmed services for each report.
// The final filter removes rows that have only a confirmed service.
var observedSQL = `
	WITH latest_reports AS MATERIALIZED (
		SELECT latest.*, hosts.os_detected_at, hosts.os_details, hosts.os_method
		FROM hosts CROSS JOIN LATERAL (
				SELECT DISTINCT ON (o.source, (o.evidence->0->>'method' = 'smb') IS TRUE,
						o.transport, o.port, o.virtual_host, jsonb_path_query_array(o.evidence, '$[*].signal'),
						jsonb_path_query_array(o.evidence, '$[*].name')) o.*
				FROM identity_observations o
				WHERE o.host_id = hosts.id AND o.address = hosts.ip_address
				  AND o.state IN ('', 'open') AND o.source <> 'operator' AND o.observed_at > $2 AND o.observed_at <= $3
				ORDER BY o.source, (o.evidence->0->>'method' = 'smb') IS TRUE, o.transport, o.port, o.virtual_host,
					jsonb_path_query_array(o.evidence, '$[*].signal'), jsonb_path_query_array(o.evidence, '$[*].name'),
					o.period DESC NULLS LAST, o.observed_at DESC, o.id DESC
		) latest
		WHERE hosts.id = ANY($1::uuid[])
			AND ` + latestObservation("latest.transport", "latest.port").eligible() + `
	), scan_hosts AS MATERIALIZED (
		SELECT DISTINCT host_id FROM latest_reports WHERE source = 'port-scan'
	), matched_reports AS MATERIALIZED (
		SELECT latest.*, confirmed.service AS confirmed_service, confirmed.service_seen,
			confirmed.scan_id, confirmed.service_product, confirmed.service_version
		FROM latest_reports latest
		FULL JOIN ` + confirmedServicesSQL("SELECT host_id FROM scan_hosts", "$2", "$3", false, "$4") + ` confirmed
			ON latest.source = 'port-scan' AND confirmed.host_id = latest.host_id
			AND confirmed.port = latest.port AND confirmed.protocol = latest.transport
	)
	SELECT latest.host_id, latest.id, host(latest.address), latest.port, latest.transport, latest.virtual_host,
	       latest.state, latest.source, latest.observed_at,
	       CASE WHEN latest.source = 'host-os' AND latest.observed_at = latest.os_detected_at
	            AND latest.evidence->0->>'name' = latest.os_details->>'name'
	       THEN jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
	            'method', COALESCE(latest.os_details->>'method', latest.os_method),
	            'ambiguous_classes', latest.os_details->'ambiguous_classes',
	            'vendor', latest.os_details->>'vendor')) || (latest.evidence->0))
	       WHEN scan_name.parts IS NOT NULL
	       THEN jsonb_set(latest.evidence, '{0}', latest.evidence->0 || jsonb_build_object(
	            'name', scan_name.parts[1], 'version', scan_name.parts[2]))
	       ELSE latest.evidence END
	FROM matched_reports latest
	` + splitScanProductSQL("CASE WHEN latest.source = 'port-scan' AND latest.evidence->0->>'signal' = 'service' "+
	"THEN latest.evidence->0->>'name' END", "latest.evidence->0->>'version'") + `
	WHERE latest.host_id IS NOT NULL
		AND (latest.source <> 'port-scan' OR ` +
	nmapProductAllowedSQL("latest.evidence->0->>'name'", "$4") + `)
		AND (latest.source <> 'port-scan' OR latest.virtual_host <> '' OR latest.confirmed_service IS NULL
			OR latest.observed_at > latest.service_seen
			OR (latest.scan_id IS NOT NULL AND latest.service_seen = latest.observed_at
				AND latest.service_product = latest.evidence->0->>'name'
				AND COALESCE(latest.service_version, '') = COALESCE(latest.evidence->0->>'version', '')))`

func (hosts resolverHosts) readObserved(
	ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow, catalog *identity.Catalog,
	serviceProducts map[uuid.UUID]map[probe.Endpoint]scanProbeProduct,
) error {
	rows, err := q.QueryContext(ctx, observedSQL+nmapServiceDetailsSQL, pq.Array(ids), window.since, window.until,
		ignoredNmapProductArg)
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
		host := hosts[id]
		if host == nil {
			continue
		}
		if o.Source == sourceNmapService {
			detail := nmapServiceDetails{EvidenceEndpoint: EvidenceEndpoint{
				Source: o.Source, Address: o.Subject.Address, Port: o.Subject.Port,
				Transport: o.Subject.Transport, ObservedAt: o.ObservedAt,
			}}
			if err := json.Unmarshal(evidence, &detail); err != nil {
				return fmt.Errorf("decode nmap service details %s: %w", o.ID, err)
			}
			host.nmapDetails = append(host.nmapDetails, detail)
			continue
		}
		var items []identity.ObservedItem
		if err := json.Unmarshal(evidence, &items); err != nil {
			return fmt.Errorf("decode observation %s: %w", o.ID, err)
		}
		o.Subject.HostID = id.String()
		recordScanService(serviceProducts, id, &o, items)
		reports := catalog.ObservedReports(&o, items)
		for i := range reports {
			host.add(&reports[i])
		}
	}
	return sanitizeDBError("read observations", rows.Err())
}

// prepareOSContext runs on evidence local to this resolution. Detection
// remains intact for rules that inspect the original report.
func (e *HostEvidence) prepareOSContext() {
	if !e.OSManual {
		e.OSName, e.OSFamily, e.OSDeviceClass = "", "", ""
		e.OSAccuracy, e.OSPortEvidence = 0, devicetype.OSPortsNotRecorded
	}
}

// An OS pin may be about to be cleared. It cannot determine whether
// its replacement applies to this host.
func (h *resolverHost) setOSDeviceType(e *HostEvidence, classifying bool) {
	// Older classifications may have a confidence but no stored signals.
	// Never let the previous result participate in its own refresh.
	if devicetype.UserDecided(e.Source) {
		h.Host.DeviceType = e.Type
		return
	}
	if !classifying && len(e.evidence) == 0 && e.confidence.Int64 >= devicetype.Threshold {
		h.Host.DeviceType, h.Host.LegacyType = e.Type, true
		return
	}
	independent := e.Signals
	independent.OSFamily, independent.OSName, independent.OSDeviceClass = "", "", ""
	independent.OSManual, independent.OSAccuracy = false, 0
	role := devicetype.Classify(independent)
	h.Host.DeviceType, h.Host.RoleConfidence = role.Type, role.Confidence
}

func (h *resolverHost) setFormClues(e *HostEvidence) {
	h.FormOverride = e.HardwareOverride
	signals := h.form
	signals.Hostname = e.HardwareHostname
	signals.ReverseNames = e.HardwareReverseNames
	signals.MDNSName = e.MDNS.Name
	signals.Hypervisor = h.Host.DeviceType == devicetype.Hypervisor
	signals.OSFamily, signals.OSManual = e.OSFamily, e.OSManual
	signals.Vendor, signals.MDNSModel = e.Vendor, e.MDNSModel
	for _, p := range e.OpenPorts {
		signals.OpenPorts = append(signals.OpenPorts, fmt.Sprintf("%d/%s", p.Number, p.Protocol))
	}
	h.Form = &signals
}

const reverseNameSource = "dns.reverse"

// Only names with a known observation time in this address period count.
// A PTR lookup and an mDNS announcement have independent lifetimes.
func (h *resolverHost) addName(e *HostEvidence, devices *identity.DeviceRecognition) {
	hasPortName := h.addObservedName(mdnsNameSource, e.MDNS, e, devices)
	for _, name := range e.ReverseNames {
		hasPortName = h.addObservedName(reverseNameSource, name, e, devices) || hasPortName
	}
	if hasPortName {
		required := devices.RequiredNamePorts()
		for i := range e.Listeners {
			l := &e.Listeners[i]
			if !slices.Contains(required, devicetype.Port{Number: l.Port, Protocol: l.Transport}) {
				continue
			}
			h.Ports = append(h.Ports, identity.PortState{
				Endpoint: identity.Endpoint{Address: l.Address, Transport: l.Transport, Port: l.Port},
				Period:   e.Period, OpenedAt: l.ObservedAt,
			})
		}
	}
}

func (h *resolverHost) addObservedName(
	source string, name ObservedName, e *HostEvidence, devices *identity.DeviceRecognition,
) bool {
	if name.ObservedAt.IsZero() || name.Name == "" {
		return false
	}
	role := string(e.Type)
	at := &EvidenceEndpoint{Source: source, Address: h.Host.Address, ObservedAt: name.ObservedAt}
	h.addAppliance(at, name.Name, e)
	base := hardwareAt(at, identity.Target{}, identity.StrengthHint)
	portReports := devices.PortNameReports(name.Name, e.Adapter.Vendor, e.Adapter.MAC, base)
	for _, r := range portReports {
		h.add(r)
	}
	suggest := func(product string, corroborated bool) {
		report := hardwareAt(at, identity.Target{ProductID: product}, identity.StrengthHint)
		// One PTR answer can name several products at the same lookup time.
		// Keep their reports distinct.
		if source == reverseNameSource {
			report.Service = product
		}
		if !e.Adapter.ObservedAt.IsZero() && corroborated {
			report.Strength, report.AdapterSeen = identity.StrengthDevice, e.Adapter.ObservedAt.UTC()
		}
		h.add(report)
	}
	fallback := h.addNameCode(at, name.Name, role, e.Adapter, devices)
	for _, product := range devices.NameProducts(role, name.Name, e.Adapter.Vendor) {
		corroborated := product != fallback && devices.CorroboratesName(role, name.Name, e.Adapter.Vendor, product)
		suggest(product, corroborated)
	}
	adapter := e.Adapter
	if adapter.ObservedAt.IsZero() || !h.Host.PhysicalCandidate() {
		adapter = AdapterSighting{}
	}
	product, agrees := devices.ObservedName(name.Name, adapter.Vendor, adapter.MAC, e.CertIssuers)
	if product != "" {
		suggest(product, agrees)
	}
	return len(portReports) > 0
}

// A code rule owns confirmation of its fallback for this name. The usual
// family hint can still suggest it if the adapter evidence has expired.
func (h *resolverHost) addNameCode(
	at *EvidenceEndpoint, name, role string, adapter AdapterSighting, devices *identity.DeviceRecognition,
) string {
	if adapter.ObservedAt.IsZero() || !h.Host.PhysicalCandidate() {
		return ""
	}
	product, fallback, mapped := devices.NameCodeProduct(role, name, adapter.Vendor)
	if product == "" {
		return ""
	}
	report := hardwareAt(at, identity.Target{ProductID: product}, identity.StrengthAdapterName)
	report.AdapterSeen = adapter.ObservedAt.UTC()
	report.ModelCodeMapped = mapped
	if at.Source == reverseNameSource {
		report.Service = product
	}
	h.add(report)
	return fallback
}

func (h *resolverHost) addAppliance(at *EvidenceEndpoint, name string, e *HostEvidence) {
	a, agrees := identity.ApplianceName(name, e.Adapter.Vendor, e.Adapter.MAC)
	if a.Maker == "" {
		return
	}
	report := hardwareAt(at, identity.Target{Label: a.Maker}, identity.StrengthHint)
	if agrees && !e.Adapter.ObservedAt.IsZero() {
		report.Target.Label, report.Strength = a.Label(), identity.StrengthDevice
		report.Appliance, report.AdapterSeen = &a, e.Adapter.ObservedAt.UTC()
	}
	if at.Source == reverseNameSource {
		report.Service = report.Target.Label
	}
	h.add(report)
}

// Keep a display description separate from reports and product decisions.
func describeHardware(e *HostEvidence) (maker, description string) {
	if identity.KnownVendor(e.Vendor) {
		maker = strings.TrimSpace(e.Vendor)
	}
	if role := string(e.Type); devicetype.Valid(role) && e.Type != devicetype.Unknown {
		label := devicetype.Label(e.Type)
		description = strings.ToUpper(label[:1]) + label[1:]
	}
	return maker, description
}

// An SNMP description can contain arbitrary text. Only a complete, exact
// hardware model from the reviewed catalog rules can identify the device.
func (h *resolverHost) addSNMP(e *HostEvidence, rules ResolverRules) {
	if e.SNMPObservedAt.IsZero() || e.SNMPSysDescr == "" {
		return
	}
	const snmpPort = 161
	at := &EvidenceEndpoint{Source: "snmp", Address: h.Host.Address, Transport: ProtocolUDP,
		Port: snmpPort, ObservedAt: e.SNMPObservedAt}
	target, release := rules.Catalog.SystemDescription(e.SNMPSysDescr)
	h.addSystem(at, target, release, "")
	for _, product := range rules.Catalog.HardwareModels(e.SNMPSysDescr) {
		if !rules.Devices.AcceptsProductVendor(product, e.Adapter.Vendor) {
			continue
		}
		h.add(hardwareAt(at, identity.Target{ProductID: product}, identity.StrengthDevice))
	}
}

func (h *resolverHost) addSystem(at *EvidenceEndpoint, target identity.Target, release identity.Release,
	service string) {
	if target == (identity.Target{}) || h.Host.Floating {
		return
	}
	h.add(&identity.Report{
		Kind: productcatalog.OS, Target: target, Release: release, Strength: identity.StrengthObserved,
		Service:  service,
		Endpoint: identity.Endpoint{Address: at.Address, Transport: at.Transport, Port: at.Port},
		Source:   at.Source, ObservedAt: at.ObservedAt,
	})
}

func (h *resolverHost) addReply(o *probe.Observation, adapter AdapterSighting, rules ResolverRules) {
	reply, service, ok := hardwareReply(o)
	if !ok {
		return
	}
	vendor := adapter.Vendor
	target, advertisedProduct, codeFamily := replyHardwareTarget(o.Source, reply, vendor, rules.Devices)
	at := replyEndpoint(o, service, reply.Fields["port"])
	// An unrecognized reply still replaces the previous one from this service.
	report := hardwareAt(at, target, identity.StrengthHint)
	report.Service, report.AdvertisedCodeProduct = service, advertisedProduct
	report.ReportedManufacturer = reply.Fields["manufacturer"]
	switch {
	case target.ProductID != "":
		report.Strength = identity.StrengthDevice
	case reply.Source == mdnsServiceSource && reply.Fields["type"] == "_googlecast._tcp" &&
		reply.Fields["model"] != "" && target.Label == "":
		// Cast may report a shorter model than AirPlay. Keep it as a
		// claim without turning an unreviewed Cast model into a product.
		report.Strength = identity.StrengthReported
		report.Target.Label = devicetype.MDNSModelName(reply.Fields["model"])
	case target.Label != "":
		report.Strength = identity.StrengthReported
		if models := rules.Catalog.HardwareModels(target.Label); len(models) == 1 {
			report.Target, report.Strength = identity.Target{ProductID: models[0]}, identity.StrengthDevice
		}
	case reply.Fields["model_code"] != "":
		// Only an exact protocol rule can turn a code into a product.
		// A code can coincide with another manufacturer's model name.
		report.Target.Label, report.Strength = reply.Fields["model_code"], identity.StrengthReported
	}
	if report.Target.ProductID != "" {
		if !rules.Devices.AcceptsProductVendor(report.Target.ProductID, vendor) {
			report.Target = identity.Target{}
		} else {
			report.ReportedModel = devicetype.MDNSModelName(reply.Fields["model"])
		}
	}
	if report.Strength == identity.StrengthReported {
		report.ReportedFamily = cmp.Or(codeFamily, rules.Devices.ReportedFamily(reply, vendor))
		report.ReportedCodeFamily = o.Source == mdnsDeviceSource &&
			rules.Devices.ReportedCodeFamily(report.ReportedFamily) != ""
	}
	classifyReportedCode(report, reply.Fields["model"], rules.Devices)
	h.addReplySystem(report, at, reply, vendor, rules)
	h.add(report)
	h.addMDNSCode(at, report, reply.Fields["model"], adapter, rules.Devices)
	if id := report.ReportedFamily; id != "" {
		hint := hardwareAt(at, identity.Target{ProductID: id}, identity.StrengthHint)
		hint.Service = service
		hint.ModelCodeMapped, hint.ModelCodeFallback = report.ModelCodeMapped, report.ModelCodeFallback
		h.add(hint)
	}
}

func classifyReportedCode(report *identity.Report, model string, devices *identity.DeviceRecognition) {
	if report.Source != mdnsDeviceSource {
		return
	}
	family := devices.ReportedCodeFamily(cmp.Or(report.Target.ProductID, report.ReportedFamily))
	matched, mapped := devices.ReportedCodeMapping(family, model)
	report.ModelCodeMapped, report.ModelCodeFallback = mapped, matched && !mapped
}

// A service can advertise the model it imitates. Keep a service-only code
// as a reported label, with the catalog entry available for version decoding.
func replyHardwareTarget(
	source string, reply structured.Reply, vendor string, devices *identity.DeviceRecognition,
) (target identity.Target, advertisedProduct, codeFamily string) {
	target = devices.ReplyTarget(reply, vendor)
	if source != mdnsServiceSource {
		return target, "", ""
	}
	family := devices.ReportedCodeFamily(target.ProductID)
	if family == "" {
		return target, "", ""
	}
	return identity.Target{Label: devicetype.MDNSModelName(reply.Fields["model"])}, target.ProductID, family
}

func (h *resolverHost) addMDNSCode(
	at *EvidenceEndpoint, original *identity.Report, model string, adapter AdapterSighting,
	devices *identity.DeviceRecognition,
) {
	if at.Source != mdnsDeviceSource || original.Target.ProductID != "" ||
		adapter.ObservedAt.IsZero() || !h.Host.PhysicalCandidate() {
		return
	}
	model = devicetype.MDNSModelName(model)
	product, family, mapped := devices.MDNSCodeProduct(model, adapter.Vendor)
	if product == "" {
		return
	}
	strength := identity.StrengthDevice
	if product == family {
		strength = identity.StrengthHint
	}
	report := hardwareAt(at, identity.Target{ProductID: product}, strength)
	report.Service, report.ReportedModel = original.Service, model
	report.AdapterSeen, report.AdapterRequired = adapter.ObservedAt.UTC(), true
	report.ModelCodeMapped, report.ModelCodeFallback = mapped, !mapped
	h.add(report)
}

func (h *resolverHost) addReplySystem(
	report *identity.Report, at *EvidenceEndpoint, reply structured.Reply, vendor string, rules ResolverRules,
) {
	if reply.Source == mdnsDeviceSource {
		report.Apple = rules.Devices.AppleAdvertisement(reply, vendor)
	} else if capability.ReportsDeviceInformation(reply.Source) {
		report.ReportedFirmware = reply.Fields["firmware"]
	} else {
		if reply.Source == mdnsServiceSource {
			report.ReportedFirmware = capability.MDNSFirmwareVersion(reply.Fields)
		}
		system, release := rules.Catalog.ReplyOS(reply)
		h.addSystem(at, system, release, report.Service)
	}
}

func (h *resolverHost) addCertificateOS(e *HostEvidence, catalog *identity.Catalog) {
	if h.Host.Floating || h.form.Vacated {
		return
	}
	for _, cert := range e.Certificates {
		port := devicetype.Port{Number: cert.Port, Protocol: cert.Transport}
		id := devicetype.CertificateOS(port, cert.SANs)
		if id == "" || !slices.ContainsFunc(e.OpenPorts, func(p devicetype.Port) bool {
			return p.Number == port.Number && p.Protocol == port.Protocol
		}) {
			continue
		}
		product, ok := catalog.Product(id)
		if !ok || product.Kind != productcatalog.OS {
			continue
		}
		h.add(&identity.Report{
			Kind: product.Kind, Target: identity.Target{ProductID: id},
			Release: identity.Release{Family: product.Family},
			Source:  cert.Source, Strength: identity.StrengthObserved, ObservedAt: cert.ObservedAt,
			Endpoint: identity.Endpoint{Address: cert.Address, Transport: cert.Transport, Port: cert.Port},
		})
	}
}

func (h *resolverHost) addHints(e *HostEvidence, rules ResolverRules) {
	devices := rules.Devices
	role := string(e.Type)
	h.addSNMP(e, rules)
	for i := range e.Replies {
		o := &e.Replies[i]
		if h.Host.Floating && capability.ReportsDeviceInformation(o.Source) {
			continue
		}
		h.addReply(o, e.Adapter, rules)
	}
	for _, cert := range e.Certificates {
		for _, product := range devices.CertificateProducts(role, h.issuer(cert), cert.DNSNames, e.Adapter.Vendor) {
			h.add(hardwareAt(&cert.EvidenceEndpoint, identity.Target{ProductID: product}, identity.StrengthHint))
		}
	}
	h.addCompany(e, devices)
	if product := devices.AdapterProduct(role, e.Adapter.Vendor); product != "" && !e.Adapter.ObservedAt.IsZero() {
		h.add(&identity.Report{
			Kind: productcatalog.Hardware, Endpoint: identity.Endpoint{Address: h.Host.Address},
			Target: identity.Target{ProductID: product}, Source: SourceAdapter, Strength: identity.StrengthHint,
			ObservedAt: e.Adapter.ObservedAt,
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
			r := hardwareAt(&cert.EvidenceEndpoint, identity.Target{}, identity.StrengthHint)
			r.IssuerBrand = company
			h.add(r)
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
func replyEndpoint(o *probe.Observation, service, devicePort string) *EvidenceEndpoint {
	at := o.Target.Endpoint
	e := &EvidenceEndpoint{
		Source: o.Source, Address: at.Addr().String(), Port: int(at.Port()), ObservedAt: o.ObservedAt,
	}
	e.Transport = o.Target.Protocol
	if service != "" {
		name, port, _ := strings.Cut(service, ":")
		_, e.Transport, _ = strings.Cut(name, "._")
		e.Port, _ = strconv.Atoi(port)
	} else if o.Source == mdnsDeviceSource && devicePort != "" {
		e.Port, _ = strconv.Atoi(devicePort)
		e.Transport = ProtocolTCP
	}
	return e
}

// hardwareReply is what a reply says about the host itself, and the service it
// advertises, if any. A hardware identifier counts as one of the device. Any other
// model of a service stays with it, where only a reviewed rule can use it.
func hardwareReply(o *probe.Observation) (reply structured.Reply, service string, ok bool) {
	reply, ok = structured.FromFacts(o.Source, o.Facts)
	if !ok || reply.ReportsHardware() {
		return reply, "", ok
	}
	if reply.Source == mdnsServiceSource {
		service = reply.Fields["type"] + ":" + reply.Fields["port"]
	}
	if model := hardwareModel(&reply); model != "" {
		fields := map[string]string{"model": model}
		if reply.Fields["type"] == "_airplay._tcp" && reply.Fields["osvers"] != "" {
			fields["osvers"] = reply.Fields["osvers"]
		}
		reply = structured.Reply{Source: mdnsDeviceSource, Fields: fields}
	}
	return reply, service, true
}
