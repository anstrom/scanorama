package db

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestFilterExpr_Missing(t *testing.T) {
	for value, want := range map[string]string{
		"os":          "h.os_applicability = 'general' AND NOT h.os_known",
		"device_type": "COALESCE(h.device_type, 'unknown') = 'unknown'",
		"mac":         "h.mac_address IS NULL",
		"ports":       "h.last_port_scan_at IS NULL",
		"name":        "FALSE", // until WithNameless
	} {
		expr, err := ParseFilterExpr([]byte(`{"field":"missing","cmp":"is","value":"` + value + `"}`))
		require.NoError(t, err)
		sql, args, err := TranslateFilterExpr(expr, 1)
		require.NoError(t, err)
		assert.Equal(t, want, sql)
		assert.Empty(t, args)
	}

	sql, _, err := TranslateFilterExpr(&FilterExpr{Field: "missing", Cmp: "is_not", Value: "mac"}, 1)
	require.NoError(t, err)
	assert.Equal(t, "NOT (h.mac_address IS NULL)", sql)

	window := newEvidenceWindow(time.Now(), identity.Policy{})
	services := (&FilterExpr{Op: "AND", Conditions: []FilterExpr{
		{Field: "status", Cmp: "is", Value: "up"}, {Field: "missing", Cmp: "is_not", Value: "services"},
	}}).within(window)
	sql, args, err := TranslateFilterExpr(services, 1)
	require.NoError(t, err)
	assert.Equal(t, "(h.status = $1) AND (NOT ("+missingServicesSQL("", "$2", "$3")+"))", sql)
	assert.Equal(t, []any{"up", window.since, window.until}, args)
}

// With a network, only the ports of its hosts are read.
func TestBuildHostFilters_MissingServicesOfANetwork(t *testing.T) {
	filters := &HostFilters{Status: "up", Network: "198.18.0.0/24",
		Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: "services"}}
	const hosts = "SELECT id FROM hosts WHERE ip_address <<= $2"
	where, args := buildHostFilters(filters)
	assert.Len(t, args, 4)
	assert.True(t, strings.Contains(where, missingServicesSQL(hosts, "$3", "$4")), "reads only the network")
	filters.Network = ""
	where, _ = buildHostFilters(filters)
	assert.True(t, strings.Contains(where, missingServicesSQL("", "$2", "$3")), "reads every host")
}

func TestFilterExpr_MissingRejected(t *testing.T) {
	for data, want := range map[string]string{
		`{"field":"missing","cmp":"is","value":"vendor"}`:     `unknown missing value "vendor"`,
		`{"field":"missing","cmp":"contains","value":"name"}`: "use is or is_not",
		`{"field":"missing","value":"name"}`:                  "use is or is_not",
	} {
		_, err := ParseFilterExpr([]byte(data))
		assert.ErrorContains(t, err, want)
	}
}

func TestFilterExpr_PortScanAge(t *testing.T) {
	const older = "(h.last_port_scan_at IS NULL OR h.last_port_scan_at < NOW() - make_interval(days => $2::int))"
	for cmp, want := range map[string]string{"gt": older, "lt": "NOT " + older} {
		expr, err := ParseFilterExpr([]byte(`{"field":"port_scan_age_days","cmp":"` + cmp + `","value":"7"}`))
		require.NoError(t, err)
		sql, args, err := TranslateFilterExpr(expr, 2)
		require.NoError(t, err)
		assert.Equal(t, want, sql)
		assert.Equal(t, []any{7}, args)
	}
	for data, want := range map[string]string{
		`{"field":"port_scan_age_days","cmp":"is","value":"7"}`:     "use gt or lt",
		`{"field":"port_scan_age_days","cmp":"gt","value":"0"}`:     "a number of days",
		`{"field":"port_scan_age_days","cmp":"gt","value":"36501"}`: "a number of days",
		`{"field":"port_scan_age_days","cmp":"gt","value":"week"}`:  "a number of days",
	} {
		_, err := ParseFilterExpr([]byte(data))
		assert.ErrorContains(t, err, want)
	}
}

