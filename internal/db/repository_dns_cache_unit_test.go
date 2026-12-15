package db

import (
	"context"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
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

func TestDNSCacheRepository_ListStale(t *testing.T) {
	database, mock := newMockDB(t)
	at := time.Now().Add(-2 * time.Hour)
	mock.ExpectQuery("WHERE resolved_at \\+ \\(ttl_seconds \\* interval '1 second'\\) < NOW\\(\\)\\s+" +
		"ORDER BY resolved_at ASC\\s+LIMIT 500").
		WillReturnRows(sqlmock.NewRows(dnsCacheCols).
			AddRow(uuid.New().String(), "reverse", "192.0.2.1", "example.org", at, 3600, nil))

	got, err := NewDNSCacheRepository(database).ListStale(context.Background())

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "reverse", got[0].Direction)
	assert.Equal(t, "192.0.2.1", got[0].LookupKey)
	require.NoError(t, mock.ExpectationsWereMet())
}

// One unreadable row must not stop the rest of the cache from being refreshed.
func TestDNSCacheRepository_ListStale_SkipsUnreadableRows(t *testing.T) {
	database, mock := newMockDB(t)
	at := time.Now().Add(-2 * time.Hour)
	mock.ExpectQuery("FROM dns_cache").
		WillReturnRows(sqlmock.NewRows(dnsCacheCols).
			AddRow("not-a-uuid", "forward", "bad.example", "192.0.2.9", at, 3600, nil).
			AddRow(uuid.New().String(), "forward", "good.example", "192.0.2.1", at, 3600, nil))

	got, err := NewDNSCacheRepository(database).ListStale(context.Background())

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "good.example", got[0].LookupKey)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSCacheRepository_ListStale_IterationError(t *testing.T) {
	database, mock := newMockDB(t)
	dbErr := errors.New("network partition")
	mock.ExpectQuery("FROM dns_cache").
		WillReturnRows(sqlmock.NewRows(dnsCacheCols).
			AddRow(uuid.New().String(), "forward", "a", "192.0.2.1", time.Now(), 60, nil).
			RowError(0, dbErr))

	_, err := NewDNSCacheRepository(database).ListStale(context.Background())

	require.ErrorIs(t, err, dbErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSCacheRepository_Upsert(t *testing.T) {
	database, mock := newMockDB(t)
	e := &DNSCacheEntry{Direction: "forward", LookupKey: "example.org", ResolvedValue: "192.0.2.1", TTLSeconds: 3600}
	mock.ExpectExec("INSERT INTO dns_cache.*ON CONFLICT ON CONSTRAINT uq_dns_cache_entry DO UPDATE").
		WithArgs(sqlmock.AnyArg(), "forward", "example.org", "192.0.2.1", 3600, nil).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, NewDNSCacheRepository(database).Upsert(context.Background(), e))

	assert.NotEqual(t, uuid.Nil, e.ID, "a missing ID is generated")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSCacheRepository_Upsert_KeepsGivenIDAndWrapsError(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	dbErr := errors.New("constraint missing")
	mock.ExpectExec("INSERT INTO dns_cache").
		WithArgs(id, "reverse", "192.0.2.1", "", 60, "nxdomain").
		WillReturnError(dbErr)
	lastErr := "nxdomain"

	e := &DNSCacheEntry{ID: id, Direction: "reverse", LookupKey: "192.0.2.1", TTLSeconds: 60, LastError: &lastErr}
	err := NewDNSCacheRepository(database).Upsert(context.Background(), e)

	require.ErrorIs(t, err, dbErr)
	assert.Equal(t, id, e.ID)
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
