package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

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
	group *string
}

type exportOSKey struct{}
type exportOS struct {
	devices sync.Map // host ID to the hardware and OS resolved for the export
	mu      sync.Mutex
	systems osProjection
	err     error
}

// WithExportOS shares a full inventory projection across export pages.
// Unfiltered pages still resolve only their own IDs.
func WithExportOS(ctx context.Context) context.Context {
	return context.WithValue(ctx, exportOSKey{}, &exportOS{})
}

// TakeExportDevice reuses the resolver pass for the OS column. Release the
// device when the export consumes it so unfiltered exports hold only a page.
func TakeExportDevice(ctx context.Context, id uuid.UUID) (identity.HostIdentity, bool) {
	if export, ok := ctx.Value(exportOSKey{}).(*exportOS); ok {
		if device, found := export.devices.LoadAndDelete(id); found {
			return device.(identity.HostIdentity), true
		}
	}
	return identity.HostIdentity{}, false
}

func (db *DB) operatingSystems(ctx context.Context, window evidenceWindow, selected []uuid.UUID) (osProjection, error) {
	return db.loadSystems(ctx, window, selected, false)
}

// Inventory filters and counts need applicability even for hosts with no
// OS observations. Unfiltered pages still resolve just their own detections.
func (db *DB) inventorySystems(ctx context.Context, window evidenceWindow, selected []uuid.UUID) (osProjection, error) {
	if cache, ok := ctx.Value(exportOSKey{}).(*exportOS); ok {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		// An OS filter may already have resolved this page while ordering IDs.
		if cache.systems != nil || cache.err != nil {
			return cache.systems, cache.err
		}
		if selected == nil {
			cache.systems, cache.err = db.loadSystems(ctx, window, nil, true)
			return cache.systems, cache.err
		}
	}
	return db.loadSystems(ctx, window, selected, selected == nil)
}

// Neither an imported report nor a standalone SMB observation needs a
// fingerprint or a cached OS on hosts. Include Talos API certificates even
// without a scan fingerprint. The resolver checks eligibility and names.
var hasOSObservation = `EXISTS (SELECT 1 FROM identity_observations o
		WHERE o.host_id = hosts.id AND o.state IN ('', 'open')
		AND (o.source = 'host-os' OR o.evidence @> '[{"signal":"os"}]'))
	OR EXISTS (SELECT 1 FROM certificates cert
		WHERE cert.host_id = hosts.id AND cert.port = ANY(ARRAY[` + osCertificatePorts() + `]::int[]))`

// The prefilter uses only validated port numbers from the embedded catalog.
func osCertificatePorts() string {
	rules := devicetype.OSCertificates()
	ports := make([]string, 0, len(rules))
	for _, rule := range rules {
		ports = append(ports, strconv.Itoa(rule.Port))
	}
	return strings.Join(ports, ",")
}

// Include expired and replaced detections to mask their cached columns.
// Live decisions can disagree after a merge. The surviving row's cached
// pin is then insufficient for automatic use.
var osCandidateCondition = `(hosts.kubernetes_role IN ('cluster_address','service_address') OR
			hosts.id IN (SELECT d.host_id FROM identity_decisions d
				JOIN identity_live_decisions l ON l.decision_id=d.id WHERE d.kind='os') OR
			(NOT COALESCE(hosts.os_source IN ('manual', 'confirmed'), false)
			AND (hosts.os_method IN ('nmap', 'smb') OR ` + hasOSObservation + `)))`

var osCandidatesSQL = "SELECT hosts.id FROM hosts WHERE " + osCandidateCondition

func (db *DB) loadSystems(ctx context.Context, window evidenceWindow, selected []uuid.UUID,
	inventory bool,
) (osProjection, error) {
	tx, err := db.beginSnapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin OS read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	query := osCandidatesSQL
	var args []any
	if inventory {
		// A legacy family with no detection source may predate observations.
		// Never fall back to a cached fingerprint, even after it expires.
		query = `SELECT hosts.id, CASE WHEN os_method IS NULL AND os_detected_at IS NULL
			AND NOT (` + hasOSObservation + `) THEN NULLIF(os_family,'') END FROM hosts WHERE TRUE`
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
	legacy := make(map[uuid.UUID]*string)
	for rows.Next() {
		var id uuid.UUID
		var family *string
		fields := []any{&id}
		if inventory {
			fields = append(fields, &family)
		}
		if err := rows.Scan(fields...); err != nil {
			return nil, fmt.Errorf("read OS host: %w", err)
		}
		if family != nil {
			legacy[id] = family
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read OS hosts: %w", err)
	}
	if len(ids) == 0 {
		return osProjection{}, nil
	}
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	systems, err := db.resolveDetections(ctx, tx, catalog, ids, window, detectionOptions{includePins: true})
	if err != nil {
		return nil, err
	}
	return projectAnswers(systems, legacy), nil
}

func projectAnswers(systems map[uuid.UUID]detectedSystem, legacy map[uuid.UUID]*string) osProjection {
	out := make(osProjection, len(systems))
	for id := range systems {
		system := systems[id]
		a := projectedOS{EstablishedOS: system.facts.OS, group: system.answer.InventoryGroup()}
		if system.answer.State == identity.AnswerUnidentified && a.Applicability != "" &&
			a.group == nil && legacy[id] != nil {
			a.Family, a.group, a.Known = legacy[id], legacy[id], true
		}
		out[id] = a
	}
	return out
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
func (systems osProjection) bindInventory(query string, params *sqlArgs) (bound, family string, err error) {
	type group struct {
		Name    *string
		Applies string
		Known   bool
	}
	entry := "'{}'::jsonb"
	if len(systems) != 0 {
		groups := make(map[uuid.UUID]group, len(systems))
		for id := range systems {
			a := systems[id]
			groups[id] = group{a.group, a.Applicability, a.Known}
		}
		data, err := json.Marshal(groups)
		if err != nil {
			return "", "", fmt.Errorf("encode inventory OS groups: %w", err)
		}
		entry = params.add(string(data)) + "::jsonb -> h.id::text"
	}
	family = "(" + entry + " ->> 'Name')"
	bound = strings.ReplaceAll(query, filterColOSFamily, family)
	bound = strings.ReplaceAll(bound, osKnownColumn, "("+entry+" ->> 'Known')::boolean")
	return strings.ReplaceAll(bound, applicabilityColumn, "("+entry+" ->> 'Applies')"), family, nil
}

func (db *DB) bindOSFamily(ctx context.Context, query string, params *sqlArgs) (string, error) {
	if !needsOS(query) {
		return query, nil
	}
	systems, err := db.inventorySystems(ctx, db.evidenceWindow(time.Now()), nil)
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