func TestFilterExpr_KnowledgeScore(t *testing.T) {
	sql, args, err := TranslateFilterExpr(
		&FilterExpr{Field: "knowledge_score", Cmp: "between", Value: "25", Value2: "49"}, 3)
	require.NoError(t, err)
	assert.Equal(t, "h.knowledge_score::int BETWEEN $3 AND $4", sql)
	assert.Equal(t, []any{25, 49}, args)
}

func TestFilterExpr_WithNameless(t *testing.T) {
	expr := &FilterExpr{Op: "AND", Conditions: []FilterExpr{
		{Field: "status", Cmp: "is", Value: "up"},
		{Op: "OR", Conditions: []FilterExpr{{Field: "missing", Cmp: "is_not", Value: "name"}}},
	}}
	require.True(t, expr.NeedsNames())
	assert.False(t, (*FilterExpr)(nil).NeedsNames())
	assert.False(t, (&FilterExpr{Field: "missing", Cmp: "is", Value: "os"}).NeedsNames())

	// Not resolved: "has a name" must match nothing rather than every host.
	sql, _, err := TranslateFilterExpr(expr, 1)
	require.NoError(t, err)
	assert.Equal(t, "(h.status = $1) AND ((FALSE))", sql)

	ids := []uuid.UUID{uuid.New()}
	sql, args, err := TranslateFilterExpr(expr.WithNameless(ids), 1)
	require.NoError(t, err)
	assert.Equal(t, "(h.status = $1) AND ((NOT (h.id = ANY($2::uuid[]))))", sql)
	assert.Equal(t, []any{"up", pq.Array(ids)}, args)
	assert.Nil(t, expr.Conditions[1].Conditions[0].nameless, "the original is left alone")

	// No nameless hosts is an answer too, not an unresolved filter.
	sql, _, err = TranslateFilterExpr(expr.WithNameless(nil), 1)
	require.NoError(t, err)
	assert.NotContains(t, sql, "FALSE")
}

var coverageColumns = []string{
	"total", "os", "general", "undetermined", "type", "mac", "ports", "services", "stale",
	"open", "avg", "b0", "b25", "b50", "b75",
}

func TestHostCoverage(t *testing.T) {
	database, mock := newMockDB(t)
	expectKnowledgeBegin(mock)
	expectKnowledgeMembers(mock)
	mock.ExpectQuery("SELECT id FROM hosts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("SELECT id FROM hosts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`WITH h AS .+FROM hosts h WHERE h.status = \$1 AND \(h.mac_address IS NULL\)\s+\)\s+`+
		`SELECT COUNT\(\*\).+FROM h LEFT JOIN`).
		WithArgs("up", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(coverageColumns).
			AddRow(120, 30, 60, 10, 40, 120, 5, 6, 7, 80, 41.5, 50, 40, 20, 10))

	mock.ExpectRollback()
	got, err := NewHostRepository(database).HostCoverage(context.Background(), &HostFilters{
		Status: "up", Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: "mac"},
	})
	require.NoError(t, err)
	assert.Equal(t, &HostCoverage{
		Total: 120, MissingOS: 30, OSGeneral: 60, OSUndetermined: 10, MissingDeviceType: 40, MissingMAC: 120,
		MissingPorts: 5, MissingServices: 6, NotPortScannedRecently: 7, WithOpenPorts: 80,
		Score: KnowledgeScoreStats{Average: 41.5, Band0to25: 50, Band25to50: 40, Band50to75: 20, Band75to100: 10},
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostCoverage_NilFiltersAndDBError(t *testing.T) {
	database, mock := newMockDB(t)
	expectKnowledgeBegin(mock)
	expectKnowledgeMembers(mock)
	mock.ExpectQuery("SELECT id FROM hosts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("SELECT id FROM hosts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`FROM h LEFT JOIN`).WillReturnError(errors.New("boom"))
	mock.ExpectRollback()
	_, err := NewHostRepository(database).HostCoverage(context.Background(), nil)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
