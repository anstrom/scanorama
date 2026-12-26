package scanning

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestScanSnapshotFailureStopsBeforeProbe(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()
	mock.ExpectQuery(applicableExclusionsQuery).WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}))
	mock.ExpectQuery("SELECT pg_current_snapshot").WillReturnError(errors.New("connection reset"))
	marker := guardNmap(t)
	job := uuid.New()
	_, err := RunScanWithContext(t.Context(), &ScanConfig{
		Targets: []string{"10.48.206.1"}, Ports: "22", ScanType: scanTypeConnect, ScanID: &job,
	}, database)
	require.ErrorContains(t, err, "check scan ownership")
	require.NoFileExists(t, marker)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBindScanOwners(t *testing.T) {
	id := uuid.New()
	result := &ScanResult{ownershipSnapshot: "2:3:", Hosts: []Host{
		{Address: "2001:db8::1"}, {Address: "2001:db8::2"},
	}}
	bindScanOwners(result, map[string]uuid.UUID{"2001:0db8:0:0:0:0:0:1": id})
	require.Equal(t, id, result.Hosts[0].selectedHost)
	require.Equal(t, uuid.Nil, result.Hosts[1].selectedHost)
	for i := range result.Hosts {
		require.Equal(t, result.ownershipSnapshot, result.Hosts[i].ownershipSnapshot)
	}
}
