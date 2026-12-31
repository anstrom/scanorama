package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// When the group check fails, no hosts may be read: the mock expects no
// further query.
func TestHostRepository_FilterGroupCheckFails(t *testing.T) {
	filters := &HostFilters{Expr: &FilterExpr{
		Field: "group", Cmp: "is_not", Value: "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
	}}
	ctx := context.Background()
	calls := map[string]func(*HostRepository) (int, error){
		"ListHosts": func(r *HostRepository) (int, error) {
			hosts, _, err := r.ListHosts(ctx, filters, 0, 10)
			return len(hosts), err
		},
		"ListHostIDs": func(r *HostRepository) (int, error) {
			ids, err := r.ListHostIDs(ctx, filters, 10)
			return len(ids), err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			db, mock := newMockDB(t)
			if name == "ListHosts" {
				expectKnowledgeBegin(mock)
			}
			mock.ExpectQuery("FROM unnest.*host_groups").WillReturnError(assert.AnError)

			if name == "ListHosts" {
				mock.ExpectRollback()
			}
			n, err := call(NewHostRepository(db))
			require.Error(t, err)
			assert.Zero(t, n)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
