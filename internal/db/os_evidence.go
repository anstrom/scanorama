package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
)

const (
	// identityScope is the scope of every subject of this inventory.
	identityScope = "local"
	// osPinnedSQL holds for a host whose OS an operator set or confirmed.
	osPinnedSQL = `COALESCE(os_source IN ('manual', 'confirmed'), FALSE)`
	// For host queries joined to currentOS, prefer the operator's answer.
	currentFamilySQL = "CASE WHEN " + osPinnedSQL + " THEN hosts.os_family ELSE os.family END"
	currentNameSQL   = "CASE WHEN " + osPinnedSQL + " THEN hosts.os_name ELSE os.name END"
	scanAccuracySQL  = "CASE WHEN " + osPinnedSQL + " THEN hosts.os_confidence ELSE os.accuracy END"
	noOSDetectionSQL = "COALESCE(NULLIF(os.family, ''), os.name, '') = ''"
)

// insertOSDetectionSQL is the only writer of host-os observations. Each has one item.
// Besides the OS, it has what the device type classifier needs of the same detection.
// One without a name, or with nothing certain at all, counts too: it replaces what
// the scan before it found.
const insertOSDetectionSQL = withEvidence + `
	INSERT INTO identity_observations (host_id, observed_at, address, observed_mac, period, source, evidence)
	SELECT id, LEAST($10::timestamptz, clock_timestamp()), $2::inet, (origin).mac, (origin).period, 'host-os',
		jsonb_build_array(jsonb_build_object('signal', 'os', 'family', COALESCE(btrim($6::text), ''),
			'name', COALESCE(btrim($7::text), ''), 'version', COALESCE(btrim($8::text), ''))
			|| jsonb_strip_nulls(jsonb_build_object('accuracy', $9::int, 'device_class', $11::jsonb->'device_class',
				'method', COALESCE($12::text, $11::jsonb->>'method'), 'vendor', $11::jsonb->'vendor',
				'open_and_closed_tcp', $11::jsonb->'open_and_closed_tcp')))
	FROM held RETURNING id, observed_at`

// insertOSDetection stores the OS that a read of ip detected on a host, and returns
// the ID and time of the observation. The error is sql.ErrNoRows if the read is not
// the host's. The host is locked for the rest of the transaction.
func insertOSDetection(ctx context.Context, tx *sqlx.Tx, ip string, read EvidenceRead, host *Host,
) (id uuid.UUID, at time.Time, err error) {
	err = tx.QueryRowContext(ctx, insertOSDetectionSQL, evidenceArgs(host.ID, ip, read, time.Now(),
		host.OSFamily, host.OSName, host.OSVersion, host.OSConfidence, host.OSDetectedAt,
		host.OSDetails, host.OSMethod)...).
		Scan(&id, &at)
	return id, at, err
}

// currentOS is a lateral join for a query of hosts with the arguments of
// evidenceAt.eligible. os has the latest detection at the address of the host, and
// nothing if it is not eligible. The OS columns are only for display, unless
// osPinnedSQL holds: then they have the operator's answer.
var currentOS = currentOSWithin("$2", "$3")

func currentOSWithin(since, until string) string {
	return `LEFT JOIN LATERAL (
		SELECT latest.observed_at, latest.evidence->0->>'family' AS family, latest.evidence->0->>'name' AS name,
		       (latest.evidence->0->>'accuracy')::int AS accuracy, latest.evidence->0->>'device_class' AS device_class,
		       latest.evidence->0->>'open_and_closed_tcp' AS open_and_closed_tcp
		FROM (
			SELECT o.* FROM identity_observations o
			WHERE o.host_id = hosts.id AND o.address = hosts.ip_address AND o.state = ''
			  AND o.source = 'host-os' AND o.observed_at <= ` + until + `
			ORDER BY o.period DESC NULLS LAST, o.observed_at DESC, o.id DESC LIMIT 1
		) latest
		WHERE ` + latestObservation("''", "0").eligibleWithin(since, until) + `
	) os ON true`
}

