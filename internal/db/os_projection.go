package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
)

// Inventory queries and device classification need the
// resolver's answer, including for observations stored before an upgrade.
// Resolve in a batch before filtering or paging, so SQL need not implement
// a second set of catalog, hardware, rejection and port rules.
type osProjection map[uuid.UUID]projectedOS

type projectedOS struct {
	identity.EstablishedOS
	group, display *string
}

func (db *DB) operatingSystems(ctx context.Context, window evidenceWindow, selected []uuid.UUID) (osProjection, error) {
	return db.loadSystems(ctx, window, selected, false)
}

// Inventory filters and counts need applicability even for hosts with no
// OS observations. Unfiltered pages still resolve just their own detections.
func (db *DB) inventorySystems(ctx context.Context, window evidenceWindow, selected []uuid.UUID) (osProjection, error) {
	v := db.inventory(ctx)
	if v == nil {
		return db.loadSystems(ctx, window, selected, selected == nil)
	}
	if selected == nil {
		if err := v.all(ctx); err != nil {
			return nil, err
		}
		return v.systems, nil
	}
	if len(v.groups) > 0 {
		selected = v.groups.expand(selected)
	}
	if err := v.resolve(ctx, selected); err != nil {
		return nil, err
	}
	return v.projection(selected), nil
}

// Include sources that can identify the hardware even without a fingerprint.
// The resolver checks ownership, eligibility and the catalog mapping.
var hasOSObservation = `EXISTS (SELECT 1 FROM identity_observations o
		WHERE o.host_id = hosts.id AND (o.state = 'collected' OR
			(o.state IN ('', 'open') AND (o.source = 'host-os' OR o.evidence @> '[{"signal":"os"}]'
				OR o.evidence @> '[{"signal":"hardware"}]'))))
	OR EXISTS (SELECT 1 FROM port_banners pb WHERE pb.host_id = hosts.id
		AND pb.raw_banner LIKE 'SSH-%')
	OR EXISTS (SELECT 1 FROM port_scans s WHERE s.host_id = hosts.id
		AND (s.service_os IS NOT NULL OR s.service_cpes IS NOT NULL))
	OR EXISTS (SELECT 1 FROM retained_service_scans s WHERE s.host_id = hosts.id
		AND (s.service_os IS NOT NULL OR s.service_cpes IS NOT NULL))
	OR EXISTS (SELECT 1 FROM host_snmp_data sd WHERE sd.host_id = hosts.id)
	OR EXISTS (SELECT 1 FROM adapter_sightings a WHERE a.host_id = hosts.id)
	OR EXISTS (SELECT 1 FROM certificates cert
		WHERE cert.host_id = hosts.id AND cert.port = ANY(ARRAY[` + osCertificatePorts() + `]::int[]))
	OR EXISTS (SELECT 1 FROM address_ports p WHERE p.ip_address = hosts.ip_address
		AND p.state = 'open' AND p.port = ANY(ARRAY[` + osNamePorts() + `]::int[]))`

// The prefilter uses only validated port numbers from the embedded catalog.
func osCertificatePorts() string {
	rules := devicetype.OSCertificates()
	ports := make([]string, 0, len(rules))
	for _, rule := range rules {
		ports = append(ports, strconv.Itoa(rule.Port))
	}
	return strings.Join(ports, ",")
}

// Only prefilter by number. The resolver checks transport, ownership, freshness
// and the name once the underlying observations have been loaded.
func osNamePorts() string {
	devices, err := identity.DefaultDeviceRecognition()
	if err != nil {
		return ""
	}
	var numbers []string
	for _, port := range devices.RequiredNamePorts() {
		numbers = append(numbers, strconv.Itoa(port.Number))
	}
	return strings.Join(numbers, ",")
}

// Include expired and replaced detections to mask their cached columns.
// Live decisions can disagree after a merge. The surviving row's cached
// pin is then insufficient for automatic use.
var osCandidateCondition = `(hosts.kubernetes_role IN ('cluster_address','service_address') OR
			hosts.id IN (SELECT d.host_id FROM identity_decisions d
				JOIN identity_live_decisions l ON l.decision_id=d.id WHERE d.kind IN ('os','hardware')) OR
			(NOT COALESCE(hosts.os_source IN ('manual', 'confirmed'), false)
			AND (hosts.os_method IN ('nmap', 'smb') OR ` + hasOSObservation + `)))`

var osCandidatesSQL = "SELECT hosts.id FROM hosts WHERE " + osCandidateCondition

