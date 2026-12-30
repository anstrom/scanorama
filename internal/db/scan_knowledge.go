package db

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/oui"
)

// Renew after 21 days of the default 30, leaving time for another run.
const osRenewalFraction = 0.7

// IdentificationRetryInterval keeps an inconclusive stage from repeating.
const IdentificationRetryInterval = 7 * 24 * time.Hour

// UncertainTypeConfidence is the classifier confidence below which a device type
// still needs identification.
const UncertainTypeConfidence = 50

// Match KnownVendor and VendorMatchesBrand in Smart Scan's router check.
// A current sighting takes priority over the host's inventory vendor.
const scanVendorSQL = `btrim(COALESCE(NULLIF(adapter.vendor, ''), hosts.vendor, ''), E' \t\n\r\f\013')`

var needsIdentificationSQL = `((hosts.device_type_source IN ('manual', 'confirmed')) IS NOT TRUE
	AND (COALESCE(hosts.device_type, '') IN ('', 'unknown')
		OR (hosts.device_type = 'router' AND (
			lower(` + scanVendorSQL + `) IN ('', 'unknown')
			OR ` + scanVendorSQL + ` = '` + oui.RandomizedLabel + `'
			OR ` + scanVendorSQL + ` ~* '(^|[^[:alnum:]])ubiquiti([^[:alnum:]]|$)'))
		OR COALESCE(hosts.device_type_confidence, 0) < ` + strconv.Itoa(UncertainTypeConfidence) + `))`

// ScanKnowledge is what the planner knows about a host. An OS can be both
// current and due for renewal.
type ScanKnowledge struct {
	ModelKnown                 bool
	AdapterVendor              string
	Family, Name               *string
	Accuracy                   *int
	OSDue, OSTaken, OSInFlight bool
	HasOpenPorts, HasServices  bool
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
	since, until := args.add(window.since), args.add(window.until)
	renew := window.until.Add(-time.Duration(float64(window.until.Sub(window.since)) * osRenewalFraction))
	due := args.add(renew)
	// Materialize qualifying jobs once. IN lets PostgreSQL hash the names
	// even when it estimates a single match for the JSON name pattern.
	const stageName = "('Smart Scan: ' || host(hosts.ip_address) || ' [os_detection]')"
	retrySince := args.add(window.until.Add(-IdentificationRetryInterval))
	taken := stageTakenSQL(args, retrySince, false)

	// Keep the closure check inside each banner's eligibility test with
	// IS TRUE. Otherwise PostgreSQL can join every banner to every port.
	banner := originAt("pb.origin", "pb.protocol", "pb.port").eligibleWithin(since, until)
	return `WITH os_jobs AS MATERIALIZED (
		SELECT sj.execution_details->>'name' AS name, (` + activeStageSQL + `) AS in_flight
		FROM scan_jobs sj
		WHERE ` + taken + ` AND sj.execution_details->>'name' LIKE 'Smart Scan: % [os\_detection]'
	)
	SELECT hosts.id, hosts.ip_address, hosts.status, hosts.ip_vacated, hosts.ignore_scanning,
		hosts.knowledge_score, hosts.last_seen, hosts.exclude_scheduled_scans,
		` + needsIdentificationSQL + ` AS needs_identification,
		COALESCE(adapter.vendor, '') AS adapter_vendor,
		` + currentFamilySQL + ` AS family, ` + currentNameSQL + ` AS name, ` + scanAccuracySQL + ` AS accuracy,
		(NOT ` + osPinnedSQL + ` AND (os.checked_at IS NULL
			OR os.checked_at < ` + due + `)) AS os_due,
		` + stageName + ` IN (SELECT name FROM os_jobs) AS os_taken,
		` + stageName + ` IN (SELECT name FROM os_jobs WHERE in_flight) AS os_in_flight,
		hosts.id IN (SELECT p.host_id FROM current_ports p WHERE p.state = 'open'
			AND p.observed_at > ` + since + ` AND p.observed_at <= ` + until + ports + `) AS has_ports,
		hosts.id IN (SELECT pb.host_id FROM port_banners pb JOIN hosts ON hosts.id = pb.host_id
			WHERE pb.service <> '' AND NOT pb.service_guessed AND ` + banner + ` IS TRUE` + ports + `) AS has_services
		FROM hosts ` + currentOSWithin(since, until) + currentAdapterJoin + `
			AND adapter.observed_at > ` + since + ` AND adapter.observed_at <= ` + until + hosts
}

// Knowledge uses the time of the scan for renewal, including a scan whose
// result the resolver cannot accept.
func (r *SmartScanRepository) Knowledge(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]ScanKnowledge, error) {
	out := make(map[uuid.UUID]ScanKnowledge, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	window := r.db.evidenceWindow(time.Now())
	systems, err := r.db.operatingSystems(ctx, window, ids)
	if err != nil {
		return nil, err
	}
	args := &sqlArgs{}
	query := `SELECT id, family, name, accuracy, os_due, os_taken, os_in_flight, has_ports, has_services,
		adapter_vendor FROM (` +
		scanKnowledgeSQL(args, window, ids) + `) h`
	rows, err := r.db.QueryContext(ctx, query, args.values...)
	if err != nil {
		return nil, sanitizeDBError("read scan knowledge", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var k ScanKnowledge
		if err := rows.Scan(&id, &k.Family, &k.Name, &k.Accuracy,
			&k.OSDue, &k.OSTaken, &k.OSInFlight, &k.HasOpenPorts, &k.HasServices, &k.AdapterVendor); err != nil {
			return nil, sanitizeDBError("scan host knowledge", err)
		}
		if a, ok := systems[id]; ok {
			k.Family, k.Name, k.Accuracy = a.Family, a.Label, a.ScanAccuracy()
		}
		out[id] = k
	}
	return out, sanitizeDBError("read scan knowledge", rows.Err())
}
