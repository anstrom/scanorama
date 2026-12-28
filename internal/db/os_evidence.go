package db

import (
	"context"
	"database/sql"
	stderrors "errors"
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
	// shownOSSQL reads a shownOS.
	shownOSSQL = osPinnedSQL + `, COALESCE(os_family, ''), COALESCE(os_name, ''), COALESCE(os_version, '')`
)

// shownOS is the OS of a host, and whether an operator set or confirmed it.
type shownOS struct {
	set bool
	identity.OS
}

func (o *shownOS) fields() []any { return []any{&o.set, &o.Family, &o.Name, &o.Version} }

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
				'open_and_closed_tcp', $11::jsonb->'open_and_closed_tcp')))
	FROM held RETURNING id, observed_at`

// insertOSDetection stores the OS that a read of ip detected on a host, and returns
// the ID and time of the observation. The error is sql.ErrNoRows if the read is not
// the host's. The host is locked for the rest of the transaction.
func insertOSDetection(ctx context.Context, tx *sqlx.Tx, ip string, read EvidenceRead, host *Host,
) (id uuid.UUID, at time.Time, err error) {
	err = tx.QueryRowContext(ctx, insertOSDetectionSQL, evidenceArgs(host.ID, ip, read, time.Now(),
		host.OSFamily, host.OSName, host.OSVersion, host.OSConfidence, host.OSDetectedAt, host.OSDetails)...).
		Scan(&id, &at)
	return id, at, err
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
	ids, window := []uuid.UUID{id}, r.db.evidenceWindow(time.Now())
	hosts, err := readResolverHosts(ctx, tx, ids)
	if err != nil {
		return detected, false, err
	}
	live, err := liveDecisions(ctx, tx, ids)
	if err != nil {
		return detected, false, err
	}
	if err := hosts.readObserved(ctx, tx, ids, window, catalog); err != nil {
		return detected, false, err
	}
	in := &hosts[id].ResolverInput
	in.Decisions = live[id]
	return catalog.DetectedOS(in, window.until, window.until.Sub(window.since)), manual, nil
}
