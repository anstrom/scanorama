// Package db provides typed repository for the DNS lookup cache.
package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// DNSCacheEntry is one row of the dns_cache table: one resolved value for a
// lookup key in one direction. An empty ResolvedValue is a cached failure.
type DNSCacheEntry struct {
	ID            uuid.UUID
	Direction     string
	LookupKey     string
	ResolvedValue string
	ResolvedAt    time.Time
	TTLSeconds    int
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

// Upsert inserts an entry, or on a conflict of (direction, lookup_key,
// resolved_value) refreshes its resolved_at, ttl_seconds and last_error.
// A nil ID is replaced with a new one.
func (r *DNSCacheRepository) Upsert(ctx context.Context, e *DNSCacheEntry) error {
	const query = `
		INSERT INTO dns_cache
		    (id, direction, lookup_key, resolved_value, resolved_at, ttl_seconds, last_error)
		VALUES
		    ($1, $2, $3, $4, NOW(), $5, $6)
		ON CONFLICT ON CONSTRAINT uq_dns_cache_entry DO UPDATE SET
		    resolved_at  = EXCLUDED.resolved_at,
		    ttl_seconds  = EXCLUDED.ttl_seconds,
		    last_error   = EXCLUDED.last_error`

	if e.ID == uuid.Nil {
		e.ID = uuid.New()
	}
	if _, err := r.db.ExecContext(ctx, query,
		e.ID, e.Direction, e.LookupKey, e.ResolvedValue, e.TTLSeconds, e.LastError,
	); err != nil {
		return fmt.Errorf("upsert dns cache entry: %w", err)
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
