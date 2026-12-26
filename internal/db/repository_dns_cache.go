// Package db provides typed repository for the DNS lookup cache.
package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// DNSCacheEntry is one row of the dns_cache table: one resolved value for a
// lookup key in one direction. An empty ResolvedValue means the lookup gave no
// value: it failed with LastError or, when that is nil, there are no records.
type DNSCacheEntry struct {
	ID            uuid.UUID
	Direction     string
	LookupKey     string
	ResolvedValue string
	ResolvedAt    time.Time
	TTLSeconds    int
	LastError     *string
}

// DNSCacheAnswer is the complete result of one lookup. Without Values the key
// has no records or, with a LastError, the lookup failed. The TTL of such an
// answer doubles each time it follows an expired one, up to MaxTTLSeconds.
type DNSCacheAnswer struct {
	Direction     string
	LookupKey     string
	Values        []string
	TTLSeconds    int
	MaxTTLSeconds int
	LastError     *string
}

// DNSCacheRepository stores and retrieves cached DNS lookups.
type DNSCacheRepository struct {
	db *DB
}

// NewDNSCacheRepository creates a new DNSCacheRepository.
func NewDNSCacheRepository(db *DB) *DNSCacheRepository {
	return &DNSCacheRepository{db: db}
}

// List returns every cached entry for direction and key, freshest first.
func (r *DNSCacheRepository) List(ctx context.Context, direction, key string) ([]DNSCacheEntry, error) {
	const query = `
		SELECT id, direction, lookup_key, resolved_value, resolved_at,
		       ttl_seconds, last_error
		FROM dns_cache
		WHERE direction = $1 AND lookup_key = $2
		ORDER BY resolved_at DESC`

	return r.query(ctx, "list dns cache entries", false, query, direction, key)
}

// ListStale returns up to 500 entries whose TTL has expired, oldest first.
// A row that cannot be read is left out, so one bad row does not stop the
// rest of the cache from being refreshed.
func (r *DNSCacheRepository) ListStale(ctx context.Context) ([]DNSCacheEntry, error) {
	const query = `
		SELECT id, direction, lookup_key, resolved_value, resolved_at,
		       ttl_seconds, last_error
		FROM dns_cache
		WHERE resolved_at + (ttl_seconds * interval '1 second') < NOW()
		ORDER BY resolved_at ASC
		LIMIT 500`

	return r.query(ctx, "list stale dns cache entries", true, query)
}

func (r *DNSCacheRepository) query(
	ctx context.Context, op string, skipUnreadable bool, query string, args ...any,
) ([]DNSCacheEntry, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()

	var entries []DNSCacheEntry
	for rows.Next() {
		var e DNSCacheEntry
		if err := rows.Scan(
			&e.ID, &e.Direction, &e.LookupKey, &e.ResolvedValue,
			&e.ResolvedAt, &e.TTLSeconds, &e.LastError,
		); err != nil {
			if skipUnreadable {
				continue
			}
			return nil, fmt.Errorf("%s: scan row: %w", op, err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return entries, nil
}

// Replace stores answer as the only one for its direction and key: values the
// answer does not contain are deleted, the others are inserted or refreshed.
// One statement does both, so readers never see a partial answer. Writers of the
// same key take turns, so the rows of two answers never mix.
//
// An answer without values doubles the TTL of an expired one before it, and
// keeps the TTL of one that has not expired, which a concurrent lookup stored.
// An answer with values deletes that row, so the next one starts over.
func (r *DNSCacheRepository) Replace(ctx context.Context, answer *DNSCacheAnswer) error {
	// The lock is a statement of its own: the next one then sees the rows that
	// the previous holder committed.
	const lock = `SELECT pg_advisory_xact_lock(hashtextextended($1::text || ':' || $2::text, 0))`
	const query = `
		WITH superseded AS (
		    DELETE FROM dns_cache
		    WHERE direction = $1::text AND lookup_key = $2::text
		      AND resolved_value <> ALL($3::text[])
		)
		INSERT INTO dns_cache
		    (direction, lookup_key, resolved_value, resolved_at, ttl_seconds, last_error)
		SELECT DISTINCT $1::text, $2::text, v, NOW(), $4::int, $5::text
		FROM unnest($3::text[]) AS v
		ON CONFLICT ON CONSTRAINT uq_dns_cache_entry DO UPDATE SET
		    resolved_at  = EXCLUDED.resolved_at,
		    ttl_seconds  = CASE
		        WHEN EXCLUDED.resolved_value <> '' THEN EXCLUDED.ttl_seconds
		        WHEN dns_cache.resolved_at + (dns_cache.ttl_seconds * interval '1 second') > NOW()
		            THEN GREATEST(EXCLUDED.ttl_seconds, LEAST(dns_cache.ttl_seconds, $6::int))
		        ELSE GREATEST(EXCLUDED.ttl_seconds, LEAST(dns_cache.ttl_seconds * 2, $6::int))
		        END,
		    last_error   = EXCLUDED.last_error`

	values := answer.Values
	if len(values) == 0 {
		values = []string{""}
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("replace dns cache entries: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, lock, answer.Direction, answer.LookupKey); err != nil {
		return fmt.Errorf("replace dns cache entries: lock key: %w", err)
	}
	if _, err := tx.ExecContext(ctx, query,
		answer.Direction, answer.LookupKey, pq.Array(values), answer.TTLSeconds, answer.LastError,
		answer.MaxTTLSeconds,
	); err != nil {
		return fmt.Errorf("replace dns cache entries: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("replace dns cache entries: commit: %w", err)
	}
	return nil
}

// Delete removes every entry for direction and key.
func (r *DNSCacheRepository) Delete(ctx context.Context, direction, key string) error {
	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM dns_cache WHERE direction = $1 AND lookup_key = $2`, direction, key,
	); err != nil {
		return fmt.Errorf("delete dns cache entries: %w", err)
	}
	return nil
}

// DeleteAll empties the cache.
func (r *DNSCacheRepository) DeleteAll(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM dns_cache`); err != nil {
		return fmt.Errorf("delete all dns cache entries: %w", err)
	}
	return nil
}
