package db

import (
	"database/sql"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

// resolverQueries are the queries of one page in order, for hosts with a choice.
func resolverQueries(ids []uuid.UUID) []func(sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
	rows := func(columns int, each func(id uuid.UUID) []driver.Value) *sqlmock.Rows {
		out := sqlmock.NewRows(make([]string, columns))
		for _, id := range ids {
			if each != nil {
				out.AddRow(each(id)...)
			}
		}
		return out
	}
	query := func(pattern string, result *sqlmock.Rows) func(sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
		return func(m sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
			return m.ExpectQuery(pattern).WillReturnRows(result)
		}
	}
	queries := make([]func(sqlmock.Sqlmock) *sqlmock.ExpectedQuery, 0, 16)
	queries = append(queries,
		query(`FROM identity_schedules`, sqlmock.NewRows([]string{"snapshot"})),
		query(`LEFT JOIN address_periods held`, rows(10, func(id uuid.UUID) []driver.Value {
			return []driver.Value{id, "192.0.2.1", 1, false, false, "", "", "", false, nil}
		})),
		query(`FROM identity_decisions d`, rows(19, func(id uuid.UUID) []driver.Value {
			return []driver.Value{id, uuid.NewString(), "select", "hardware", "", "", 0, "", "apple-iphone", "", "",
				"", "", "", false, "", time.Now(), "{}", "live"}
		})),
		query(`JOIN address_ports p`, rows(7, nil)),
	)
	for range 2 { // before the window and in it
		queries = append(queries,
			query(`DISTINCT ON`, rows(10, nil)),
			query(`mdns.name`, rows(3, nil)),
			query(`host_snmp_data`, rows(len(deviceTypeHostCols), func(id uuid.UUID) []driver.Value {
				return []driver.Value{id, "", "", "", 0, "", "", "", "", "", nil, nil, "", "", "", "", "", "", 0,
					"192.0.2.1", nil, nil, nil, "", ""}
			})),
			query(`FROM current_ports`, rows(1, nil)),
			query(`FROM port_banners`, rows(1, nil)),
			query(`state='collected'`, rows(1, nil)),
			query(`JOIN dns_cache`, rows(3, nil)),
			query(`FROM certificates`, rows(1, nil)))
	}
	return queries
}

func TestResolverInputs_QueriesDoNotGrowWithHosts(t *testing.T) {
	for _, count := range []int{1, 50, 500} {
		database, mock := newMockDB(t)
		ids := make([]uuid.UUID, count)
		for i := range ids {
			ids[i] = uuid.New()
		}
		mock.ExpectBegin()
		for _, expect := range resolverQueries(ids) {
			expect(mock)
		}
		mock.ExpectRollback()
		page, err := NewIdentityRepository(database).ResolverInputs(t.Context(), ids, time.Now(), defaultRules(t))
		require.NoError(t, err)
		require.Len(t, page.Hosts, count)
		for _, host := range page.Hosts {
			assert.Len(t, host.Decisions, 1)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestResolverInputs_NoAnswerFromAPartialRead(t *testing.T) {
	ids := []uuid.UUID{uuid.New()}
	for failing := range resolverQueries(ids) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		for _, expect := range resolverQueries(ids)[:failing] {
			expect(mock)
		}
		resolverQueries(ids)[failing](mock).WillReturnError(sql.ErrConnDone)
		mock.ExpectRollback()
		page, err := NewIdentityRepository(database).ResolverInputs(t.Context(), ids, time.Now(), defaultRules(t))
		require.Error(t, err, failing)
		assert.Nil(t, page)
		require.NoError(t, mock.ExpectationsWereMet())
	}

	database, mock := newMockDB(t)
	mock.ExpectBegin().WillReturnError(sql.ErrConnDone)
	_, err := NewIdentityRepository(database).ResolverInputs(t.Context(), ids, time.Now(), defaultRules(t))
	require.Error(t, err)

	rules := defaultRules(t)
	rules.Match = func(uuid.UUID, *HostEvidence) ([]identity.Report, error) { return nil, assert.AnError }
	database, mock = newMockDB(t)
	mock.ExpectBegin()
	for _, expect := range resolverQueries(ids) {
		expect(mock)
	}
	mock.ExpectRollback()
	_, err = NewIdentityRepository(database).ResolverInputs(t.Context(), ids, time.Now(), rules)
	require.ErrorIs(t, err, assert.AnError)
}

func defaultRules(t *testing.T) ResolverRules {
	t.Helper()
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	return ResolverRules{Catalog: catalog, Devices: devices}
}
