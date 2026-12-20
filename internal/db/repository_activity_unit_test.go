// Package db — unit tests for ActivityRepository using sqlmock.
package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	activityScanCols      = []string{"id", "status", "at", "target", "error_message"}
	activityDiscoveryCols = []string{"id", "status", "at", "network", "hosts", "new", "gone", "changed"}
	activityHostCols      = []string{"host_id", "ip", "from_status", "to_status", "changed_at"}
)

func TestActivityRepository_ListRecentActivity_MergesNewestFirst(t *testing.T) {
	db, mock := newMockDB(t)
	base := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	mock.ExpectQuery("FROM scan_jobs").WithArgs(3).WillReturnRows(
		sqlmock.NewRows(activityScanCols).
			AddRow("scan-1", "completed", base.Add(3*time.Minute), "10.0.0.0/24", "").
			AddRow("scan-0", "failed", base, "10.0.0.5", "nmap exited 1"))
	mock.ExpectQuery("FROM discovery_jobs").WithArgs(3).WillReturnRows(
		sqlmock.NewRows(activityDiscoveryCols).
			AddRow("disc-1", "completed", base.Add(2*time.Minute), "192.168.1.0/24", 7, 2, 1, 3))
	mock.ExpectQuery("FROM host_status_events").WithArgs(3).WillReturnRows(
		sqlmock.NewRows(activityHostCols).
			AddRow("host-1", "192.168.1.9", "up", "down", base.Add(time.Minute)))

	events, err := NewActivityRepository(db).ListRecentActivity(context.Background(), 3)
	require.NoError(t, err)
	require.Len(t, events, 3, "merged list is cut to the limit")

	assert.Equal(t, ActivityEvent{
		Kind: ActivityKindScan, ID: "scan-1", Status: "completed",
		At: base.Add(3 * time.Minute), Target: "10.0.0.0/24",
	}, events[0])
	assert.Equal(t, ActivityEvent{
		Kind: ActivityKindDiscovery, ID: "disc-1", Status: "completed", At: base.Add(2 * time.Minute),
		Target: "192.168.1.0/24", HostsFound: 7, NewHosts: 2, GoneHosts: 1, ChangedHosts: 3,
	}, events[1])
	assert.Equal(t, ActivityEvent{
		Kind: ActivityKindHostStatus, ID: "host-1", Target: "192.168.1.9",
		OldStatus: "up", NewStatus: "down", At: base.Add(time.Minute),
	}, events[2])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestActivityRepository_ListRecentActivity_EmptyIsNonNil(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery("FROM scan_jobs").WillReturnRows(sqlmock.NewRows(activityScanCols))
	mock.ExpectQuery("FROM discovery_jobs").WillReturnRows(sqlmock.NewRows(activityDiscoveryCols))
	mock.ExpectQuery("FROM host_status_events").WillReturnRows(sqlmock.NewRows(activityHostCols))

	events, err := NewActivityRepository(db).ListRecentActivity(context.Background(), 50)
	require.NoError(t, err)
	assert.NotNil(t, events)
	assert.Empty(t, events)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestActivityRepository_ListRecentActivity_QueryError(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery("FROM scan_jobs").WillReturnRows(sqlmock.NewRows(activityScanCols))
	mock.ExpectQuery("FROM discovery_jobs").WillReturnError(fmt.Errorf("connection reset"))

	events, err := NewActivityRepository(db).ListRecentActivity(context.Background(), 50)
	require.Error(t, err)
	assert.Nil(t, events)
	require.NoError(t, mock.ExpectationsWereMet())
}
