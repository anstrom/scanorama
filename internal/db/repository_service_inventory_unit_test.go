// Package db — unit tests for ServiceInventoryRepository using sqlmock.
package db

import (
	"context"
	"database/sql/driver"
	"fmt"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var serviceGroupCols = []string{
	"service", "product", "version", "category", "ports", "host_count", "port_count",
	"service_host_count", "version_count", "first_seen", "last_seen",
	"is_cleartext", "is_database", "is_single_host", "is_new", "is_version_spread",
}

var serviceHostCols = []string{
	"host_id", "ip_address", "hostname", "status", "port", "protocol",
	"service", "product", "version", "banner", "first_seen", "last_seen",
}

var serviceTotalsCols = []string{
	"open_ports", "hosts", "services", "products",
	"cleartext", "database", "single_host", "new", "version_spread",
}

var serviceSpreadCols = []string{"service", "product", "version", "hosts"}

// anyTime stands for one end of the evidenceWindow.
var anyTime = sqlmock.AnyArg()

func countRows(n int64) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"count"}).AddRow(n)
}

// ── ListServices ──────────────────────────────────────────────────────────────

func TestServiceInventory_ListServices_MapsRows(t *testing.T) {
	db, mock := newMockDB(t)
	first := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	last := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)

	// Defaults: a 7-day new window, the evidence window and the cleartext names; then limit, offset.
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM flagged`).
		WithArgs(DefaultServiceNewDays, anyTime, anyTime, sqlmock.AnyArg()).
		WillReturnRows(countRows(2))
	mock.ExpectQuery(`FROM flagged\s+ORDER BY host_count DESC, service ASC, product ASC, version ASC `+
		`LIMIT \$5 OFFSET \$6`).
		WithArgs(DefaultServiceNewDays, anyTime, anyTime, sqlmock.AnyArg(), 25, 50).
		WillReturnRows(sqlmock.NewRows(serviceGroupCols).
			AddRow("ssh", "OpenSSH", "9.6p1", "remote", "{2222/tcp,22/tcp,22/udp}", 3, 4, 12, 5, first, last,
				false, false, false, true, true).
			AddRow("telnet", "", "", "", "{23/tcp}", 1, 1, 1, 0, nil, nil,
				true, false, true, false, false))

	groups, total, err := NewServiceInventoryRepository(db).
		ListServices(context.Background(), &ServiceListFilters{}, 50, 25)

	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	require.Len(t, groups, 2)

	ssh := groups[0]
	assert.Equal(t, "ssh", ssh.Service)
	assert.Equal(t, "OpenSSH", ssh.Product)
	assert.Equal(t, "9.6p1", ssh.Version)
	assert.Equal(t, "remote", ssh.Category)
	assert.Equal(t, []string{"22/tcp", "22/udp", "2222/tcp"}, ssh.Ports, "ports sort by number")
	assert.Equal(t, 3, ssh.HostCount)
	assert.Equal(t, 4, ssh.PortCount)
	assert.Equal(t, 12, ssh.ServiceHostCount)
	assert.Equal(t, 5, ssh.VersionCount)
	require.NotNil(t, ssh.FirstSeen)
	assert.True(t, first.Equal(*ssh.FirstSeen))
	require.NotNil(t, ssh.LastSeen)
	assert.True(t, last.Equal(*ssh.LastSeen))
	assert.Equal(t, []string{ServiceSignalNew, ServiceSignalVersionSpread}, ssh.Signals)

	telnet := groups[1]
	assert.Nil(t, telnet.FirstSeen)
	assert.Nil(t, telnet.LastSeen)
	assert.Equal(t, []string{ServiceSignalCleartext, ServiceSignalSingleHost}, telnet.Signals)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestServiceInventory_ListServices_SkipTotalRunsNoCountQuery(t *testing.T) {
	db, mock := newMockDB(t)
	// Only the list query is expected: a COUNT would fail the mock.
	mock.ExpectQuery("FROM flagged").WillReturnRows(sqlmock.NewRows(serviceGroupCols).
		AddRow("ssh", "", "", "remote", "{22/tcp}", 1, 1, 1, 0, nil, nil, false, false, false, false, false))

	groups, total, err := NewServiceInventoryRepository(db).
		ListServices(context.Background(), &ServiceListFilters{SkipTotal: true}, 0, 50)

	require.NoError(t, err)
	assert.Len(t, groups, 1)
	assert.Equal(t, int64(0), total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestServiceInventory_ListServices_Empty(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery("SELECT COUNT").WillReturnRows(countRows(0))
	mock.ExpectQuery("FROM flagged").WillReturnRows(sqlmock.NewRows(serviceGroupCols))

	groups, total, err := NewServiceInventoryRepository(db).
		ListServices(context.Background(), &ServiceListFilters{}, 0, 50)

	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.NotNil(t, groups, "an empty page is [] on the wire, not null")
	assert.Empty(t, groups)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestServiceInventory_ListServices_Filters(t *testing.T) {
	db, mock := newMockDB(t)
	networkID := uuid.New()
	filters := &ServiceListFilters{
		ServiceScope: ServiceScope{NetworkID: &networkID, Port: 22, Protocol: "tcp", NewDays: 30},
		Service:      "SSH",
		Product:      "open_ssh",
		Version:      "9.",
		Search:       "50%",
		Attention:    ServiceSignalVersionSpread,
		SortBy:       "last_seen",
		SortOrder:    "desc",
	}
	// Scope first ($1 days, $2 and $3 the evidence window, $4 network, $5 port, $6 protocol), $7 cleartext
	// names, then the list filters in order; LIKE wildcards are escaped.
	args := make([]driver.Value, 0, 13)
	args = append(args, 30, anyTime, anyTime, networkID, 22, "tcp", sqlmock.AnyArg(), "ssh",
		`%open\_ssh%`, "%9.%", `%50\%%`)
	where := `WHERE service = \$8 AND product ILIKE \$9 AND version ILIKE \$10 ` +
		`AND \(service ILIKE \$11 OR product ILIKE \$11 OR version ILIKE \$11\) AND is_version_spread`

	mock.ExpectQuery(`hosts\.ip_address <<= \(SELECT n\.cidr FROM networks n WHERE n\.id = \$4\) ` +
		`AND r\.port = \$5 AND r\.protocol = \$6(?s:.*)FROM flagged ` + where).
		WithArgs(args...).
		WillReturnRows(countRows(0))
	mock.ExpectQuery(where +
		` ORDER BY last_seen DESC NULLS LAST, service ASC, product ASC, version ASC LIMIT \$12 OFFSET \$13`).
		WithArgs(append(args, 10, 0)...).
		WillReturnRows(sqlmock.NewRows(serviceGroupCols))

	_, _, err := NewServiceInventoryRepository(db).ListServices(context.Background(), filters, 0, 10)

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestServiceInventory_ListServices_IgnoresUnknownSortAndAttention(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery(`FROM flagged\s*$`).WillReturnRows(countRows(0))
	mock.ExpectQuery(`FROM flagged\s+ORDER BY host_count DESC`).WillReturnRows(sqlmock.NewRows(serviceGroupCols))

	_, _, err := NewServiceInventoryRepository(db).ListServices(context.Background(),
		&ServiceListFilters{SortBy: "1; DROP TABLE hosts", Attention: "nope"}, 0, 10)

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestServiceInventory_ListServices_Errors(t *testing.T) {
	t.Run("count query fails", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").WillReturnError(fmt.Errorf("connection refused"))

		_, _, err := NewServiceInventoryRepository(db).
			ListServices(context.Background(), &ServiceListFilters{}, 0, 10)
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("list query fails", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").WillReturnRows(countRows(1))
		mock.ExpectQuery("FROM flagged").WillReturnError(fmt.Errorf("connection refused"))

		_, _, err := NewServiceInventoryRepository(db).
			ListServices(context.Background(), &ServiceListFilters{}, 0, 10)
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("row does not scan", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").WillReturnRows(countRows(1))
		mock.ExpectQuery("FROM flagged").WillReturnRows(sqlmock.NewRows(serviceGroupCols).
			AddRow("ssh", "", "", "", "{22/tcp}", "not-a-number", 1, 1, 0, nil, nil, false, false, false, false, false))

		_, _, err := NewServiceInventoryRepository(db).
			ListServices(context.Background(), &ServiceListFilters{}, 0, 10)
		require.ErrorContains(t, err, "failed to scan service row")
	})

	t.Run("iteration fails", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").WillReturnRows(countRows(1))
		mock.ExpectQuery("FROM flagged").WillReturnRows(sqlmock.NewRows(serviceGroupCols).
			AddRow("ssh", "", "", "", "{22/tcp}", 1, 1, 1, 0, nil, nil, false, false, false, false, false).
			RowError(0, fmt.Errorf("connection reset")))

		_, _, err := NewServiceInventoryRepository(db).
			ListServices(context.Background(), &ServiceListFilters{}, 0, 10)
		require.ErrorContains(t, err, "failed to iterate service rows")
	})
}

// ── ListServiceHosts ──────────────────────────────────────────────────────────

func TestServiceInventory_ListServiceHosts_MapsRows(t *testing.T) {
	db, mock := newMockDB(t)
	hostID := uuid.New()
	seen := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	product, version := "OpenSSH", ""

	// $1 days, $2 and $3 the evidence window, $4 port, then service, product and version; an empty version
	// is still an exact match.
	where := `FROM obs WHERE service = \$5 AND product = \$6 AND version = \$7`
	mock.ExpectQuery(`SELECT COUNT\(\*\) `+where).
		WithArgs(DefaultServiceNewDays, anyTime, anyTime, 22, "ssh", "OpenSSH", "").
		WillReturnRows(countRows(1))
	mock.ExpectQuery(where+`\s+ORDER BY ip_address ASC, port ASC, protocol ASC\s+LIMIT \$8 OFFSET \$9`).
		WithArgs(DefaultServiceNewDays, anyTime, anyTime, 22, "ssh", "OpenSSH", "", 20, 40).
		WillReturnRows(sqlmock.NewRows(serviceHostCols).
			AddRow(hostID.String(), "10.0.0.5", "nas", "up", 22, "tcp",
				"ssh", "OpenSSH", "", "SSH-2.0-OpenSSH", seen, nil))

	hosts, total, err := NewServiceInventoryRepository(db).ListServiceHosts(context.Background(),
		&ServiceHostFilters{
			ServiceScope: ServiceScope{Port: 22}, Service: "SSH", Product: &product, Version: &version,
		}, 40, 20)

	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, hosts, 1)
	h := hosts[0]
	assert.Equal(t, hostID, h.HostID)
	assert.Equal(t, "10.0.0.5", h.IPAddress)
	assert.Equal(t, "nas", h.Hostname)
	assert.Equal(t, "up", h.Status)
	assert.Equal(t, 22, h.Port)
	assert.Equal(t, "tcp", h.Protocol)
	assert.Equal(t, "SSH-2.0-OpenSSH", h.Banner)
	require.NotNil(t, h.FirstSeen)
	assert.Nil(t, h.LastSeen)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestServiceInventory_ListServiceHosts_ServiceOnly(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery(`FROM obs WHERE service = \$4\s*$`).
		WithArgs(DefaultServiceNewDays, anyTime, anyTime, "http").WillReturnRows(countRows(0))
	mock.ExpectQuery(`FROM obs WHERE service = \$4\s+ORDER BY`).
		WithArgs(DefaultServiceNewDays, anyTime, anyTime, "http", 50, 0).
		WillReturnRows(sqlmock.NewRows(serviceHostCols))

	hosts, total, err := NewServiceInventoryRepository(db).
		ListServiceHosts(context.Background(), &ServiceHostFilters{Service: "http"}, 0, 50)

	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.NotNil(t, hosts)
	assert.Empty(t, hosts)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestServiceInventory_ListServiceHosts_Errors(t *testing.T) {
	filters := &ServiceHostFilters{Service: "ssh"}

	t.Run("count query fails", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").WillReturnError(fmt.Errorf("connection refused"))
		_, _, err := NewServiceInventoryRepository(db).ListServiceHosts(context.Background(), filters, 0, 10)
		require.Error(t, err)
	})

	t.Run("list query fails", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").WillReturnRows(countRows(1))
		mock.ExpectQuery("SELECT host_id").WillReturnError(fmt.Errorf("connection refused"))
		_, _, err := NewServiceInventoryRepository(db).ListServiceHosts(context.Background(), filters, 0, 10)
		require.Error(t, err)
	})

	t.Run("row does not scan", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").WillReturnRows(countRows(1))
		mock.ExpectQuery("SELECT host_id").WillReturnRows(sqlmock.NewRows(serviceHostCols).
			AddRow("not-a-uuid", "10.0.0.5", "", "up", 22, "tcp", "ssh", "", "", "", nil, nil))
		_, _, err := NewServiceInventoryRepository(db).ListServiceHosts(context.Background(), filters, 0, 10)
		require.ErrorContains(t, err, "failed to scan service host row")
	})
}

// ── GetServiceSummary ─────────────────────────────────────────────────────────

func TestServiceInventory_GetServiceSummary(t *testing.T) {
	db, mock := newMockDB(t)
	networkID := uuid.New()

	mock.ExpectQuery(`COUNT\(\*\) FILTER \(WHERE is_cleartext\)(?s:.*)FROM flagged WHERE service = \$6 `+
		`AND product ILIKE \$7 AND version ILIKE \$8 AND \(service ILIKE \$9`).
		WithArgs(14, anyTime, anyTime, networkID, sqlmock.AnyArg(), "ssh", "%Open%", "%9%", "%shell%").
		WillReturnRows(sqlmock.NewRows(serviceTotalsCols).AddRow(80, 36, 15, 9, 1, 2, 4, 3, 5))
	// A product row (NULL version) precedes its version rows.
	mock.ExpectQuery(`GROUP BY GROUPING SETS`).
		WithArgs(14, anyTime, anyTime, networkID).
		WillReturnRows(sqlmock.NewRows(serviceSpreadCols).
			AddRow("http", "nginx", nil, 3).
			AddRow("http", "nginx", "1.24.0", 3).
			AddRow("ssh", "OpenSSH", nil, 6).
			AddRow("ssh", "OpenSSH", "10.2p1", 1).
			AddRow("ssh", "OpenSSH", "7.4p1", 2).
			AddRow("ssh", "OpenSSH", "9.6p1", 3).
			AddRow("ssh", "dropbear", nil, 5).
			AddRow("ssh", "dropbear", "2020.81", 1).
			AddRow("ssh", "dropbear", "2025.89", 4))

	s, err := NewServiceInventoryRepository(db).
		GetServiceSummary(context.Background(), ServiceListFilters{
			ServiceScope: ServiceScope{NetworkID: &networkID, NewDays: 14},
			Service:      "SSH", Product: "Open", Version: "9", Search: "shell",
		})

	require.NoError(t, err)
	assert.Equal(t, 80, s.OpenPorts)
	assert.Equal(t, 36, s.Hosts)
	assert.Equal(t, 15, s.Services)
	assert.Equal(t, 9, s.Products)
	assert.Equal(t,
		ServiceAttentionCounts{Cleartext: 1, Database: 2, SingleHost: 4, New: 3, VersionSpread: 5}, s.Attention)

	// One-version products are dropped; the widest spread comes first and
	// its versions are ordered oldest first.
	require.Len(t, s.VersionSpread, 2)
	assert.Equal(t, "OpenSSH", s.VersionSpread[0].Product)
	assert.Equal(t, 6, s.VersionSpread[0].HostCount)
	assert.Equal(t, []ServiceVersionCount{
		{Version: "7.4p1", HostCount: 2}, {Version: "9.6p1", HostCount: 3}, {Version: "10.2p1", HostCount: 1},
	}, s.VersionSpread[0].Versions)
	assert.Equal(t, "dropbear", s.VersionSpread[1].Product)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestServiceInventory_GetServiceSummary_EmptySpreadIsNotNil(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery("FROM flagged").
		WillReturnRows(sqlmock.NewRows(serviceTotalsCols).AddRow(0, 0, 0, 0, 0, 0, 0, 0, 0))
	mock.ExpectQuery("GROUPING SETS").WillReturnRows(sqlmock.NewRows(serviceSpreadCols))

	s, err := NewServiceInventoryRepository(db).GetServiceSummary(context.Background(), ServiceListFilters{})

	require.NoError(t, err)
	assert.NotNil(t, s.VersionSpread)
	assert.Empty(t, s.VersionSpread)
}

func TestServiceInventory_GetServiceSummary_Errors(t *testing.T) {
	t.Run("totals query fails", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("FROM flagged").WillReturnError(fmt.Errorf("connection refused"))
		_, err := NewServiceInventoryRepository(db).GetServiceSummary(context.Background(), ServiceListFilters{})
		require.Error(t, err)
	})

	t.Run("spread query fails", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("FROM flagged").
			WillReturnRows(sqlmock.NewRows(serviceTotalsCols).AddRow(1, 1, 1, 1, 0, 0, 0, 0, 0))
		mock.ExpectQuery("GROUPING SETS").WillReturnError(fmt.Errorf("connection refused"))
		_, err := NewServiceInventoryRepository(db).GetServiceSummary(context.Background(), ServiceListFilters{})
		require.Error(t, err)
	})

	t.Run("spread row does not scan", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("FROM flagged").
			WillReturnRows(sqlmock.NewRows(serviceTotalsCols).AddRow(1, 1, 1, 1, 0, 0, 0, 0, 0))
		mock.ExpectQuery("GROUPING SETS").
			WillReturnRows(sqlmock.NewRows(serviceSpreadCols).AddRow("ssh", "OpenSSH", nil, "many"))
		_, err := NewServiceInventoryRepository(db).GetServiceSummary(context.Background(), ServiceListFilters{})
		require.ErrorContains(t, err, "failed to scan service version row")
	})
}

// ── SQL injection ─────────────────────────────────────────────────────────────

// newInjectionMockDB returns a mock whose matcher fails any query whose text
// contains part of the hostile filter value.
func newInjectionMockDB(t *testing.T) (*DB, sqlmock.Sqlmock) {
	t.Helper()
	matcher := sqlmock.QueryMatcherFunc(func(_, actualSQL string) error {
		if strings.Contains(actualSQL, "DROP") || strings.Contains(actualSQL, "--") {
			return fmt.Errorf("filter value leaked into the query text: %s", actualSQL)
		}
		return nil
	})
	sqlDB, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return &DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}, mock
}

// TestServiceInventory_FilterValuesAreBoundArguments passes SQL in every text
// filter and checks it arrives as a query argument, never in the query text.
func TestServiceInventory_FilterValuesAreBoundArguments(t *testing.T) {
	const hostile = `'; DROP TABLE hosts; --`
	pattern := containsPattern(hostile)

	t.Run("ListServices", func(t *testing.T) {
		db, mock := newInjectionMockDB(t)
		args := make([]driver.Value, 0, 10)
		args = append(args,
			DefaultServiceNewDays, anyTime, anyTime, sqlmock.AnyArg(),
			strings.ToLower(hostile), pattern, pattern, pattern)
		mock.ExpectQuery("").WithArgs(args...).WillReturnRows(countRows(0))
		mock.ExpectQuery("").WithArgs(append(args, 10, 0)...).WillReturnRows(sqlmock.NewRows(serviceGroupCols))

		_, _, err := NewServiceInventoryRepository(db).ListServices(context.Background(), &ServiceListFilters{
			Service: hostile, Product: hostile, Version: hostile, Search: hostile,
			Attention: hostile, SortBy: hostile, SortOrder: hostile,
		}, 0, 10)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListServices protocol scope", func(t *testing.T) {
		db, mock := newInjectionMockDB(t)
		mock.ExpectQuery("").WithArgs(DefaultServiceNewDays, anyTime, anyTime, hostile, sqlmock.AnyArg()).
			WillReturnRows(countRows(0))
		mock.ExpectQuery("").WithArgs(DefaultServiceNewDays, anyTime, anyTime, hostile, sqlmock.AnyArg(), 10, 0).
			WillReturnRows(sqlmock.NewRows(serviceGroupCols))

		_, _, err := NewServiceInventoryRepository(db).ListServices(context.Background(),
			&ServiceListFilters{ServiceScope: ServiceScope{Protocol: hostile}}, 0, 10)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListServiceHosts", func(t *testing.T) {
		db, mock := newInjectionMockDB(t)
		value := hostile
		mock.ExpectQuery("").
			WithArgs(DefaultServiceNewDays, anyTime, anyTime, strings.ToLower(hostile), hostile, hostile).
			WillReturnRows(countRows(0))
		mock.ExpectQuery("").
			WithArgs(DefaultServiceNewDays, anyTime, anyTime, strings.ToLower(hostile), hostile, hostile, 10, 0).
			WillReturnRows(sqlmock.NewRows(serviceHostCols))

		_, _, err := NewServiceInventoryRepository(db).ListServiceHosts(context.Background(),
			&ServiceHostFilters{Service: hostile, Product: &value, Version: &value}, 0, 10)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetServiceSummary", func(t *testing.T) {
		db, mock := newInjectionMockDB(t)
		mock.ExpectQuery("").WithArgs(DefaultServiceNewDays, anyTime, anyTime, hostile, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows(serviceTotalsCols).AddRow(0, 0, 0, 0, 0, 0, 0, 0, 0))
		mock.ExpectQuery("").WithArgs(DefaultServiceNewDays, anyTime, anyTime, hostile).
			WillReturnRows(sqlmock.NewRows(serviceSpreadCols))

		_, err := NewServiceInventoryRepository(db).
			GetServiceSummary(context.Background(), ServiceListFilters{ServiceScope: ServiceScope{Protocol: hostile}})

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── helpers ───────────────────────────────────────────────────────────────────

func TestWidestSpreads_CapsTheList(t *testing.T) {
	spreads := make([]ServiceVersionSpread, 0, maxServiceVersionSpreads+5)
	for i := range maxServiceVersionSpreads + 5 {
		spreads = append(spreads, ServiceVersionSpread{
			Service: "http", Product: fmt.Sprintf("product-%02d", i), HostCount: i,
			Versions: []ServiceVersionCount{{Version: "2.0"}, {Version: "1.0"}},
		})
	}

	out := widestSpreads(spreads)

	require.Len(t, out, maxServiceVersionSpreads)
	assert.Equal(t, maxServiceVersionSpreads+4, out[0].HostCount, "ties break on host count")
	assert.Equal(t, "1.0", out[0].Versions[0].Version)
}

func TestCompareVersions(t *testing.T) {
	ordered := []string{
		"", "1.4.79", "7.4p1", "9.6", "9.6p1", "9.9p1", "10.0p2", "10.2p1", "2020.81", "2025.89", "beta",
	}
	for i := range ordered {
		for j := range ordered {
			got := CompareVersions(ordered[i], ordered[j])
			switch {
			case i < j:
				assert.Negative(t, got, "%q < %q", ordered[i], ordered[j])
			case i > j:
				assert.Positive(t, got, "%q > %q", ordered[i], ordered[j])
			default:
				assert.Zero(t, got, "%q == %q", ordered[i], ordered[j])
			}
		}
	}
	assert.Zero(t, CompareVersions("1.01", "1.1"), "leading zeros do not matter")
}

func TestSortPortLabels(t *testing.T) {
	in := []string{"8080/tcp", "53/udp", "53/tcp", "443/tcp"}
	assert.Equal(t, []string{"53/tcp", "53/udp", "443/tcp", "8080/tcp"}, sortPortLabels(in))
	assert.Equal(t, "8080/tcp", in[0], "the input is not reordered")
	assert.Empty(t, sortPortLabels(nil))
}
