package db

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/plugins"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

// Renew after 21 days of the default 30, leaving time for another run.
const osRenewalFraction = 0.7

// IdentificationRetryInterval keeps an inconclusive stage from repeating.
const IdentificationRetryInterval = 7 * 24 * time.Hour

// UncertainTypeConfidence is the classifier confidence below which a device type
// still needs identification.
const UncertainTypeConfidence = 50

// ScanKnowledge is what the planner knows about a host. An OS can be both
// current and due for renewal. NoOSScan says why a host can't need an OS scan.
type ScanKnowledge struct {
	Evidence                  probe.Evidence
	Family, Name              *string
	Accuracy                  *int
	OSDue                     bool
	NoOSScan                  string
	Period                    int64
	History                   StageHistory
	HasOpenPorts, HasServices bool
	NeedsRegularPortScan      bool
	OpenTCPPorts              []int64
	knowledgeScore            *int
}

// HasOS accepts a detection with a name alone, even without a family.
func (k ScanKnowledge) HasOS() bool {
	return k.Family != nil && *k.Family != "" || k.Name != nil && *k.Name != ""
}

// regularPortScanCurrentSQL checks coverage for the address period held by
// hosts. Callers join its current address_periods row as held.
func regularPortScanCurrentSQL(until string) string {
	return `((hosts.regular_port_scan).address = hosts.ip_address
		AND (hosts.regular_port_scan).period = held.period
		AND NOT hosts.ip_vacated AND (` + noMACConflictSQL + `)
		AND (hosts.regular_port_scan).observed_at <= ` + until + `
		AND (hosts.is_vip OR ((hosts.regular_port_scan).mac <> hosts.mac_address) IS NOT TRUE))`
}

// scanKnowledgeSQL feeds stage selection, suggestion counts and smart_gap.
// Only a current open listener and a dated, identified service count.
func scanKnowledgeSQL(args *sqlArgs, window evidenceWindow, ids []uuid.UUID, network string) string {
	// A single-host plan should not read the whole inventory of ports.
	var hostConds []string
	var ports string
	if ids != nil {
		selected := " = ANY(" + args.add(pq.Array(ids)) + "::uuid[])"
		hostConds = append(hostConds, "hosts.id"+selected)
		ports = " AND host_id" + selected
	}
	// A coarse shortlist only. The resolver checks address ownership and
	// freshness before a trigger can select work.
	var endpoints []int
	var sources []string
	for plugin := range plugins.All() {
		endpoints = append(endpoints, int(plugin.Endpoint().Port))
		for _, port := range plugin.HintTCPPorts {
			endpoints = append(endpoints, int(port))
		}
		sources = append(sources, plugin.ID)
	}
	portList, sourceList := args.add(pq.Array(endpoints)), args.add(pq.Array(sources))
	since, until := args.add(window.since), args.add(window.until)
	renew := window.until.Add(-time.Duration(float64(window.until.Sub(window.since)) * osRenewalFraction))
	due := args.add(renew)
	if network != "" {
		hostConds = append(hostConds, "hosts.ip_address <<= "+args.add(network)+"::inet")
	}
	hostWhere := ""
	if len(hostConds) > 0 {
		hostWhere = " WHERE " + strings.Join(hostConds, " AND ")
	}
	// Keep the closure check inside each banner's eligibility test with
	// IS TRUE. Otherwise PostgreSQL can join every banner to every port.
	banner := originAt("pb.origin", "pb.protocol", "pb.port").inPeriod("held.period").eligibleWithin(since, until)
	openTCP := "NULL::int[]"
	if ids != nil {
		openTCP = `ARRAY(SELECT p.port FROM current_ports p WHERE p.host_id=hosts.id AND p.transport='tcp'
			AND p.state='open' AND p.observed_at > ` + since + ` AND p.observed_at <= ` + until + `
			ORDER BY p.port)`
	}
	return `SELECT hosts.id, COALESCE(hosts.status,''), hosts.ip_vacated,
		COALESCE(hosts.ignore_scanning,false),
		hosts.last_seen, hosts.exclude_scheduled_scans,
		hosts.custom_name, hosts.hostname, hosts.hostname_source, hosts.mdns_name, hosts.vendor,
		hosts.device_type, hosts.device_type_source, hosts.device_type_confidence,
		COALESCE(held.period,0),
		COALESCE((` + osCandidateCondition + `), false),
		EXISTS (SELECT FROM network_exclusions e LEFT JOIN networks n ON n.id=e.network_id
			WHERE e.enabled AND hosts.ip_address <<= e.excluded_cidr
			  AND (e.network_id IS NULL OR hosts.ip_address <<= n.cidr)),
		COALESCE(adapter.vendor, '') AS adapter_vendor,
		hosts.id IN (SELECT p.host_id FROM current_ports p WHERE p.state='open'
			AND p.port=ANY(` + portList + `::int[])
			AND p.observed_at > ` + since + ` AND p.observed_at <= ` + until + ports + `),
		hosts.id IN (SELECT host_id FROM identity_observations
			WHERE state='collected' AND source=ANY(` + sourceList + `::text[])` + ports + `),
		CASE WHEN ` + osPinnedSQL + ` THEN hosts.os_family END,
		CASE WHEN ` + osPinnedSQL + ` THEN hosts.os_name END,
		(NOT ` + osPinnedSQL + ` AND (os.checked_at IS NULL
			OR os.checked_at < ` + due + `)) AS os_due,
		hosts.id IN (SELECT p.host_id FROM current_ports p WHERE p.state = 'open'
			AND p.observed_at > ` + since + ` AND p.observed_at <= ` + until + ports + `) AS has_ports,
		` + regularPortScanCurrentSQL(until) + ` IS NOT TRUE AS needs_regular_port_scan,
		` + openTCP + ` AS open_tcp_ports,
		hosts.id IN (SELECT pb.host_id FROM port_banners pb
			JOIN hosts ON hosts.id = pb.host_id
			JOIN address_periods held ON held.ip_address = hosts.ip_address
			WHERE pb.service <> '' AND NOT pb.service_guessed AND ` + banner + ` IS TRUE` + ports + `) AS has_services
		FROM hosts` + currentAdapterJoin + `
			AND adapter.observed_at > ` + since + ` AND adapter.observed_at <= ` + until + `
		` + currentOSInPeriod(since, until, "held.period") + hostWhere
}

