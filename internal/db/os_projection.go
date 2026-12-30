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
type osProjection map[uuid.UUID]identity.OSAnswer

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
	if cache, ok := ctx.Value(exportOSKey{}).(*exportOS); ok {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		// An OS filter may already have resolved this page while ordering IDs.
		if cache.systems != nil || cache.err != nil {
			return cache.systems, cache.err
		}
		if selected == nil {
			cache.systems, cache.err = db.loadSystems(ctx, window, nil)
			return cache.systems, cache.err
		}
	}
	return db.loadSystems(ctx, window, selected)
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
var osCandidateCondition = `(hosts.kubernetes_role IN ('cluster_address','service_address') OR
			(NOT COALESCE(hosts.os_source IN ('manual', 'confirmed'), false)
			AND (hosts.os_method IN ('nmap', 'smb') OR ` + hasOSObservation + `)))`

var osCandidatesSQL = "SELECT hosts.id FROM hosts WHERE " + osCandidateCondition

func (db *DB) loadSystems(ctx context.Context, window evidenceWindow, selected []uuid.UUID) (osProjection, error) {
	tx, err := db.beginSnapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin OS read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	query := osCandidatesSQL
	var args []any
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
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	systems, err := db.resolveDetections(ctx, tx, catalog, ids, window, nil)
	if err != nil {
		return nil, err
	}
	out := make(osProjection, len(systems))
	for id := range systems {
		out[id] = systems[id].answer
	}
	return out, nil
}

// familySQL binds the answer by host ID. A present key with a null value
// means the family is unknown, even if the scanner cached a family.
func (systems osProjection) familySQL(params *sqlArgs, id, fallback string) (string, error) {
	return systems.bindFamilies(params, id, fallback, func(a identity.OSAnswer) *string { return a.Family })
}

// Inventory views can group by a suggested family. Knowledge scores and
// automated scans use familySQL so a guess cannot become evidence.
func (systems osProjection) bindFamilies(
	params *sqlArgs, id, fallback string, family func(identity.OSAnswer) *string,
) (string, error) {
	if len(systems) == 0 {
		return fallback, nil
	}
	families := make(map[uuid.UUID]*string, len(systems))
	for id := range systems {
		families[id] = family(systems[id])
	}
	data, err := json.Marshal(families)
	if err != nil {
		return "", fmt.Errorf("encode OS families: %w", err)
	}
	arg := params.add(string(data)) + "::jsonb"
	key := id + "::text"
	return "(CASE WHEN " + arg + " ? " + key + " THEN " + arg + " ->> " + key + " ELSE " + fallback + " END)", nil
}

// bindOSFamily replaces only the fixed column expression emitted by the
// filter builder. User values stay in parameters.
func (db *DB) bindOSFamily(ctx context.Context, query string, params *sqlArgs) (string, error) {
	if !strings.Contains(query, filterColOSFamily) {
		return query, nil
	}
	systems, err := db.operatingSystems(ctx, db.evidenceWindow(time.Now()), nil)
	if err != nil {
		return "", err
	}
	column, err := systems.bindFamilies(params, "h.id", filterColOSFamily, identity.OSAnswer.DisplayFamily)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(query, filterColOSFamily, column), nil
}

// apply replaces all release fields together. A scan's confidence does
// not describe an OS from another source or a family inferred from a device.
func (systems osProjection) apply(host *Host) {
	if a, ok := systems[host.ID]; ok {
		host.OSFamily, host.OSName, host.OSVersion = a.Family, a.Label, a.Version
		host.OSConfidence = a.ScanAccuracy()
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
		resolved, err := db.operatingSystems(ctx, window, ids)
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
