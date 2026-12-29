package db

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/oui"
)

// enrichment_host locks and returns the host only if it still holds the
// probed address without a pending MAC conflict (migration 086).
const checkProbeHost = "SELECT 1 FROM enrichment_host($1, $2)"

// withHeldHost supplies the host ID to INSERT ... SELECT ... FROM held.
func withHeldHost(id, ip string) string {
	return "WITH held AS (SELECT enrichment_host(" + id + ", " + ip + ") AS id)"
}

// EvidenceRead is one read of an address: when it began and who answered.
// Everything the read returned is stored, or refused, with it (see evidenceOwner).
type EvidenceRead struct {
	// Snapshot is what the database had committed when the read began (see
	// HostRepository.ScanSnapshot). A change of the address after it refuses the
	// read. Without one the read is stored, but never counts.
	Snapshot string
	// MAC is the one that answered, "" when the reader did not see it.
	MAC string
	// ObservedAt is when the read began.
	ObservedAt time.Time
}

// BeginRead marks the start of a read of any port. Take it before connecting.
func (r *BannerRepository) BeginRead(ctx context.Context) (EvidenceRead, error) {
	return r.db.beginRead(ctx)
}

func (db *DB) beginRead(ctx context.Context) (EvidenceRead, error) {
	var read EvidenceRead
	if err := db.QueryRowContext(ctx, "SELECT pg_current_snapshot()::text").Scan(&read.Snapshot); err != nil {
		return EvidenceRead{}, sanitizeDBError("begin evidence read", err)
	}
	read.ObservedAt = time.Now()
	return read, nil
}

// MaxClockSkew is how far ahead of this server's clock a reader's may be.
const MaxClockSkew = 5 * time.Minute

// observationTime is when a value was read, as given by its reader, and nil when
// that is unknown: not given, or too far in the future to be clock skew.
func observationTime(observed, now time.Time) *time.Time {
	if observed.IsZero() || observed.After(now.Add(MaxClockSkew)) {
		return nil
	}
	if observed.After(now) {
		observed = now
	}
	observed = observed.UTC().Truncate(time.Microsecond)
	return &observed
}

// evidenceOwner is the one ownership check of every write of evidence and port
// states (evidence_owner in migration 102). With the arguments of evidenceArgs it
// locks the host that what was read belongs to, and returns it with the origin to
// store. No row means that the read is not the host's.
const evidenceOwner = "evidence_owner($2::inet, $3::pg_snapshot, $5::timestamptz, $1::uuid, $4::macaddr)"

// withEvidence supplies the host ID and the origin of a read to INSERT ... SELECT
// ... FROM held.
const withEvidence = "WITH held AS (SELECT owner AS id, origin FROM " + evidenceOwner + ")"

// evidenceArgs are $1 to $5 of evidenceOwner, followed by values, from $6 on. The
// host is uuid.Nil for whichever one held the address when the read began.
func evidenceArgs(host uuid.UUID, ip string, read EvidenceRead, now time.Time, values ...any) []any {
	var selected *uuid.UUID
	if host != uuid.Nil {
		selected = &host
	}
	var snapshot *string
	var observed *time.Time
	if read.Snapshot != "" {
		snapshot, observed = &read.Snapshot, observationTime(read.ObservedAt, now)
	}
	return append([]any{selected, ip, snapshot, read.mac(), observed}, values...)
}

// mac is the MAC that answered, nil when it is not known.
func (read EvidenceRead) mac() *string {
	parsed, err := net.ParseMAC(read.MAC)
	if err != nil {
		return nil
	}
	mac := parsed.String()
	return &mac
}

// lockEvidenceOwner locks the owner of a read for the rest of the transaction q.
// origin is its evidence_origin, NULL when the read does not count. held is false
// when the read is not the host's.
func lockEvidenceOwner(ctx context.Context, q queryExecer, host uuid.UUID, ip string, read EvidenceRead,
) (owner uuid.UUID, origin sql.NullString, held bool, err error) {
	err = q.QueryRowContext(ctx, "SELECT owner, origin FROM "+evidenceOwner,
		evidenceArgs(host, ip, read, time.Now())...).Scan(&owner, &origin)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, origin, false, nil
	}
	if err != nil {
		return uuid.Nil, origin, false, sanitizeDBError("lock evidence owner", err)
	}
	return owner, origin, true, nil
}

// RecordLateSighting returns the owner of a late report and dates a matching
// adapter under the same lock. A report can still supply ports when neither
// MAC is known, but cannot teach a host a MAC or change its status.
func (r *HostRepository) RecordLateSighting(ctx context.Context, ip string, read EvidenceRead) (uuid.UUID, error) {
	// FOR UPDATE returns the current row even if another writer learned
	// the first MAC while evidence_owner waited. Compare only after that.
	const query = withEvidence + `, current_host AS (
		SELECT h.id, h.mac_address, (held.origin).observed_at AS seen
		FROM held JOIN hosts h ON h.id = held.id
		WHERE (held.origin).observed_at IS NOT NULL
		FOR UPDATE OF h
	), matched AS (
		SELECT id, seen FROM current_host WHERE mac_address IS NOT DISTINCT FROM $4::macaddr
	)
	SELECT id FROM matched CROSS JOIN LATERAL record_adapter_sighting($2,$4,$6,matched.seen,$3)`
	var owner uuid.UUID
	err := r.db.GetContext(ctx, &owner, query, evidenceArgs(uuid.Nil, ip, read, time.Now(), oui.VendorFor(read.MAC))...)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, sanitizeDBError("record late scan sighting", err)
	}
	return owner, nil
}

// notOlder is true in a conflict update when the new record in the origin column
// was not read before the stored one. One of another period of the address is older
// whatever its time, since only the current period is written. A record of unknown
// origin replaces only another one.
func notOlder(table, column string) string {
	stored, written := "("+table+"."+column+")", "(EXCLUDED."+column+")"
	return "(" + stored + ".observed_at IS NULL OR COALESCE(" +
		endedPeriod(table+"."+column, written+".address", written+".period") +
		" OR " + written + ".observed_at >= " + stored + ".observed_at, false))"
}

// endedPeriod is true when the origin in column is of another period than the given
// current one of its host's address, and NULL when the origin is unknown.
func endedPeriod(column, address, period string) string {
	return "(((" + column + ").address, (" + column + ").period) <> (" + address + ", " + period + "))"
}

// evidenceWritten reports whether the read was dealt with: written, or older than
// what is stored. It is false when the host does not own it.
func evidenceWritten(ctx context.Context, q queryExecer, result sql.Result, err error, action string,
	host uuid.UUID, ip string, read EvidenceRead,
) (bool, error) {
	written, err := anyRows(result, err, action)
	if err != nil || written {
		return written, err
	}
	_, _, held, err := lockEvidenceOwner(ctx, q, host, ip, read)
	return held, err
}

// anyRows reports whether a conditional write wrote something. action names the
// write in an error.
func anyRows(result sql.Result, err error, action string) (bool, error) {
	if err != nil {
		return false, sanitizeDBError(action, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, sanitizeDBError(action, err)
	}
	return n > 0, nil
}
