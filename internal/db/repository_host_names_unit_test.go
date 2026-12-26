package db

import (
	"context"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttachPTRNames(t *testing.T) {
	const lookup = `SELECT host_id, value\s+FROM host_dns_records\s+` +
		`WHERE host_id = ANY\(\$1::uuid\[\]\) AND record_type = 'PTR' AND value <> ''\s+ORDER BY host_id, value`
	cols := []string{"host_id", "value"}

	t.Run("loads every host's names in one query", func(t *testing.T) {
		h1, h2, h3 := &Host{ID: uuid.New()}, &Host{ID: uuid.New()}, &Host{ID: uuid.New()}
		db, mock := newMockDB(t)
		mock.ExpectQuery(lookup).WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows(cols).
				AddRow(h1.ID, "a.example.com").
				AddRow(h1.ID, "b.example.com").
				AddRow(h2.ID, "c.example.com").
				AddRow(uuid.New(), "stray.example.com"))

		require.NoError(t, NewHostRepository(db).attachPTRNames(context.Background(), indexHosts([]*Host{h1, h2, h3})))

		assert.Equal(t, []string{"a.example.com", "b.example.com"}, h1.PTRNames)
		assert.Equal(t, []string{"c.example.com"}, h2.PTRNames)
		assert.Empty(t, h3.PTRNames)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no hosts runs no query", func(t *testing.T) {
		db, mock := newMockDB(t)
		require.NoError(t, NewHostRepository(db).attachNames(context.Background(), nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query error is returned", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(lookup).WillReturnError(fmt.Errorf("boom"))

		err := NewHostRepository(db).attachPTRNames(context.Background(), indexHosts([]*Host{{ID: uuid.New()}}))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "host ptr names lookup")
	})
}
