package db

import (
	"context"
	"fmt"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// subResourceList lists the children of parentID and reports how many it found.
type subResourceList struct {
	name        string
	existsQuery string
	// expectList sets up the queries the list method runs before it finds
	// nothing; the existence check follows them.
	expectList func(mock sqlmock.Sqlmock)
	list       func(ctx context.Context, database *DB, parentID uuid.UUID) (int, error)
}

func subResourceLists() []subResourceList {
	expectCountZero := func(mock sqlmock.Sqlmock) {
		mock.ExpectQuery("SELECT COUNT").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	}
	expectNoRows := func(mock sqlmock.Sqlmock) {
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	}
	return []subResourceList{
		{
			name:        "group members",
			existsQuery: groupExistsQuery,
			expectList:  expectCountZero,
			list: func(ctx context.Context, database *DB, id uuid.UUID) (int, error) {
				hosts, _, err := NewGroupRepository(database).GetGroupMembers(ctx, id, 0, 10, "")
				return len(hosts), err
			},
		},
		{
			name:        "network discovery jobs",
			existsQuery: networkExistsQuery,
			expectList:  expectCountZero,
			list: func(ctx context.Context, database *DB, id uuid.UUID) (int, error) {
				jobs, _, err := NewDiscoveryRepository(database).ListDiscoveryJobsByNetwork(ctx, id, 0, 10)
				return len(jobs), err
			},
		},
		{
			name:        "network exclusions",
			existsQuery: networkExistsQuery,
			expectList:  expectNoRows,
			list: func(ctx context.Context, database *DB, id uuid.UUID) (int, error) {
				exclusions, err := NewNetworkRepository(database).ListExclusions(ctx, &id)
				return len(exclusions), err
			},
		},
		{
			name:        "host alert rules",
			existsQuery: hostExistsQuery,
			expectList:  expectNoRows,
			list: func(ctx context.Context, database *DB, id uuid.UUID) (int, error) {
				rules, err := NewAlertRepository(database).ListAlertRulesForHost(ctx, id)
				return len(rules), err
			},
		},
		{
			name:        "webhook delivery logs",
			existsQuery: webhookEndpointExistsQuery,
			expectList:  expectNoRows,
			list: func(ctx context.Context, database *DB, id uuid.UUID) (int, error) {
				logs, err := NewWebhookRepository(database).ListDeliveryLogs(ctx, id, 10)
				return len(logs), err
			},
		},
	}
}

func TestSubResourceLists_ParentCheck(t *testing.T) {
	for _, tc := range subResourceLists() {
		t.Run(tc.name+": missing parent is not found", func(t *testing.T) {
			database, mock := newMockDB(t)
			parentID := uuid.New()
			tc.expectList(mock)
			mock.ExpectQuery(exactSQL(tc.existsQuery)).WithArgs(parentID).
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

			_, err := tc.list(context.Background(), database, parentID)

			require.Error(t, err)
			assert.True(t, errors.IsNotFound(err), "want not-found, got %v", err)
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run(tc.name+": existing parent with no children is empty", func(t *testing.T) {
			database, mock := newMockDB(t)
			parentID := uuid.New()
			tc.expectList(mock)
			mock.ExpectQuery(exactSQL(tc.existsQuery)).WithArgs(parentID).
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

			n, err := tc.list(context.Background(), database, parentID)

			require.NoError(t, err)
			assert.Zero(t, n)
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run(tc.name+": existence check failure propagates", func(t *testing.T) {
			database, mock := newMockDB(t)
			parentID := uuid.New()
			tc.expectList(mock)
			mock.ExpectQuery(exactSQL(tc.existsQuery)).WithArgs(parentID).
				WillReturnError(fmt.Errorf("connection reset"))

			_, err := tc.list(context.Background(), database, parentID)

			require.Error(t, err)
			assert.False(t, errors.IsNotFound(err))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
