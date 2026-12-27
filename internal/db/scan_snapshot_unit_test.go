package db

import (
	"context"
	stderrors "errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

const snapshotCheckSQL = `SELECT pg_snapshot_xmax($1::pg_snapshot) <= pg_snapshot_xmax(pg_current_snapshot())`

func TestWellFormedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name, snapshot string
		want           bool
	}{
		{"nothing in progress", "731:731:", true},
		{"transactions in progress", "731:740:731,735,739", true},
		{"a repeated transaction", "731:740:735,735", true},
		{"the largest transaction ID", "1:9223372036854775807:", true},
		{"empty", "", false},
		{"two fields", "731:740", false},
		{"four fields", "731:740::", false},
		{"xmin of zero", "0:740:", false},
		{"xmin above xmax", "741:740:", false},
		{"in progress below xmin", "731:740:730", false},
		{"in progress at xmax", "731:740:740", false},
		{"in progress out of order", "731:740:735,733", false},
		{"a trailing comma", "731:740:735,", false},
		{"a sign", "+731:740:", false},
		{"a space", "731: 740:", false},
		{"not a number", "731:abc:", false},
		{"SQL", "731:740:'); DROP TABLE hosts;--", false},
		{"above the largest transaction ID", "1:9223372036854775808:", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, wellFormedSnapshot(tc.snapshot))
		})
	}
}

func TestCheckScanSnapshot_AcceptsASnapshotOfThisDatabase(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(regexp.QuoteMeta(snapshotCheckSQL)).WithArgs("731:740:735").
		WillReturnRows(sqlmock.NewRows([]string{"known"}).AddRow(true))

	require.NoError(t, NewHostRepository(database).CheckScanSnapshot(context.Background(), "731:740:735"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// A snapshot ahead of the database counts every address change as older
// than the scan, so it would guard nothing.
func TestCheckScanSnapshot_RejectsASnapshotAheadOfTheDatabase(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(regexp.QuoteMeta(snapshotCheckSQL)).WithArgs("900:900:").
		WillReturnRows(sqlmock.NewRows([]string{"known"}).AddRow(false))

	err := NewHostRepository(database).CheckScanSnapshot(context.Background(), "900:900:")
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
	assert.Contains(t, err.Error(), "ahead of this server's database")
	require.NoError(t, mock.ExpectationsWereMet())
}

// What is not a snapshot never reaches the database.
func TestCheckScanSnapshot_RejectsWhatIsNotASnapshotWithoutAQuery(t *testing.T) {
	database, mock := newMockDB(t)

	for _, snapshot := range []string{"", "yesterday", "731:740:'--"} {
		err := NewHostRepository(database).CheckScanSnapshot(context.Background(), snapshot)
		require.Error(t, err, snapshot)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), snapshot)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCheckScanSnapshot_ReturnsADatabaseFailureAsItsOwnError(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(regexp.QuoteMeta(snapshotCheckSQL)).WillReturnError(stderrors.New("connection reset"))

	err := NewHostRepository(database).CheckScanSnapshot(context.Background(), "731:740:")
	require.Error(t, err)
	assert.False(t, errors.IsCode(err, errors.CodeValidation), "a database failure is not the client's mistake")
	require.NoError(t, mock.ExpectationsWereMet())
}
