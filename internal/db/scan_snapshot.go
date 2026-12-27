package db

import (
	"context"
	"math"
	"strconv"
	"strings"

	"github.com/anstrom/scanorama/internal/errors"
)

// snapshotFields is how many colon-separated fields a snapshot has: xmin,
// xmax and the list of transactions in progress.
const snapshotFields = 3

// CheckScanSnapshot tells whether snapshot can stand for the moment before a
// scan that ran elsewhere: one ScanSnapshot returned earlier and a scanner
// handed back with its report. It returns a validation error for a value
// that is not a snapshot, and for one from after this database's present
// state. Such a snapshot would count every address change as older than the
// scan, and so guard nothing.
//
// A snapshot is not secret and not signed: whoever may import a scan may
// also make one up. An older one than the scan's only leaves more results
// out.
func (r *HostRepository) CheckScanSnapshot(ctx context.Context, snapshot string) error {
	if !wellFormedSnapshot(snapshot) {
		return errors.NewScanError(errors.CodeValidation, "the scan snapshot is not one this server gave")
	}
	const query = `SELECT pg_snapshot_xmax($1::pg_snapshot) <= pg_snapshot_xmax(pg_current_snapshot())`
	var known bool
	if err := r.db.GetContext(ctx, &known, query, snapshot); err != nil {
		return sanitizeDBError("check scan snapshot", err)
	}
	if !known {
		return errors.NewScanError(errors.CodeValidation,
			"the scan snapshot is ahead of this server's database, so it is not one this server gave")
	}
	return nil
}

// wellFormedSnapshot reports whether s reads as a pg_snapshot the way
// PostgreSQL reads one: xmin:xmax:xip,xip,... with 0 < xmin <= xmax and
// every xip in [xmin, xmax), in ascending order. It is checked here so that
// what a client sent never fails the cast in a query.
func wellFormedSnapshot(s string) bool {
	fields := strings.Split(s, ":")
	if len(fields) != snapshotFields {
		return false
	}
	xmin, okMin := parseTransactionID(fields[0])
	xmax, okMax := parseTransactionID(fields[1])
	if !okMin || !okMax || xmin == 0 || xmin > xmax {
		return false
	}
	if fields[2] == "" {
		return true
	}
	var last uint64
	for field := range strings.SplitSeq(fields[2], ",") {
		xip, ok := parseTransactionID(field)
		if !ok || xip < xmin || xip >= xmax || xip < last {
			return false
		}
		last = xip
	}
	return true
}

// parseTransactionID reads a transaction ID written in decimal digits only.
// PostgreSQL takes none above the largest signed 64-bit number.
func parseTransactionID(s string) (uint64, bool) {
	id, err := strconv.ParseUint(s, 10, 64)
	return id, err == nil && id <= math.MaxInt64
}
