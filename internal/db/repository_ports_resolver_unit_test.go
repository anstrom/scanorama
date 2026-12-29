package db

import (
	"context"
	"errors"
	"testing"

	"github.com/lib/pq"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPortRepository_OSFamilyPorts(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT port\\s+FROM port_definitions\\s+WHERE EXISTS "+
		"\\(SELECT 1 FROM unnest\\(os_families\\) AS f "+
		"WHERE lower\\(f\\) = ANY\\(\\$1\\)\\)\\s+"+
		"AND protocol = 'tcp'\\s+ORDER BY is_standard DESC, port ASC\\s+LIMIT \\$2").
		WithArgs(pq.Array([]string{"windows"}), 3).
		WillReturnRows(sqlmock.NewRows([]string{"port"}).AddRow(135).AddRow(445).AddRow(3389))

	got, err := NewPortRepository(database).OSFamilyPorts(context.Background(), "windows", 3)

	require.NoError(t, err)
	assert.Equal(t, []int{135, 445, 3389}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPortRepository_FleetTopOpenPorts(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(exactSQL(`SELECT port FROM ` + currentPortScans + ` cps WHERE state = 'open'
		AND protocol = 'tcp' GROUP BY port ORDER BY COUNT(DISTINCT host_id) DESC, port LIMIT $1`)).
		WithArgs(2).
		WillReturnRows(sqlmock.NewRows([]string{"port"}).AddRow(443).AddRow(22))

	got, err := NewPortRepository(database).FleetTopOpenPorts(context.Background(), 2)

	require.NoError(t, err)
	assert.Equal(t, []int{443, 22}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A failure part-way through must not return the ports read so far.
func TestPortRepository_PortQueries_FailuresReturnNoPorts(t *testing.T) {
	dbErr := errors.New("connection reset")
	ctx := context.Background()

	t.Run("query error", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM port_observations").WillReturnError(dbErr)

		got, err := NewPortRepository(database).FleetTopOpenPorts(ctx, 5)

		require.ErrorIs(t, err, dbErr)
		assert.Nil(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("iteration error", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM port_definitions").
			WillReturnRows(sqlmock.NewRows([]string{"port"}).AddRow(22).AddRow(80).RowError(1, dbErr))

		got, err := NewPortRepository(database).OSFamilyPorts(ctx, "linux", 5)

		require.ErrorIs(t, err, dbErr)
		assert.Nil(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unscannable row", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM port_observations").
			WillReturnRows(sqlmock.NewRows([]string{"port"}).AddRow(22).AddRow("not-a-port"))

		got, err := NewPortRepository(database).FleetTopOpenPorts(ctx, 5)

		require.Error(t, err)
		assert.Nil(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
