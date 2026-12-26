package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
)

// gaugeValue reads a gauge from the registry the way a scrape does.
func gaugeValue(t *testing.T, pm *metrics.PrometheusMetrics, name string) float64 {
	t.Helper()
	families, err := pm.GetRegistry().Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() == name {
			return f.GetMetric()[0].GetGauge().GetValue()
		}
	}
	t.Fatalf("metric %s not exported", name)
	return 0
}

func TestWireMetricSources_GaugesReflectPoolAndRunningJobs(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM discovery_jobs WHERE status`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

	pm := metrics.NewPrometheusMetrics()
	s := &Server{
		database: &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")},
		prom:     pm,
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	s.wireMetricSources()

	// Hold one pooled connection so InUse is 1.
	conn, err := mockDB.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	pm.UpdateSystemMetrics()

	assert.InDelta(t, 1, gaugeValue(t, pm, "scanorama_database_connections_active"), 0)
	assert.InDelta(t, 2, gaugeValue(t, pm, "scanorama_discovery_active"), 0)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWireMetricSources_DiscoveryGaugeKeepsValueWhenQueryFails(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	const countJobs = `SELECT COUNT\(\*\) FROM discovery_jobs WHERE status`
	mock.ExpectQuery(countJobs).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(countJobs).WillReturnError(errors.New("connection refused"))
	mock.ExpectQuery(countJobs).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	pm := metrics.NewPrometheusMetrics()
	s := &Server{
		database: &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")},
		prom:     pm,
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	s.wireMetricSources()

	for _, want := range []float64{2, 2, 0} {
		pm.UpdateSystemMetrics()
		assert.InDelta(t, want, gaugeValue(t, pm, "scanorama_discovery_active"), 0)
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}
