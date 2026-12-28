package db

import (
	"context"
	"database/sql"
	"net"
	"time"

	"github.com/google/uuid"
)

// enrichment_host locks and returns the host only if it still holds the
// probed address without a pending MAC conflict (migration 086).
const checkProbeHost = "SELECT 1 FROM enrichment_host($1, $2)"

// withHeldHost supplies the host ID to INSERT ... SELECT ... FROM held.
func withHeldHost(id, ip string) string {
	return "WITH held AS (SELECT enrichment_host(" + id + ", " + ip + ") AS id)"
}

// EvidenceRead is one read of a port: when it began and who held the address then.
// Everything the read returned is stored, or refused, with it.
type EvidenceRead struct {
	// Snapshot is what the database had committed when the read began (see
	// HostRepository.ScanSnapshot). A change of the address after it refuses the read.
	Snapshot string
	// MAC is the one that answered, "" when the reader did not see it.
	MAC string
	// ObservedAt is when the read began.
	ObservedAt time.Time
}

// BeginRead marks the start of a read of any port. Take it before connecting.
func (r *BannerRepository) BeginRead(ctx context.Context) (EvidenceRead, error) {
	var read EvidenceRead
	if err := r.db.QueryRowContext(ctx, "SELECT pg_current_snapshot()::text").Scan(&read.Snapshot); err != nil {
		return EvidenceRead{}, sanitizeDBError("begin evidence read", err)
	}
	read.ObservedAt = time.Now()
	return read, nil
}

// maxClockSkew is how far ahead of this server's clock a reader's may be.
const maxClockSkew = 5 * time.Minute

// observationTime is when a value was read, as given by its reader, and nil when
// that is unknown: not given, or too far in the future to be clock skew.
func observationTime(observed, now time.Time) *time.Time {
	if observed.IsZero() || observed.After(now.Add(maxClockSkew)) {
		return nil
	}
	if observed.After(now) {
		observed = now
	}
	observed = observed.UTC().Truncate(time.Microsecond)
	return &observed
}

// lockEvidenceOwner locks the host $1 if what was read at address $2 since the
// snapshot $3 by a device with MAC $4 is its own (migration 102).
const lockEvidenceOwner = "SELECT 1 FROM evidence_owner($2, $3::pg_snapshot, $1, $4::macaddr)"

// withEvidence supplies the host ID and the origin of a read to INSERT ... SELECT
// ... FROM held, from the arguments of evidenceArgs. Without a snapshot or a time
// the origin is unknown.
const withEvidence = `WITH held AS (
		SELECT o.owner AS id, CASE WHEN $3::pg_snapshot IS NOT NULL AND $5::timestamptz IS NOT NULL
			THEN ROW($2::inet, o.mac, $5::timestamptz, o.period)::evidence_origin END AS origin
		FROM evidence_owner($2, $3::pg_snapshot, $1, $4::macaddr) o
	)`

// ownerArgs are $1 to $4 of lockEvidenceOwner and withEvidence.
func ownerArgs(host uuid.UUID, ip string, read EvidenceRead) []any {
	var snapshot, mac *string
	if read.Snapshot != "" {
		snapshot = &read.Snapshot
	}
	if parsed, err := net.ParseMAC(read.MAC); err == nil {
		text := parsed.String()
		mac = &text
	}
	return []any{host, ip, snapshot, mac}
}

// evidenceArgs are $1 to $5 of withEvidence, followed by values, from $6 on.
func evidenceArgs(host uuid.UUID, ip string, read EvidenceRead, now time.Time, values ...any) []any {
	return append(append(ownerArgs(host, ip, read), observationTime(read.ObservedAt, now)), values...)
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
	var held bool
	err = q.QueryRowContext(ctx, "SELECT EXISTS ("+lockEvidenceOwner+")", ownerArgs(host, ip, read)...).Scan(&held)
	if err != nil {
		return false, sanitizeDBError(action, err)
	}
	return held, nil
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
