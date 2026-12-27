//go:build integration

package db

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// addHostWithNotes stores a host; nil notes are NULL.
func addHostWithNotes(t *testing.T, database *DB, notes *string) uuid.UUID {
	t.Helper()
	ip, id := hostnameTestIP(t, database), uuid.New()
	_, err := database.ExecContext(context.Background(),
		`INSERT INTO hosts (id, ip_address, status, notes) VALUES ($1, $2, 'up', $3)`, id, ip.String(), notes)
	require.NoError(t, err)
	return id
}

func storedNotes(t *testing.T, database *DB, id uuid.UUID) *string {
	t.Helper()
	var notes *string
	require.NoError(t, database.QueryRowContext(context.Background(),
		`SELECT notes FROM hosts WHERE id = $1`, id).Scan(&notes))
	return notes
}

// whileLocked runs write for 0 to n-1 at once while another transaction holds
// the host and stores notes in it, and returns their errors by number. That
// transaction ends once all of them wait for it, so none can have started from
// its notes.
func whileLocked(t *testing.T, database *DB, id uuid.UUID, notes string, n int, write func(i int) error) []error {
	t.Helper()
	ctx := context.Background()
	database.SetMaxOpenConns(n + 2) // the writers, the transaction and the query for who waits
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `UPDATE hosts SET notes = $2 WHERE id = $1`, id, notes)
	require.NoError(t, err)

	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { errs[i] = write(i) })
	}
	assert.Eventually(t, func() bool {
		var waiting int
		err := database.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
		return err == nil && waiting >= n
	}, 10*time.Second, 10*time.Millisecond, "every write waits for the lock")
	require.NoError(t, tx.Commit())
	wg.Wait()
	return errs
}

func TestAppendNotes(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	full := strings.Repeat("ø", MaxHostNotesLength-2)

	for _, tc := range []struct {
		name         string
		stored       *string
		append, want string
	}{
		{"to NULL", nil, "b", "b"},
		{"to an empty string", new(string), "b", "b"},
		{"on a new line", strPtr("a"), " b\n", "a\n b\n"},
		{"after a final line break", strPtr("a\n"), "b", "a\nb"},
		{"up to the limit, in characters", &full, "ø", full + "\nø"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := addHostWithNotes(t, database, tc.stored)
			host, err := repo.AppendNotes(ctx, id, tc.append)
			require.NoError(t, err)
			require.NotNil(t, host.Notes)
			assert.Equal(t, tc.want, *host.Notes)
		})
	}

	t.Run("over the limit", func(t *testing.T) {
		id := addHostWithNotes(t, database, &full)
		_, err := repo.AppendNotes(ctx, id, "øø")
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "%v", err)
		assert.Equal(t, full, *storedNotes(t, database, id))
	})
	t.Run("unknown host", func(t *testing.T) {
		_, err := repo.AppendNotes(ctx, uuid.New(), "b")
		assert.True(t, errors.IsNotFound(err), "%v", err)
	})
	t.Run("leaves the rest of the host alone", func(t *testing.T) {
		id := addHostWithNotes(t, database, nil)
		before, err := repo.GetHost(ctx, id)
		require.NoError(t, err)
		after, err := repo.AppendNotes(ctx, id, "b")
		require.NoError(t, err)
		after.Notes = nil
		assert.Equal(t, before, after)
	})
}

func TestAppendNotes_Concurrent(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()

	t.Run("all kept, with the change they waited for", func(t *testing.T) {
		const writers = 20
		id := addHostWithNotes(t, database, strPtr("before"))
		want := make([]string, 1, 1+writers)
		want[0] = "edited"
		for i := range writers {
			want = append(want, fmt.Sprintf("line %d", i))
		}
		for _, err := range whileLocked(t, database, id, "edited", writers, func(i int) error {
			_, err := repo.AppendNotes(ctx, id, fmt.Sprintf("line %d", i))
			return err
		}) {
			assert.NoError(t, err)
		}
		got := strings.Split(*storedNotes(t, database, id), "\n")
		assert.Equal(t, "edited", got[0])
		slices.Sort(got)
		slices.Sort(want)
		assert.Equal(t, want, got)
	})

	t.Run("the limit counts what they waited for", func(t *testing.T) {
		id := addHostWithNotes(t, database, nil)
		full := strings.Repeat("x", MaxHostNotesLength)
		errs := whileLocked(t, database, id, full, 1, func(int) error {
			_, err := repo.AppendNotes(ctx, id, "b")
			return err
		})
		assert.True(t, errors.IsCode(errs[0], errors.CodeValidation), "%v", errs[0])
		assert.Equal(t, full, *storedNotes(t, database, id))
	})
}

func TestUpdateHost_ExpectedNotes(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()

	for _, tc := range []struct {
		name     string
		stored   *string
		expected string
		notes    string
		conflict bool
	}{
		{"same notes", strPtr("a"), "a", "b", false},
		{"no notes, stored as NULL", nil, "", "b", false},
		{"no notes, stored as an empty string", new(string), "", "b", false},
		{"clearing the same notes", strPtr("a"), "a", "", false},
		{"other notes", strPtr("a"), "x", "b", true},
		{"notes that differ in a line break", strPtr("a\n"), "a", "b", true},
		{"notes added since", strPtr("a"), "", "b", true},
		{"notes cleared since", nil, "a", "b", true},
		{"clearing other notes", strPtr("a"), "x", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := addHostWithNotes(t, database, tc.stored)
			host, err := repo.UpdateHost(ctx, id, UpdateHostInput{
				Notes: &tc.notes, ExpectedNotes: &tc.expected, Hostname: strPtr("web-01"),
			})
			if tc.conflict {
				assert.True(t, errors.IsConflict(err), "%v", err)
				assert.Equal(t, tc.stored, storedNotes(t, database, id))
				unchanged, err := repo.GetHost(ctx, id)
				require.NoError(t, err)
				assert.Nil(t, unchanged.Hostname, "a conflict changes no other field either")
				return
			}
			require.NoError(t, err)
			require.NotNil(t, host.Hostname)
			if tc.notes == "" {
				assert.Nil(t, host.Notes)
				return
			}
			require.NotNil(t, host.Notes)
			assert.Equal(t, tc.notes, *host.Notes)
		})
	}

	t.Run("one of several replaces at the same time succeeds", func(t *testing.T) {
		const writers = 8
		id := addHostWithNotes(t, database, nil)
		saved := -1
		for i, err := range whileLocked(t, database, id, "seen", writers, func(i int) error {
			_, err := repo.UpdateHost(ctx, id,
				UpdateHostInput{Notes: strPtr(fmt.Sprint("by ", i)), ExpectedNotes: strPtr("seen")})
			return err
		}) {
			if err == nil {
				assert.Equal(t, -1, saved, "a second replace succeeded")
				saved = i
				continue
			}
			assert.True(t, errors.IsConflict(err), "%v", err)
		}
		require.NotEqual(t, -1, saved)
		assert.Equal(t, fmt.Sprint("by ", saved), *storedNotes(t, database, id))
	})

	t.Run("a replace that waited for another change is refused", func(t *testing.T) {
		id := addHostWithNotes(t, database, strPtr("a"))
		errs := whileLocked(t, database, id, "edited", 1, func(int) error {
			_, err := repo.UpdateHost(ctx, id, UpdateHostInput{Notes: strPtr("b"), ExpectedNotes: strPtr("a")})
			return err
		})
		assert.True(t, errors.IsConflict(errs[0]), "%v", errs[0])
		assert.Equal(t, "edited", *storedNotes(t, database, id))
	})
}
