package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttachSNMPNames(t *testing.T) {
	const lookup = `SELECT host_id, sys_name, collected_at\s+FROM host_snmp_data\s+WHERE host_id = ANY`
	cols := []string{"host_id", "sys_name", "collected_at"}
	seen := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	t.Run("loads every host's name in one query", func(t *testing.T) {
		h1, h2, h3 := &Host{ID: uuid.New()}, &Host{ID: uuid.New()}, &Host{ID: uuid.New()}
		db, mock := newMockDB(t)
		mock.ExpectQuery(lookup).WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows(cols).
				AddRow(h1.ID, "core-sw", seen).
				AddRow(h2.ID, "nas", seen).
				AddRow(uuid.New(), "stray", seen))

		require.NoError(t, NewHostRepository(db).attachSNMPNames(context.Background(), []*Host{h1, h2, h3}))

		assert.Equal(t, &HostSNMPName{SysName: "core-sw", CollectedAt: seen}, h1.SNMPName)
		assert.Equal(t, &HostSNMPName{SysName: "nas", CollectedAt: seen}, h2.SNMPName)
		assert.Nil(t, h3.SNMPName)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no hosts runs no query", func(t *testing.T) {
		db, mock := newMockDB(t)
		require.NoError(t, NewHostRepository(db).attachSNMPNames(context.Background(), nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query error is returned", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(lookup).WillReturnError(fmt.Errorf("boom"))

		err := NewHostRepository(db).attachSNMPNames(context.Background(), []*Host{{ID: uuid.New()}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "host snmp names lookup")
	})
}
