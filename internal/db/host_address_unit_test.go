package db

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostRepository_LateReportOwner(t *testing.T) {
	const lock, compare = `FROM evidence_owner`, `mac_address IS NOT DISTINCT FROM \$2::macaddr`
	id, lost := uuid.New(), errors.New("connection lost")
	same := func(same bool) *sqlmock.Rows { return sqlmock.NewRows([]string{"exists"}).AddRow(same) }
	for _, tc := range []struct {
		name  string
		mock  func(sqlmock.Sqlmock)
		owner uuid.UUID
		fails bool
	}{
		{name: "the same MAC", owner: id, mock: func(m sqlmock.Sqlmock) {
			m.ExpectQuery(lock).WillReturnRows(ownerRow(id, "origin"))
			m.ExpectQuery(compare).WithArgs(id, "02:00:00:00:00:0a").WillReturnRows(same(true))
		}},
		{name: "another MAC", mock: func(m sqlmock.Sqlmock) {
			m.ExpectQuery(lock).WillReturnRows(ownerRow(id, "origin"))
			m.ExpectQuery(compare).WillReturnRows(same(false))
		}},
		{name: "no known time", mock: func(m sqlmock.Sqlmock) {
			m.ExpectQuery(lock).WillReturnRows(ownerRow(id, nil))
		}},
		{name: "lock fails", fails: true, mock: func(m sqlmock.Sqlmock) { m.ExpectQuery(lock).WillReturnError(lost) }},
		{name: "comparison fails", fails: true, mock: func(m sqlmock.Sqlmock) {
			m.ExpectQuery(lock).WillReturnRows(ownerRow(id, "origin"))
			m.ExpectQuery(compare).WillReturnError(lost)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockDB(t)
			tc.mock(mock)
			owner, err := NewHostRepository(db).LateReportOwner(t.Context(), "192.0.2.7",
				EvidenceRead{MAC: "02:00:00:00:00:0A"})
			assert.Equal(t, tc.owner, owner)
			assert.Equal(t, tc.fails, err != nil, "error %v", err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