// lockDetectedOS locks a host and returns the answer of the resolver about its OS
// without the operator's pins. manual is true if the shown OS was set by hand.
func (r *HostRepository) lockDetectedOS(ctx context.Context, tx *sqlx.Tx, catalog *identity.Catalog, id uuid.UUID,
) (detected identity.OSAnswer, manual bool, err error) {
	err = tx.QueryRowContext(ctx, `
		SELECT os_source IS NOT DISTINCT FROM 'manual' FROM hosts WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&manual)
	if stderrors.Is(err, sql.ErrNoRows) {
		return detected, false, errors.ErrNotFoundWithID("host", id.String())
	}
	if err != nil {
		return detected, false, sanitizeDBError("lock host for os confirmation", err)
	}
	answers, err := r.detectedSystems(ctx, tx, catalog, []uuid.UUID{id})
	return answers[id].answer, manual, err
}

// detectedSystem keeps the ID of the scan so we can display its original name
// and accuracy. Family and version come from the agreement between sources.
type detectedSystem struct {
	answer identity.OSAnswer
	scan   string
}

func (r *HostRepository) detectedSystems(ctx context.Context, tx *sqlx.Tx, catalog *identity.Catalog,
	ids []uuid.UUID,
) (map[uuid.UUID]detectedSystem, error) {
	return resolveDetections(ctx, tx, catalog, ids, r.db.evidenceWindow(time.Now()))
}

func resolveDetections(ctx context.Context, tx rowsQueryer, catalog *identity.Catalog,
	ids []uuid.UUID, window evidenceWindow,
) (map[uuid.UUID]detectedSystem, error) {
	devices, err := identity.DefaultDeviceRecognition()
	if err != nil {
		return nil, err
	}
	hosts, err := readResolverHosts(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	live, err := liveDecisions(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	if err := hosts.readReports(ctx, tx, ids, window, ResolverRules{Catalog: catalog, Devices: devices}); err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]detectedSystem, len(ids))
	for id, h := range hosts {
		h.Decisions = live[id]
		answer := catalog.DetectedOS(&h.ResolverInput, window.until, window.until.Sub(window.since))
		var scan string
		if e := answer.Evidence; e != nil && e.Source == identity.NmapSource && answer.Label != nil {
			// Of scans at the same time the one with the highest ID counts.
			for i := range h.Reports {
				report := &h.Reports[i]
				if report.Source == e.Source && report.ObservedAt.Equal(e.ObservedAt) {
					scan = max(scan, report.ID)
				}
			}
		}
		out[id] = detectedSystem{answer, scan}
	}
	return out, nil
}

// showDetectedOS restores the same eligible OS that confirmation sees. It runs
// with the hosts locked. DetectedOS ignores pins but respects rejections, including
// a rejection just written by Decide. Without an accepted answer the fields clear.
// A bulk reset only touches pinned hosts. A rejection also changes unpinned hosts.
func (r *HostRepository) showDetectedOS(ctx context.Context, tx *sqlx.Tx, ids []uuid.UUID, onlyPinned bool) error {
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return err
	}
	systems, err := r.detectedSystems(ctx, tx, catalog, ids)
	if err != nil {
		return err
	}
	type restoredOS struct {
		ID      uuid.UUID  `json:"id"`
		Scan    string     `json:"scan,omitempty"`
		Family  *string    `json:"family"`
		Name    *string    `json:"name"`
		Version *string    `json:"version"`
		At      *time.Time `json:"observed_at"`
	}
	rows := make([]restoredOS, 0, len(systems))
	for id := range systems {
		system := systems[id]
		row := restoredOS{ID: id}
		if a := system.answer; a.State == identity.AnswerAccepted {
			row.Scan, row.Family, row.Name, row.Version = system.scan, a.Family, a.Label, a.Version
			row.At = &a.Evidence.ObservedAt
		}
		rows = append(rows, row)
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return fmt.Errorf("encode detected OS: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE hosts h SET os_source = NULL, os_details = h.os_details - 'manual_reason',
			os_family = d.family, os_name = NULLIF(COALESCE(o.evidence->0->>'name', d.name), ''),
			os_version = d.version, os_confidence = (o.evidence->0->>'accuracy')::int,
			os_detected_at = d.observed_at
		FROM jsonb_to_recordset($1::jsonb) d(id uuid, scan uuid, family text, name text,
			version text, observed_at timestamptz)
		LEFT JOIN identity_observations o ON o.id = d.scan
		WHERE h.id = d.id AND (NOT $2 OR h.os_source IN ('manual', 'confirmed'))`, string(data), onlyPinned)
	return sanitizeDBError("restore detected OS", err)
}
