package discovery

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/test/helpers"
)

const (
	discoveryTotal    = "scanorama_discovery_total"
	discoveryDuration = "scanorama_discovery_duration_seconds"
	discoveryErrors   = "scanorama_discovery_errors_total"
	discoveryHosts    = "scanorama_discovery_hosts_total"
)

func TestScanNetwork_ResultMetrics(t *testing.T) {
	engine, mock := newEngine(t)
	engine.exclusions = staticExclusions()
	engine.rawSockets = rawSockets(true)
	argRecordingNmapUp(t, "192.0.2.1", "192.0.2.2")
	expectRunStart(mock)
	expectKnownHostSeen(mock, "192.0.2.1")
	expectKnownHostSeen(mock, "192.0.2.2")
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))

	success := map[string]string{"method": "tcp", "status": "success"}
	method := map[string]string{"method": "tcp"}
	network := map[string]string{"method": "tcp", "network": "ipv4"}
	total := helpers.MetricCount(t, discoveryTotal, success)
	duration := helpers.MetricCount(t, discoveryDuration, method)
	hosts := helpers.MetricCount(t, discoveryHosts, network)

	_, err := engine.ScanNetwork(t.Context(), &Config{Network: "192.0.2.0/29", Method: "tcp_connect"}, uuid.New())

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	assert.InDelta(t, 1, helpers.MetricCount(t, discoveryTotal, success)-total, 0, "completed sweeps")
	assert.InDelta(t, 1, helpers.MetricCount(t, discoveryDuration, method)-duration, 0, "duration observations")
	assert.InDelta(t, 2, helpers.MetricCount(t, discoveryHosts, network)-hosts, 0, "hosts found")
}

func TestScanNetwork_FailureMetrics(t *testing.T) {
	for _, tc := range []struct {
		name, method, status, errorType string
		runErr                          error
	}{
		{"resolver missing", methodDNS, "error", "dns", nil},
		{"exclusions unavailable", methodPing, "error", "exclusions", nil},
		{"scanner failed", methodPing, "error", "nmap", assert.AnError},
		{"scanner timed out", methodPing, "error", "timeout", nmap.ErrScanTimeout},
		{"stopped", methodPing, "cancelled", "", nmap.ErrScanInterrupt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
				if tc.status == "cancelled" {
					cancel()
				}
				return nil, nil, tc.runErr
			})
			engine := &Engine{rawSockets: rawSockets(true)}
			if tc.errorType == "exclusions" {
				engine.exclusions = func(context.Context, []string) (db.ExclusionList, error) {
					return nil, assert.AnError
				}
			}
			method := map[string]string{"method": tc.method}
			status := map[string]string{"method": tc.method, "status": tc.status}
			failure := map[string]string{"method": tc.method}
			wantErrors := 0
			if tc.errorType != "" {
				failure["error_type"] = tc.errorType
				wantErrors = 1
			}
			total := helpers.MetricCount(t, discoveryTotal, status)
			duration := helpers.MetricCount(t, discoveryDuration, method)
			failures := helpers.MetricCount(t, discoveryErrors, failure)
			hosts := helpers.MetricCount(t, discoveryHosts, method)

			_, err := engine.ScanNetwork(ctx, &Config{Network: "192.0.2.0/29", Method: tc.method}, uuid.New())

			require.Error(t, err)
			assert.InDelta(t, 1, helpers.MetricCount(t, discoveryTotal, status)-total, 0, "finished sweeps")
			assert.InDelta(t, 1, helpers.MetricCount(t, discoveryDuration, method)-duration, 0, "duration observations")
			assert.InDelta(t, wantErrors, helpers.MetricCount(t, discoveryErrors, failure)-failures, 0, "errors")
			assert.InDelta(t, 0, helpers.MetricCount(t, discoveryHosts, method)-hosts, 0, "hosts found")
		})
	}
}

func TestScanNetwork_NoRunMetricsWhenJobAlreadyStopped(t *testing.T) {
	engine, mock := newEngine(t)
	mock.ExpectExec(`UPDATE discovery_jobs SET started_at`).WillReturnResult(sqlmock.NewResult(0, 0))
	method := map[string]string{"method": methodPing}
	total := helpers.MetricCount(t, discoveryTotal, method)
	duration := helpers.MetricCount(t, discoveryDuration, method)

	_, err := engine.ScanNetwork(t.Context(), &Config{Network: "192.0.2.0/29", Method: methodPing}, uuid.New())

	require.ErrorIs(t, err, ErrJobNotRunning)
	require.NoError(t, mock.ExpectationsWereMet())
	assert.InDelta(t, 0, helpers.MetricCount(t, discoveryTotal, method)-total, 0)
	assert.InDelta(t, 0, helpers.MetricCount(t, discoveryDuration, method)-duration, 0)
}
