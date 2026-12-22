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

func TestAttachCertDNSNames(t *testing.T) {
	const lookup = `SELECT c\.host_id, n\.name\s+FROM certificates c\s+` +
		`CROSS JOIN LATERAL unnest\(c\.dns_names\) WITH ORDINALITY AS n\(name, ord\)\s+` +
		`WHERE c\.host_id = ANY\(\$1::uuid\[\]\)\s+ORDER BY c\.host_id, c\.port, n\.ord`

	t.Run("loads every host's names in one query, each once", func(t *testing.T) {
		h1 := &Host{ID: uuid.New()}
		h2 := &Host{ID: uuid.New()}
		db, mock := newMockDB(t)
		mock.ExpectQuery(lookup).
			WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"host_id", "name"}).
				AddRow(h1.ID, "web.example.com").
				AddRow(h1.ID, "www.example.com").
				AddRow(h1.ID, "Web.Example.com"). // the same name on another port
				AddRow(uuid.New(), "stray.example.com"))

		require.NoError(t, NewHostRepository(db).attachCertDNSNames(context.Background(), []*Host{h1, h2}))

		assert.Equal(t, []string{"web.example.com", "www.example.com"}, h1.CertDNSNames)
		assert.Empty(t, h2.CertDNSNames)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no hosts runs no query", func(t *testing.T) {
		db, mock := newMockDB(t)
		require.NoError(t, NewHostRepository(db).attachCertDNSNames(context.Background(), nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query error is returned", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("FROM certificates").WillReturnError(fmt.Errorf("boom"))

		err := NewHostRepository(db).attachCertDNSNames(context.Background(), []*Host{{ID: uuid.New()}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "host certificate dns names lookup")
	})
}