func (db *DB) loadSystems(ctx context.Context, window evidenceWindow, selected []uuid.UUID,
	inventory bool,
) (osProjection, error) {
	v := db.inventory(ctx)
	var tx rowsQueryer
	if v != nil {
		tx = v.tx
	} else {
		snapshot, err := db.beginSnapshot(ctx)
		if err != nil {
			return nil, fmt.Errorf("begin OS read: %w", err)
		}
		defer rollbackTx(snapshot)
		tx = snapshot
	}
	query := osCandidatesSQL
	var args []any
	if inventory {
		query = "SELECT hosts.id FROM hosts WHERE TRUE"
	}
	if selected != nil {
		query += " AND hosts.id = ANY($1::uuid[])"
		args = append(args, pq.Array(selected))
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("find OS observations: %w", err)
	}
	defer closeRows(rows)
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read OS host: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read OS hosts: %w", err)
	}
	if len(ids) == 0 {
		return osProjection{}, nil
	}
	if v != nil {
		return db.inventorySystems(ctx, window, ids)
	}
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	systems, err := db.resolveDetections(ctx, tx, catalog, ids, window, detectionOptions{includePins: true})
	if err != nil {
		return nil, err
	}
	out := make(osProjection, len(systems))
	for id := range systems {
		system := systems[id]
		out[id] = projectOS(system.facts.OS, system.answer)
	}
	return out, nil
}

func projectOS(facts identity.EstablishedOS, os identity.OSAnswer) projectedOS {
	facts.Applicability = os.Applicability
	return projectedOS{EstablishedOS: facts, group: os.InventoryGroup(), display: os.InventoryLabel()}
}

// familySQL binds the answer by host ID. A present key with a null value
// means the family is unknown, even if the scanner cached a family.
func (systems osProjection) familySQL(params *sqlArgs, id, fallback string) (string, error) {
	if len(systems) == 0 {
		return fallback, nil
	}
	families := make(map[uuid.UUID]*string, len(systems))
	for id := range systems {
		families[id] = systems[id].Family
	}
	data, err := json.Marshal(families)
	if err != nil {
		return "", fmt.Errorf("encode OS families: %w", err)
	}
	arg := params.add(string(data)) + "::jsonb"
	key := id + "::text"
	return "(CASE WHEN " + arg + " ? " + key + " THEN " + arg + " ->> " + key + " ELSE " + fallback + " END)", nil
}

// These are fixed expressions from the filter builder. Only the resolver
// supplies values, bound as parameters before filtering, counting or paging.
const (
	applicabilityColumn = "h.os_applicability"
	osKnownColumn       = "h.os_known"
)

func needsOS(query string) bool {
	return strings.Contains(query, filterColOSFamily) || strings.Contains(query, applicabilityColumn) ||
		strings.Contains(query, osKnownColumn)
}

// Bind the group and coverage fields together so a count and a sorted
// page share one parameter, even when the filter uses only applicability.
func (systems osProjection) bindInventory(query string, params *sqlArgs) (bound, sortKey string, err error) {
	type group struct {
		Name    *string
		Display *string
		Applies string
		Known   bool
	}
	entry := "'{}'::jsonb"
	if len(systems) != 0 {
		groups := make(map[uuid.UUID]group, len(systems))
		for id := range systems {
			a := systems[id]
			groups[id] = group{a.group, a.display, a.Applicability, a.Known}
		}
		data, err := json.Marshal(groups)
		if err != nil {
			return "", "", fmt.Errorf("encode inventory OS groups: %w", err)
		}
		entry = params.add(string(data)) + "::jsonb -> h.id::text"
	}
	sortKey = "(" + entry + " ->> 'Display')"
	bound = strings.ReplaceAll(query, filterColOSFamily, "("+entry+" ->> 'Name')")
	bound = strings.ReplaceAll(bound, osKnownColumn, "("+entry+" ->> 'Known')::boolean")
	return strings.ReplaceAll(bound, applicabilityColumn, "("+entry+" ->> 'Applies')"), sortKey, nil
}

func (db *DB) bindOSFamily(ctx context.Context, query string, params *sqlArgs) (string, error) {
	if !needsOS(query) {
		return query, nil
	}
	systems, err := db.inventorySystems(ctx, db.evidenceWindow(InventoryTime(ctx)), nil)
	if err != nil {
		return "", err
	}
	query, _, err = systems.bindInventory(query, params)
	return query, err
}

// apply replaces all release fields together. A scan's confidence does
// not describe an OS from another source or a family inferred from a device.
func (systems osProjection) apply(host *Host) {
	if a, ok := systems[host.ID]; ok {
		host.OSFamily, host.OSName, host.OSVersion = a.Family, a.Label, a.Version
		host.OSConfidence = a.Accuracy
	}
}

// projectPage limits an unfiltered list or export to the hosts on that page.
func (db *DB) projectPage(ctx context.Context, hosts []*Host, window evidenceWindow, systems osProjection) error {
	if len(hosts) == 0 {
		return nil
	}
	if systems == nil {
		ids := make([]uuid.UUID, len(hosts))
		for i, host := range hosts {
			ids[i] = host.ID
		}
		resolved, err := db.inventorySystems(ctx, window, ids)
		if err != nil {
			return err
		}
		systems = resolved
	}
	for _, host := range hosts {
		systems.apply(host)
	}
	return nil
}
