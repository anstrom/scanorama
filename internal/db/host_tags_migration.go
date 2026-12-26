package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// storedTagsBatch is how many hosts normalizeStoredHostTags writes at a time.
const storedTagsBatch = 500

// normalizeStoredHostTags is the step of migration 084: it applies
// NormalizeHostTags to the tags of every host and writes the hosts it changes.
func normalizeStoredHostTags(ctx context.Context, tx *sqlx.Tx) error {
	// Without the lock, tags that another process stores between the read and
	// the write would be overwritten. Reading hosts stays possible.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE hosts IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("lock hosts: %w", err)
	}
	changed, err := readUnnormalizedTags(ctx, tx)
	if err != nil {
		return err
	}
	// Lists differ in length, so each travels as the text of an array.
	const update = `
		UPDATE hosts h SET tags = v.tags::text[]
		FROM unnest($1::uuid[], $2::text[]) AS v(id, tags)
		WHERE h.id = v.id`
	for batch := range slices.Chunk(changed.ids, storedTagsBatch) {
		lists := changed.tags[:len(batch)]
		changed.tags = changed.tags[len(batch):]
		if _, err := tx.ExecContext(ctx, update, pq.Array(batch), pq.Array(lists)); err != nil {
			return fmt.Errorf("write normalized host tags: %w", err)
		}
	}
	slog.Info("Normalized stored host tags",
		"hosts_changed", len(changed.ids), "tags_rewritten", changed.rewritten, "tags_removed", changed.removed)
	return nil
}

// unnormalizedTags are the hosts whose stored tags have to change.
type unnormalizedTags struct {
	ids  []uuid.UUID
	tags []pq.StringArray // the new tags of each host in ids
	// rewritten counts tags with a new spelling, removed those that were blank
	// or repeated another one.
	rewritten, removed int
}

func readUnnormalizedTags(ctx context.Context, tx *sqlx.Tx) (*unnormalizedTags, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, tags FROM hosts WHERE cardinality(tags) > 0`)
	if err != nil {
		return nil, fmt.Errorf("read host tags: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var changed unnormalizedTags
	for rows.Next() {
		var id uuid.UUID
		var elements []sql.NullString // pq.StringArray refuses a NULL element
		if err := rows.Scan(&id, pq.Array(&elements)); err != nil {
			return nil, fmt.Errorf("read host tags: %w", err)
		}
		stored := make([]string, len(elements))
		for i, e := range elements {
			stored[i] = e.String
		}
		tags := NormalizeHostTags(stored)
		if slices.Equal(tags, stored) {
			continue
		}
		changed.ids = append(changed.ids, id)
		changed.tags = append(changed.tags, tags)
		changed.removed += len(stored) - len(tags)
		before := make(map[string]bool, len(stored))
		for _, tag := range stored {
			before[tag] = true
		}
		for _, tag := range tags {
			if !before[tag] {
				changed.rewritten++
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read host tags: %w", err)
	}
	return &changed, nil
}
