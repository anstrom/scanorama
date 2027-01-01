package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"slices"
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
)

// insertOSDetectionSQL is the only writer of host-os observations. Each has one item.
// Besides the OS, it has what the device type classifier needs of the same detection.
// One without a name, or with nothing certain at all, counts too: it replaces what
// the scan before it found.
// Store an accompanying SMB report under its own source. Replacement of
// the fingerprint on a later run must not also retire that report.
const insertOSDetectionSQL = withEvidence + `, smb AS (
	INSERT INTO identity_observations (host_id, observed_at, address, observed_mac, period, source, evidence)
	SELECT id, LEAST($10::timestamptz, clock_timestamp()), $2::inet, (origin).mac, (origin).period, 'smb',
		jsonb_build_array(jsonb_build_object('signal', 'os', 'family', $11::jsonb->>'smb_family',
			'name', $11::jsonb->>'smb_os', 'method', 'smb'))
	FROM held WHERE COALESCE($11::jsonb->>'smb_os','') <> '' AND COALESCE($11::jsonb->>'smb_family','') <> ''
	)
	INSERT INTO identity_observations (host_id, observed_at, address, observed_mac, period, source, evidence)
	SELECT id, LEAST($10::timestamptz, clock_timestamp()), $2::inet, (origin).mac, (origin).period,
		CASE WHEN COALESCE($12::text, $11::jsonb->>'method') = 'smb' THEN 'smb' ELSE 'host-os' END,
		jsonb_build_array(jsonb_build_object('signal', 'os', 'family', COALESCE(btrim($6::text), ''),
			'name', COALESCE(btrim($7::text), ''), 'version', COALESCE(btrim($8::text), ''))
			|| jsonb_strip_nulls(jsonb_build_object('accuracy', $9::int, 'device_class', $11::jsonb->'device_class',
				'method', COALESCE($12::text, $11::jsonb->>'method'), 'vendor', $11::jsonb->'vendor',
				'ambiguous_classes', $11::jsonb->'ambiguous_classes', 'match_names', $11::jsonb->'match_names',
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

// Return the direct reply first, along with the eligible fingerprint if both
// exist. Rules and the resolver use ObservedItem.ReplacesSMB to choose between them.
// Renewal uses the most recent check of either kind, even a failed fingerprint.
// The resolver separately decides which OS the inventory can show.
// host-os and smb rows (state=”) are written only by insertOSDetectionSQL
// without a port.
func currentOSWithin(since, until string) string {
	return currentOSInPeriod(since, until, "")
}

func currentOSInPeriod(since, until, heldPeriod string) string {
	elig := latestObservation("", "")
	if heldPeriod != "" {
		elig = elig.inPeriod(heldPeriod)
	}
	return `LEFT JOIN LATERAL (
		SELECT latest.observed_at, max(latest.observed_at) OVER () AS checked_at,
		       latest.is_smb AS smb,
		       latest.evidence->0->>'family' AS family, latest.evidence->0->>'name' AS name,
		       (latest.evidence->0->>'accuracy')::int AS accuracy, latest.evidence->0->>'device_class' AS device_class,
		       latest.evidence->0->>'open_and_closed_tcp' AS open_and_closed_tcp,
		       lead(jsonb_build_object('at', latest.observed_at, 'guess', latest.evidence->0))
		           OVER (ORDER BY latest.is_smb DESC) AS fingerprint
		FROM (
			SELECT DISTINCT ON (is_smb) o.*,
			       (o.source = 'smb' OR o.evidence->0->>'method' = 'smb') IS TRUE AS is_smb
			FROM identity_observations o
			WHERE o.host_id = hosts.id AND o.address = hosts.ip_address AND o.state = ''
			  AND o.source IN ('host-os', 'smb') AND o.observed_at <= ` + until + `
			ORDER BY is_smb, o.period DESC NULLS LAST, o.observed_at DESC, o.id DESC
		) latest
		WHERE ` + elig.eligibleWithin(since, until) + `
		ORDER BY latest.is_smb DESC, latest.observed_at DESC LIMIT 1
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
	facts  identity.Established
	answer identity.OSAnswer
	scan   string
}

func (r *HostRepository) detectedSystems(ctx context.Context, tx *sqlx.Tx, catalog *identity.Catalog,
	ids []uuid.UUID,
) (map[uuid.UUID]detectedSystem, error) {
	return r.db.resolveDetections(ctx, tx, catalog, ids, r.db.evidenceWindow(time.Now()), detectionOptions{})
}

// Both scan planning and classification reuse current evidence. Only a
// classifier refresh must ignore its own previous inferred role.
type detectionOptions struct {
	evidence    map[uuid.UUID]*HostEvidence
	classifying bool
	includePins bool
}

func (db *DB) resolveDetections(ctx context.Context, tx rowsQueryer, catalog *identity.Catalog,
	ids []uuid.UUID, window evidenceWindow, opts detectionOptions,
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
	active := SupportCatalog{Rules: ResolverRules{Catalog: catalog, Devices: devices}, Products: catalog.ProductInfo}
	if db.identityCatalog != nil {
		active, err = db.identityCatalog(ctx)
		if err != nil {
			return nil, err
		}
	}
	for id, h := range hosts {
		h.Decisions = live[id]
		if active.Hidden != nil {
			h.Decisions = slices.DeleteFunc(h.Decisions, active.Hidden)
		}
	}
	if opts.evidence == nil {
		err = hosts.readReports(ctx, tx, ids, window, active.Rules)
	} else if err = hosts.readObserved(ctx, tx, ids, window, active.Rules.Catalog, nil); err == nil {
		err = hosts.addEvidence(opts.evidence, active.Rules, opts.classifying)
	}
	if err != nil {
		return nil, err
	}
	duration := window.until.Sub(window.since)
	out := make(map[uuid.UUID]detectedSystem, len(ids))
	for id, h := range hosts {
		device := active.Products.Device(&h.ResolverInput, window.until, duration, opts.includePins)
		answer := device.Identity.OS
		out[id] = detectedSystem{
			facts:  device.Established,
			answer: answer, scan: acceptedScan(&answer, h.Reports),
		}
	}
	return out, nil
}

func acceptedScan(answer *identity.OSAnswer, reports []identity.Report) string {
	var scan string
	if e := answer.Evidence; e != nil && e.Source == identity.NmapSource && answer.Label != nil {
		// Of scans at the same time the one with the highest ID counts.
		for i := range reports {
			report := &reports[i]
			if report.Source == e.Source && report.ObservedAt.Equal(e.ObservedAt) {
				scan = max(scan, report.ID)
			}
		}
	}
	return scan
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
		if a := system.answer; a.State == identity.AnswerAccepted && *a.Source != identity.SourceCatalog {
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
			os_family = d.family, os_name = NULLIF(left(COALESCE(o.evidence->0->>'name', d.name), 255), ''),
			os_version = d.version, os_confidence = (o.evidence->0->>'accuracy')::int,
			os_detected_at = d.observed_at
		FROM jsonb_to_recordset($1::jsonb) d(id uuid, scan uuid, family text, name text,
			version text, observed_at timestamptz)
		LEFT JOIN identity_observations o ON o.id = d.scan
		WHERE h.id = d.id AND (NOT $2 OR h.os_source IN ('manual', 'confirmed'))`, string(data), onlyPinned)
	return sanitizeDBError("restore detected OS", err)
}