type scanHost struct {
	host Host
	ScanKnowledge
	resolveOS, excluded, pluginSignal, priorReply bool
}

func (s *scanHost) read(rows *sql.Rows) error {
	h := &s.host
	return rows.Scan(&h.ID, &h.Status, &h.IPVacated, &h.IgnoreScanning,
		&h.LastSeen, &h.ExcludeScheduledScans,
		&h.CustomName, &h.Hostname, &h.HostnameSource, &h.MDNSName, &h.Vendor,
		&h.DeviceType, &h.DeviceTypeSource, &h.DeviceTypeConfidence,
		&s.Period, &s.resolveOS, &s.excluded,
		&s.Evidence.Vendor, &s.pluginSignal, &s.priorReply,
		&s.Family, &s.Name, &s.OSDue, &s.HasOpenPorts, &s.NeedsRegularPortScan,
		pq.Array(&s.OpenTCPPorts), &s.HasServices)
}

// Knowledge reads the same facts as the gap projection, limited to a batch.
func (r *SmartScanRepository) Knowledge(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]ScanKnowledge, error) {
	out := make(map[uuid.UUID]ScanKnowledge, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	hosts, err := r.db.scanHosts(ctx, r.db.evidenceWindow(InventoryTime(ctx)), ids, "")
	if err != nil {
		return nil, err
	}
	for id, h := range hosts {
		out[id] = h.ScanKnowledge
	}
	return out, nil
}

// The short list also includes plugins that can start from role and
// adapter alone, without a previously observed endpoint.
func (s *scanHost) needsPluginEvidence() bool {
	if s.pluginSignal || s.priorReply {
		return true
	}
	for _, variant := range s.identificationVariants(&s.host, false) {
		if variant != VariantFull {
			return true
		}
	}
	return false
}

// Resolve OS observations, plugin evidence and history against
// the same snapshot. Never load profiles or perform per-host queries here.
func (db *DB) scanHosts(ctx context.Context, window evidenceWindow, ids []uuid.UUID, network string) (
	map[uuid.UUID]*scanHost, error,
) {
	// Scheduled work has no HTTP scope. Use the same resolver and catalog,
	// with the evidence time already chosen by the planner.
	read := db.inventory(ctx)
	if read == nil {
		read = NewIdentityRepository(db).PrepareInventory(func() time.Time { return window.until })
		if err := read.open(ctx); err != nil {
			return nil, sanitizeDBError("begin scan planning", err)
		}
		defer read.Close()
		ctx = read.Context(ctx)
	}
	return read.scanHosts(ctx, window, ids, network)
}

func (v *InventoryRead) scanHosts(ctx context.Context, window evidenceWindow, ids []uuid.UUID, network string) (
	map[uuid.UUID]*scanHost, error,
) {
	tx := v.tx.Tx
	args := &sqlArgs{}
	query := scanKnowledgeSQL(args, window, ids, network)
	rows, err := tx.QueryContext(ctx, query, args.values...)
	if err != nil {
		return nil, sanitizeDBError("read scan knowledge", err)
	}
	defer closeRows(rows)
	hosts := make(map[uuid.UUID]*scanHost)
	var resolve, prior []uuid.UUID
	for rows.Next() {
		h := new(scanHost)
		if err := h.read(rows); err != nil {
			return nil, sanitizeDBError("scan host knowledge", err)
		}
		hosts[h.host.ID] = h
		if h.priorReply {
			prior = append(prior, h.host.ID)
		}
		// A due OS needs the resolver even without OS evidence: only the
		// device's identity tells whether an OS scan makes sense.
		if h.OSDue || h.resolveOS && ids != nil || h.needsPluginEvidence() {
			resolve = append(resolve, h.host.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("read scan knowledge", err)
	}
	if len(hosts) > 0 {
		err = v.completeScanKnowledge(ctx, hosts, resolve, prior, window.until)
	}
	return hosts, err
}

func (v *InventoryRead) completeScanKnowledge(
	ctx context.Context, hosts map[uuid.UUID]*scanHost, resolve, prior []uuid.UUID, at time.Time,
) error {
	// The score needs every selected host's identity. Include the other
	// addresses of planner candidates in the same resolver batch.
	if len(resolve) > 0 {
		if _, err := v.repo.database.devicesFor(ctx); err != nil {
			return err
		}
	}
	if err := v.addressScores(ctx, v.groups.expand(slices.Collect(maps.Keys(hosts)))); err != nil {
		return err
	}
	if len(resolve) > 0 {
		if err := v.applyScanEvidence(ctx, hosts, resolve, prior); err != nil {
			return err
		}
	}
	for id, h := range hosts {
		h.host.KnowledgeScore = v.scores[id]
		h.knowledgeScore = &h.host.KnowledgeScore
	}
	return readStageHistory(ctx, v.tx.Tx, hosts, at)
}

// Reuse the resolved answers for hosts that need OS or plugin decisions.
func (v *InventoryRead) applyScanEvidence(
	ctx context.Context, hosts map[uuid.UUID]*scanHost, ids, prior []uuid.UUID,
) error {
	if len(prior) > 0 {
		if err := readReplyAges(ctx, v.tx, prior, v.at, v.facts); err != nil {
			return err
		}
	}
	for _, id := range ids {
		h := hosts[id]
		h.Evidence = v.facts[id]
		h.apply(v.hosts[id].Established)
		if h.OSDue {
			h.NoOSScan = v.noOSScan(id)
			h.OSDue = h.NoOSScan == ""
		}
	}
	return nil
}

// noOSScan says why the OS question is closed. One address is enough to close
// it for the whole device, whichever answer the device shows. An address only
// guessed to be embedded can't outrank a type that a user set.
func (v *InventoryRead) noOSScan(id uuid.UUID) string {
	if v.hosts[id].Established.OS.Applicability == "" {
		return ReasonSharedAddress
	}
	decided := v.typeDecisions(id)
	settled := false
	for _, member := range v.groups.expand([]uuid.UUID{id}) {
		os := v.hosts[member].Established.OS
		counts := member == id || len(decided) == 0 || decided[member] && !decided[id]
		if counts && os.Applicability == identity.OSEmbedded {
			return ReasonFirmware
		}
		settled = settled || os.Settled()
	}
	if settled {
		return ReasonComplete
	}
	return ""
}

// typeDecisions lists the joined addresses whose device type a user set.
func (v *InventoryRead) typeDecisions(id uuid.UUID) map[uuid.UUID]bool {
	decided := make(map[uuid.UUID]bool)
	if d := v.devices[id]; d != nil {
		for _, h := range d.Members {
			if h.DeviceTypeSource != nil && devicetype.UserDecided(*h.DeviceTypeSource) {
				decided[h.ID] = true
			}
		}
	}
	return decided
}

func (s *scanHost) apply(facts identity.Established) {
	applyProbeDecisions(&s.Evidence, facts)
	if s.resolveOS {
		a := facts.OS
		s.Family, s.Name, s.Accuracy = a.Family, a.Label, a.Accuracy
	}
}

// MatchesScope is shared by schedule selection and its skipped-host count.
func (k ScanKnowledge) MatchesScope(h *Host, score int, cutoff *time.Time, fillGaps bool, now time.Time) bool {
	knowledge := h.KnowledgeScore
	if k.knowledgeScore != nil {
		knowledge = *k.knowledgeScore
	}
	if knowledge < score || cutoff != nil && h.LastSeen.Before(*cutoff) {
		return true
	}
	at, active := k.History.Last(StageOS, "")
	return fillGaps && (k.OSDue && at.IsZero() && !active || len(k.identificationVariants(h, false)) > 0 ||
		k.HasOpenPorts && k.NeedsRegularPortScan && DecideScan(
			ScanRequest{Intent: IntentAuto, Now: now}, h, k, k.History, false).Stage == StagePorts)
}

// RunOSBlock uses the established answer even when a recent fingerprint would
// defer an automatic renewal on this address.
func (v *InventoryRead) RunOSBlock(id uuid.UUID) string {
	return v.noOSScan(id)
}
