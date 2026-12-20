package db

import (
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestHostAddressCandidatePage(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	host := uuid.New()
	query := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery("WITH reports AS .*FROM host_address_candidates").WithArgs(host, 5, 10, nil)
	}
	rows := func(data string) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"total", "data"}).AddRow(7, data)
	}
	query().WillReturnRows(rows("[]"))
	data, total, err := repo.GetHostAddressCandidates(t.Context(), host, 10, 5)
	require.NoError(t, err)
	assert.Equal(t, []HostAddressCandidate{}, data)
	assert.Equal(t, int64(7), total)

	query().WillReturnError(sql.ErrNoRows)
	_, _, err = repo.GetHostAddressCandidates(t.Context(), host, 10, 5)
	assert.True(t, apierrors.IsNotFound(err))
	query().WillReturnError(sql.ErrConnDone)
	_, _, err = repo.GetHostAddressCandidates(t.Context(), host, 10, 5)
	require.ErrorIs(t, err, sql.ErrConnDone)
	query().WillReturnRows(rows("bad JSON"))
	_, _, err = repo.GetHostAddressCandidates(t.Context(), host, 10, 5)
	require.ErrorContains(t, err, "decode host address candidates")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostAddressCandidateMixedIdentities(t *testing.T) {
	database, mock := newMockDB(t)
	host := uuid.New()
	// The query projects the same host-level sightings onto every row. A past
	// comparison can have identical MACs after a device was detached and relinked.
	const page = `[
		{"mac_only":true,"incumbent_changed":true,
		 "incumbent_mac":"02:00:00:00:00:11","candidate_mac":"02:00:00:00:00:22",
		 "incumbent_first_report":{"observer_name":"Site"},"incumbent_latest_report":{"observer_name":"Lab"},
		 "first_report":{"observer_name":"Old report"}},
		{"mac_only":true,"incumbent_changed":false,
		 "incumbent_mac":"02:00:00:00:00:11","candidate_mac":"02:00:00:00:00:22",
		 "incumbent_first_report":{"observer_name":"Site"},"incumbent_latest_report":{"observer_name":"Lab"},
		 "first_report":{"observer_name":"New report"}}
	]`
	mock.ExpectQuery("WITH reports AS .*FROM host_address_candidates").WithArgs(host, 5, 0, nil).
		WillReturnRows(sqlmock.NewRows([]string{"total", "data"}).AddRow(2, page))

	rows, total, err := NewHostRepository(database).GetHostAddressCandidates(t.Context(), host, 0, 5)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, rows, 2)
	assert.Nil(t, rows[0].IncumbentFirstReport)
	assert.Nil(t, rows[0].IncumbentLatestReport)
	assert.Empty(t, rows[0].EvidenceVersion)
	assert.Equal(t, "Old report", rows[0].FirstReport.ObserverName)
	assert.Equal(t, &HostAddressReport{ObserverName: "Site"}, rows[1].IncumbentFirstReport)
	assert.Equal(t, &HostAddressReport{ObserverName: "Lab"}, rows[1].IncumbentLatestReport)
	assert.NotEmpty(t, rows[1].EvidenceVersion)
	assert.Equal(t, "New report", rows[1].FirstReport.ObserverName)
	require.NoError(t, mock.ExpectationsWereMet())
}
