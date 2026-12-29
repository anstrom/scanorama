package db

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostRepository_RecordLateSighting(t *testing.T) {
	id := uuid.New()
	const query = `FROM evidence_owner.*record_adapter_sighting`
	for _, tc := range []struct {
		name  string
		rows  *sqlmock.Rows
		owner uuid.UUID
	}{
		{"same device", sqlmock.NewRows([]string{"id"}).AddRow(id), id},
		{"no match", sqlmock.NewRows([]string{"id"}), uuid.Nil},
		{"write fails", nil, uuid.Nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockDB(t)
			call := mock.ExpectQuery(query).WithArgs(
				nil, "192.0.2.7", "1:2:", "02:00:00:00:00:0a", nil, sqlmock.AnyArg())
			if tc.rows == nil {
				call.WillReturnError(errors.New("connection lost"))
			} else {
				call.WillReturnRows(tc.rows)
			}
			owner, err := NewHostRepository(db).RecordLateSighting(t.Context(), "192.0.2.7",
				EvidenceRead{Snapshot: "1:2:", MAC: "02:00:00:00:00:0A"})
			assert.Equal(t, tc.owner, owner)
			assert.Equal(t, tc.rows == nil, err != nil, "error %v", err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
