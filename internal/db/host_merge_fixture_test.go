//go:build integration

package db

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mergeFixture merges pairs of records in a scratch database. A case describes
// two records, a and b, once. Merging them in both directions shows what
// follows from the values and what from being the target.
type mergeFixture struct {
	*retentionFixture
	hosts *HostRepository
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	f := newRetentionFixture(t).migrate()
	return &mergeFixture{retentionFixture: f, hosts: NewHostRepository(f.db)}
}

// mergePair is one merge of the records a and b.
type mergePair struct{ target, source, a, b uuid.UUID }

// into picks what is expected of the merge: whenA if a is the target.
func into[T any](m mergePair, whenA, whenB T) T {
	if m.target == m.a {
		return whenA
	}
	return whenB
}

const mergeIPA, mergeIPB = "192.0.2.10", "192.0.2.20"

// How a merge settles the address. The values belong to the target and the
// source, whichever records those are.
const (
	mergeRoleUp      = `status = 'up', last_seen = now() - interval '1 hour'`
	mergeRoleStale   = `status = 'gone', last_seen = now() - interval '9 hours'`
	mergeRoleVacated = `status = 'gone', last_seen = now() - interval '9 hours', ip_vacated = TRUE`
)

// mergeDirections calls merge with a as the target and then with b, each time
// with two new records.
func (f *mergeFixture) mergeDirections(t *testing.T, a, b string, merge func(t *testing.T, m mergePair)) {
	t.Helper()
	for _, direction := range []string{"b into a", "a into b"} {
		t.Run(direction, func(t *testing.T) {
			m := mergePair{a: f.record(t, mergeIPA, a), b: f.record(t, mergeIPB, b)}
			m.target, m.source = m.a, m.b
			if direction == "a into b" {
				m.target, m.source = m.b, m.a
			}
			t.Cleanup(func() { f.exec(`DELETE FROM hosts WHERE id IN ($1, $2)`, m.a, m.b) })
			merge(t, m)
		})
	}
}

// record stores a host with the assignments, written as in UPDATE ... SET. A
// later assignment of a column has to be a separate set call.
func (f *mergeFixture) record(t *testing.T, ip, assignments string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	// Insert it vacated: two records can be at one address if one has left it.
	require.NoError(t, f.db.QueryRowContext(f.ctx, `
		INSERT INTO hosts (ip_address, status, ip_vacated, first_seen, last_seen)
		VALUES ($1, 'up', TRUE, now() - interval '30 days', now() - interval '1 hour') RETURNING id`, ip).Scan(&id))
	f.set(id, `ip_vacated = FALSE`)
	f.set(id, assignments)
	return id
}

func (f *mergeFixture) set(id uuid.UUID, assignments string) {
	f.t.Helper()
	if assignments != "" {
		f.exec(`UPDATE hosts SET `+assignments+` WHERE id = $1`, id)
	}
}

func (f *mergeFixture) merge(t *testing.T, target, source uuid.UUID) {
	t.Helper()
	_, err := f.hosts.MergeHosts(f.ctx, target, source)
	require.NoError(t, err)
	assert.Zero(t, f.count(`SELECT count(*) FROM hosts WHERE id = $1`, source), "the source is deleted")
}

// row reads every column of a host, or the named ones.
func (f *mergeFixture) row(t *testing.T, id uuid.UUID, columns ...string) map[string]any {
	t.Helper()
	var raw []byte
	require.NoError(t, f.db.QueryRowContext(f.ctx,
		`SELECT to_jsonb(h) FROM hosts h WHERE id = $1`, id).Scan(&raw))
	row := make(map[string]any)
	require.NoError(t, json.Unmarshal(raw, &row))
	if len(columns) == 0 {
		return row
	}
	picked := make(map[string]any, len(columns))
	for _, column := range columns {
		value, exists := row[column]
		require.True(t, exists, "no column %s", column)
		picked[column] = value
	}
	return picked
}

func (f *mergeFixture) texts(t *testing.T, query string, args ...any) []string {
	t.Helper()
	got := make([]string, 0)
	require.NoError(t, f.db.SelectContext(f.ctx, &got, query, args...))
	return got
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
