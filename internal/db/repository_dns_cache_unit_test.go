package db

import (
	"context"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var dnsCacheCols = []string{
	"id", "direction", "lookup_key", "resolved_value", "resolved_at", "ttl_seconds", "last_error",
}

func TestDNSCacheRepository_List(t *testing.T) {
	database, mock := newMockDB(t)
	id, at := uuid.New(), time.Now().UTC().Truncate(time.Second)
	lastErr := "timeout"
	mock.ExpectQuery("FROM dns_cache\\s+WHERE direction = \\$1 AND lookup_key = \\$2\\s+ORDER BY resolved_at DESC").
		WithArgs("forward", "example.org").
		WillReturnRows(sqlmock.NewRows(dnsCacheCols).
			AddRow(id.String(), "forward", "example.org", "192.0.2.1", at, 3600, nil).
			AddRow(uuid.New().String(), "forward", "example.org", "", at, 60, lastErr))

	got, err := NewDNSCacheRepository(database).List(context.Background(), "forward", "example.org")

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, DNSCacheEntry{
		ID: id, Direction: "forward", LookupKey: "example.org", ResolvedValue: "192.0.2.1",
		ResolvedAt: at, TTLSeconds: 3600,
	}, got[0])
	require.NotNil(t, got[1].LastError)
	assert.Equal(t, "timeout", *got[1].LastError)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSCacheRepository_List_Errors(t *testing.T) {
	dbErr := errors.New("connection reset")

	t.Run("query error", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM dns_cache").WillReturnError(dbErr)

		_, err := NewDNSCacheRepository(database).List(context.Background(), "forward", "x")

		require.ErrorIs(t, err, dbErr)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unreadable row", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM dns_cache").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New().String()))

		got, err := NewDNSCacheRepository(database).List(context.Background(), "forward", "x")

		require.Error(t, err)
		assert.Nil(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestDNSCacheRepository_ListRefreshable(t *testing.T) {
	keyCols := []string{"direction", "lookup_key", "no_answer"}

	t.Run("keys", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("SELECT direction, lookup_key, .+ FROM dns_cache WHERE .+ LIMIT 500").
			WillReturnRows(sqlmock.NewRows(keyCols).
				AddRow("reverse", "192.0.2.1", true).
				AddRow("forward", "host.example", false))

		got, err := NewDNSCacheRepository(database).ListRefreshable(context.Background())

		require.NoError(t, err)
		assert.Equal(t, []DNSCacheKey{{"reverse", "192.0.2.1", true}, {"forward", "host.example", false}}, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	dbErr := errors.New("network partition")
	for name, expect := range map[string]func(*sqlmock.ExpectedQuery){
		"query error": func(q *sqlmock.ExpectedQuery) { q.WillReturnError(dbErr) },
		"iteration error": func(q *sqlmock.ExpectedQuery) {
			q.WillReturnRows(sqlmock.NewRows(keyCols).AddRow("forward", "a", false).RowError(0, dbErr))
		},
	} {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			expect(mock.ExpectQuery("FROM dns_cache"))

			_, err := NewDNSCacheRepository(database).ListRefreshable(context.Background())

			require.ErrorIs(t, err, dbErr)
		})
	}

	t.Run("unreadable row", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM dns_cache").
			WillReturnRows(sqlmock.NewRows([]string{"direction"}).AddRow("forward"))

		_, err := NewDNSCacheRepository(database).ListRefreshable(context.Background())

		require.Error(t, err)
	})
}

