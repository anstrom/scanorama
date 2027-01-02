package db

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// A filter without a translation must not select every host: the mock expects
// no query for hosts.
func TestHostRepository_RefusesUntranslatableFilter(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(*HostRepository, *HostFilters) (int, error){
		"ListHosts": func(r *HostRepository, f *HostFilters) (int, error) {
			hosts, _, err := r.ListHosts(ctx, f, 0, 10)
			return len(hosts), err
		},
		"ListHostNames": func(r *HostRepository, f *HostFilters) (int, error) {
			hosts, err := r.ListHostNames(ctx, f)
			return len(hosts), err
		},
		"ListHostIDs": func(r *HostRepository, f *HostFilters) (int, error) {
			ids, err := r.ListHostIDs(ctx, f, 10)
			return len(ids), err
		},
		"ListReclassifiableHostIDs": func(r *HostRepository, f *HostFilters) (int, error) {
			ids, err := r.ListReclassifiableHostIDs(ctx, f)
			return len(ids), err
		},
		"HostCoverage": func(r *HostRepository, f *HostFilters) (int, error) {
			coverage, err := r.HostCoverage(ctx, f)
			if coverage == nil {
				return 0, err
			}
			return coverage.Total, err
		},
	}
	exprs := map[string]struct {
		expr *FilterExpr
		want string
	}{
		"bad port": {
			&FilterExpr{Field: "open_port", Cmp: "is", Value: "http"},
			`invalid filter: open_port value must be a valid port number (1-65535), got "http"`,
		},
		"bad date in a group": {
			&FilterExpr{Op: "AND", Conditions: []FilterExpr{
				{Field: "status", Cmp: "is", Value: "up"},
				{Field: "last_seen", Cmp: "gt", Value: "yesterday"},
			}},
			`invalid filter: invalid date/time value "yesterday"`,
		},
		"empty group": {
			&FilterExpr{Op: "AND"},
			`invalid filter: group with op "AND" must have at least one condition`,
		},
	}
	for name, call := range calls {
		for kind, tt := range exprs {
			t.Run(name+"/"+kind, func(t *testing.T) {
				db, mock := newMockDB(t)
				switch name {
				case "ListHosts", "HostCoverage":
					expectKnowledgeBegin(mock)
					// One device with two addresses, so the filter is built for devices.
					mock.ExpectQuery("WITH decisions AS MATERIALIZED").
						WillReturnRows(sqlmock.NewRows([]string{"host", "member"}).AddRow(uuid.New(), uuid.New()))
					mock.ExpectRollback()
				case "ListHostNames":
					expectKnowledgeBegin(mock)
					expectKnowledgeMembers(mock)
					mock.ExpectRollback()
				}

				n, err := call(NewHostRepository(db), &HostFilters{Expr: tt.expr})
				require.Error(t, err)
				assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
				assert.ErrorContains(t, err, tt.want)
				assert.Zero(t, n)
				assert.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}
