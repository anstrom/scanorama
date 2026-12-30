package db

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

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
// current and due for renewal.
type ScanKnowledge struct {
	Evidence                  probe.Evidence
	Family, Name              *string
	Accuracy                  *int
	OSDue                     bool
	Period                    int64
	History                   StageHistory
	HasOpenPorts, HasServices bool
}

// HasOS accepts a detection with a name alone, even without a family.
func (k ScanKnowledge) HasOS() bool {
	return k.Family != nil && *k.Family != "" || k.Name != nil && *k.Name != ""
}

// scanKnowledgeSQL feeds stage selection, suggestion counts and smart_gap.
// Only a current open listener and a dated, identified service count.
func scanKnowledgeSQL(args *sqlArgs, window evidenceWindow, ids []uuid.UUID) string {
	// A single-host plan should not read the whole inventory of ports.
	var hosts, ports string
	if ids != nil {
		selected := " = ANY(" + args.add(pq.Array(ids)) + "::uuid[])"
		hosts, ports = " WHERE hosts.id"+selected, " AND host_id"+selected
	}
	// A coarse shortlist only. The resolver checks address ownership and
	// freshness before a trigger can select work.
	var endpoints []int
	var sources []string
	for plugin := range plugins.All() {
		endpoints = append(endpoints, int(plugin.Endpoint().Port))
		sources = append(sources, plugin.ID)
	}
	portList, sourceList := args.add(pq.Array(endpoints)), args.add(pq.Array(sources))
	since, until := args.add(window.since), args.add(window.until)
	renew := window.until.Add(-time.Duration(float64(window.until.Sub(window.since)) * osRenewalFraction))
	due := args.add(renew)
	// Keep the closure check inside each banner's eligibility test with
	// IS TRUE. Otherwise PostgreSQL can join every banner to every port.
	banner := originAt("pb.origin", "pb.protocol", "pb.port").eligibleWithin(since, until)
	return `SELECT hosts.id, COALESCE(hosts.status,''), hosts.ip_vacated,
		COALESCE(hosts.ignore_scanning,false),
		hosts.knowledge_score, hosts.last_seen, hosts.exclude_scheduled_scans,
		hosts.custom_name, hosts.hostname, hosts.hostname_source, hosts.mdns_name, hosts.vendor,
		hosts.device_type, hosts.device_type_source, hosts.device_type_confidence,
		COALESCE(address_period(hosts.ip_address),0),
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
		hosts.id IN (SELECT pb.host_id FROM port_banners pb JOIN hosts ON hosts.id = pb.host_id
			WHERE pb.service <> '' AND NOT pb.service_guessed AND ` + banner + ` IS TRUE` + ports + `) AS has_services
		FROM hosts ` + currentOSWithin(since, until) + currentAdapterJoin + `
			AND adapter.observed_at > ` + since + ` AND adapter.observed_at <= ` + until + hosts
}

type scanHost struct {
	host Host
	ScanKnowledge
	resolveOS, excluded, pluginSignal, priorReply bool
}

func (s *scanHost) read(rows *sql.Rows) error {
	h := &s.host
	return rows.Scan(&h.ID, &h.Status, &h.IPVacated, &h.IgnoreScanning,
		&h.KnowledgeScore, &h.LastSeen, &h.ExcludeScheduledScans,
		&h.CustomName, &h.Hostname, &h.HostnameSource, &h.MDNSName, &h.Vendor,
		&h.DeviceType, &h.DeviceTypeSource, &h.DeviceTypeConfidence,
		&s.Period, &s.resolveOS, &s.excluded,
		&s.Evidence.Vendor, &s.pluginSignal, &s.priorReply,
		&s.Family, &s.Name, &s.OSDue, &s.HasOpenPorts, &s.HasServices)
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
	for _, variant := range s.identificationVariants(&s.host) {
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
	query := scanKnowledgeSQL(args, window, ids)
	if network != "" {
		query += " WHERE hosts.ip_address <<= " + args.add(network) + "::inet"
	}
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
		if h.resolveOS && (ids != nil || h.OSDue) || h.needsPluginEvidence() {
			resolve = append(resolve, h.host.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("read scan knowledge", err)
	}
	if len(resolve) > 0 {
		if err := v.resolveScanHosts(ctx, hosts, resolve, prior); err != nil {
			return nil, err
		}
	}
	if len(hosts) > 0 {
		err = readStageHistory(ctx, tx, hosts, window.until)
	}
	return hosts, err
}

// Read classifier inputs once for the union of OS and plugin candidates.
func (v *InventoryRead) resolveScanHosts(ctx context.Context, hosts map[uuid.UUID]*scanHost,
	ids, prior []uuid.UUID,
) error {
	if err := v.resolve(ctx, ids); err != nil {
		return err
	}
	if len(prior) > 0 {
		if err := readReplyAges(ctx, v.tx, prior, v.at, v.facts); err != nil {
			return err
		}
	}
	for _, id := range ids {
		h := hosts[id]
		h.Evidence = v.facts[id]
		h.apply(v.hosts[id].Established)
	}
	return nil
}

func (s *scanHost) apply(facts identity.Established) {
	s.Evidence.ModelAnswered = facts.ModelAnswered
	if s.resolveOS {
		a := facts.OS
		s.Family, s.Name, s.Accuracy = a.Family, a.Label, a.Accuracy
	}
}

// MatchesScope is shared by schedule selection and its skipped-host count.
func (k ScanKnowledge) MatchesScope(h *Host, score int, cutoff *time.Time, fillGaps bool) bool {
	if h.KnowledgeScore < score || cutoff != nil && h.LastSeen.Before(*cutoff) {
		return true
	}
	at, active := k.History.Last(StageOS, "")
	return fillGaps && (k.OSDue && at.IsZero() && !active || len(k.identificationVariants(h)) > 0)
}