func TestDNSCacheRepository_DeleteUnused(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDNSCacheRepository(database)
	dbErr := errors.New("read-only transaction")

	mock.ExpectExec("DELETE FROM dns_cache WHERE resolved_at < .+ AND NOT").
		WithArgs(int64(3600)).
		WillReturnResult(sqlmock.NewResult(0, 4))
	n, err := repo.DeleteUnused(context.Background(), time.Hour)
	require.NoError(t, err)
	assert.EqualValues(t, 4, n)

	mock.ExpectExec("DELETE FROM dns_cache").WillReturnError(dbErr)
	_, err = repo.DeleteUnused(context.Background(), time.Hour)
	require.ErrorIs(t, err, dbErr)

	mock.ExpectExec("DELETE FROM dns_cache").WillReturnResult(sqlmock.NewErrorResult(dbErr))
	_, err = repo.DeleteUnused(context.Background(), time.Hour)
	require.ErrorIs(t, err, dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSCacheRepository_Replace(t *testing.T) {
	const statement = "DELETE FROM dns_cache .+ INSERT INTO dns_cache .+ " +
		"ON CONFLICT ON CONSTRAINT uq_dns_cache_entry DO UPDATE"
	const lockStatement = "SELECT pg_advisory_xact_lock"
	lastErr := "server misbehaving"
	expectLocked := func(mock sqlmock.Sqlmock, direction, key string) {
		mock.ExpectBegin()
		mock.ExpectExec(lockStatement).WithArgs(direction, key).WillReturnResult(sqlmock.NewResult(0, 1))
	}

	t.Run("values", func(t *testing.T) {
		database, mock := newMockDB(t)
		values := []string{"192.0.2.1", "192.0.2.2"}
		expectLocked(mock, "forward", "example.org")
		mock.ExpectExec(statement).
			WithArgs("forward", "example.org", pq.Array(values), 3600, nil, 3600, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectCommit()

		require.NoError(t, NewDNSCacheRepository(database).Replace(context.Background(), &DNSCacheAnswer{
			Direction: "forward", LookupKey: "example.org", Values: values, TTLSeconds: 3600, MaxTTLSeconds: 3600,
		}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no values are stored as an empty one", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectLocked(mock, "reverse", "192.0.2.1")
		mock.ExpectExec(statement).
			WithArgs("reverse", "192.0.2.1", pq.Array([]string{""}), 60, lastErr, 600, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, NewDNSCacheRepository(database).Replace(context.Background(), &DNSCacheAnswer{
			Direction: "reverse", LookupKey: "192.0.2.1", TTLSeconds: 60, MaxTTLSeconds: 600, LastError: &lastErr,
		}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	dbErr := errors.New("connection reset")
	for name, expect := range map[string]func(sqlmock.Sqlmock){
		"begin error": func(mock sqlmock.Sqlmock) { mock.ExpectBegin().WillReturnError(dbErr) },
		"lock error": func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			mock.ExpectExec(lockStatement).WillReturnError(dbErr)
			mock.ExpectRollback()
		},
		"write error": func(mock sqlmock.Sqlmock) {
			expectLocked(mock, "", "")
			mock.ExpectExec(statement).WillReturnError(dbErr)
			mock.ExpectRollback()
		},
		"commit error": func(mock sqlmock.Sqlmock) {
			expectLocked(mock, "", "")
			mock.ExpectExec(statement).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit().WillReturnError(dbErr)
		},
	} {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			expect(mock)

			err := NewDNSCacheRepository(database).Replace(context.Background(), &DNSCacheAnswer{})

			require.ErrorIs(t, err, dbErr)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDNSCacheRepository_ReplaceRollsBackOnObservationError(t *testing.T) {
	database, mock := newMockDB(t)
	dbErr := errors.New("connection reset")
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO dns_cache").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO reverse_name_observations").WillReturnError(dbErr)
	mock.ExpectRollback()

	err := NewDNSCacheRepository(database).Replace(t.Context(), &DNSCacheAnswer{
		Direction: "reverse", LookupKey: "192.0.2.1", Values: []string{"first.example.test"},
		StartedAt: time.Now(), Snapshot: "1:1:", TTLSeconds: 60,
	})
	require.ErrorIs(t, err, dbErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSCacheRepository_Delete(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDNSCacheRepository(database)
	dbErr := errors.New("read-only transaction")

	mock.ExpectExec("DELETE FROM dns_cache WHERE direction = \\$1 AND lookup_key = \\$2").
		WithArgs("forward", "example.org").
		WillReturnResult(sqlmock.NewResult(0, 2))
	require.NoError(t, repo.Delete(context.Background(), "forward", "example.org"))

	mock.ExpectExec("DELETE FROM dns_cache WHERE").WillReturnError(dbErr)
	require.ErrorIs(t, repo.Delete(context.Background(), "forward", "example.org"), dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSCacheRepository_DeleteAll(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDNSCacheRepository(database)
	dbErr := errors.New("read-only transaction")

	mock.ExpectExec("^DELETE FROM dns_cache$").WillReturnResult(sqlmock.NewResult(0, 9))
	require.NoError(t, repo.DeleteAll(context.Background()))

	mock.ExpectExec("^DELETE FROM dns_cache$").WillReturnError(dbErr)
	require.ErrorIs(t, repo.DeleteAll(context.Background()), dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}
