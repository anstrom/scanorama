package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/errors"
)

// Limits on a host's tags, counted after NormalizeHostTags.
const (
	MaxHostTagCount  = 100
	MaxHostTagLength = 50 // in characters
)

// NormalizeHostTag returns the form a host tag is stored and compared in:
// lowercase, without surrounding whitespace. A blank tag becomes "".
func NormalizeHostTag(tag string) string {
	return strings.ToLower(strings.TrimSpace(tag))
}

// NormalizeHostTags normalizes each tag and drops blank and repeated ones,
// keeping the order. It is the only rule for host tags: every HostRepository
// method that takes tags from a caller applies it, and migration 084 applied
// it to the tags stored before. SQL therefore only compares tags exactly; it
// must not fold or trim them, as lower() depends on the database's locale. The
// result is never nil: the tags column refuses NULL.
func NormalizeHostTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		if tag = NormalizeHostTag(tag); tag != "" && !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	return out
}

// checkHostTagLimits reports a validation error when a host with the stored
// tags may not get tags, or stored and tags together if keepStored is set. A
// write that adds a tag must leave a list within both limits. One that adds none
// is always allowed, so that the tags of a host stored before the limits were
// enforced can be removed in steps. Both lists must be normalized.
func checkHostTagLimits(stored, tags []string, keepStored bool) error {
	isNew := func(tag string) bool { return !slices.Contains(stored, tag) }
	if !slices.ContainsFunc(tags, isNew) {
		return nil
	}
	tooLong := func(tag string) bool { return utf8.RuneCountInString(tag) > MaxHostTagLength }
	if i := slices.IndexFunc(tags, tooLong); i >= 0 {
		return errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("tag %d exceeds maximum length of %d characters", i+1, MaxHostTagLength))
	}
	total := len(tags)
	if keepStored {
		if slices.ContainsFunc(stored, tooLong) {
			return errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
				"the host has a tag that exceeds maximum length of %d characters: remove it before adding tags",
				MaxHostTagLength))
		}
		total = len(NormalizeHostTags(slices.Concat(stored, tags)))
	}
	if total > MaxHostTagCount {
		return errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
			"too many tags: the host would have %d, maximum is %d", total, MaxHostTagCount))
	}
	return nil
}

// lockAndCheckHostTags locks the hosts and applies checkHostTagLimits to each.
// The locks keep the stored tags as they were checked until tx ends. Unknown
// IDs are ignored.
func lockAndCheckHostTags(
	ctx context.Context, tx *sql.Tx, ids []uuid.UUID, tags []string, keepStored bool,
) error {
	// In ID order, so that two bulk changes do not deadlock.
	const query = `SELECT id, tags FROM hosts WHERE id = ANY($1::uuid[]) ORDER BY id FOR NO KEY UPDATE`
	rows, err := tx.QueryContext(ctx, query, pq.Array(ids))
	if err != nil {
		return sanitizeDBError("lock host tags", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id uuid.UUID
		var stored pq.StringArray
		if err := rows.Scan(&id, &stored); err != nil {
			return sanitizeDBError("read host tags", err)
		}
		if err := checkHostTagLimits(stored, tags, keepStored); err != nil {
			if len(ids) > 1 {
				return fmt.Errorf("host %s: %w", id, err)
			}
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return sanitizeDBError("read host tags", err)
	}
	return nil
}

// Both take the tags as $1 and the host IDs as $2.
const (
	setHostTagsSQL = `UPDATE hosts SET tags = $1::text[] WHERE id = ANY($2::uuid[])`
	addHostTagsSQL = `UPDATE hosts
		SET tags = (SELECT array_agg(DISTINCT t) FROM unnest(tags || $1::text[]) t)
		WHERE id = ANY($2::uuid[])`
)

// writeHostTags sets the tags of the hosts, or adds to them if keepStored is
// set, and returns how many hosts exist. When the result would break a limit on
// any of them, it changes none.
func (r *HostRepository) writeHostTags(
	ctx context.Context, operation string, ids []uuid.UUID, tags []string, keepStored bool,
) (int64, error) {
	tags = NormalizeHostTags(tags)
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, sanitizeDBError(operation, err)
	}
	defer rollbackTx(tx)

	if err := lockAndCheckHostTags(ctx, tx, ids, tags, keepStored); err != nil {
		return 0, err
	}
	query := setHostTagsSQL
	if keepStored {
		query = addHostTagsSQL
	}
	result, err := tx.ExecContext(ctx, query, pq.Array(tags), pq.Array(ids))
	if err != nil {
		return 0, sanitizeDBError(operation, err)
	}
	n, err := rowsAffected(result, operation)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, sanitizeDBError(operation, err)
	}
	return n, nil
}
