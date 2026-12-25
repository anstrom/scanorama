package scanning

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ullaakut/nmap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// captureCompletionStatus sends the default logger to a file until the test
// ends and returns a reader of the status each completed scan was logged with.
func captureCompletionStatus(t *testing.T) func() []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scan.log")
	logger, err := logging.New(logging.Config{Level: logging.LevelInfo, Format: logging.FormatJSON, Output: path})
	require.NoError(t, err)
	previous := logging.Default()
	logging.SetDefault(logger)
	t.Cleanup(func() { logging.SetDefault(previous) })

	return func() []string {
		file, err := os.Open(path)
		require.NoError(t, err)
		defer func() { _ = file.Close() }()

		var statuses []string
		lines := bufio.NewScanner(file)
		for lines.Scan() {
			var entry struct {
				Msg    string `json:"msg"`
				Status string `json:"status"`
			}
			require.NoError(t, json.Unmarshal(lines.Bytes(), &entry))
			if entry.Msg == "Scan operation completed" {
				statuses = append(statuses, entry.Status)
			}
		}
		require.NoError(t, lines.Err())
		return statuses
	}
}

// scansTotal reads the scans counter for connect scans with the given status.
func scansTotal(t *testing.T, status string) float64 {
	t.Helper()
	families, err := metrics.GetGlobalMetrics().GetRegistry().Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != "scanorama_scan_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["status"] == status && labels["scan_type"] == scanTypeConnect {
				return metric.GetCounter().GetValue()
			}
		}
	}
	return 0
}

// TestRunScanWithContext_CompletionStatus checks that a scan returning an error
// is logged and counted as one (#1759).
func TestRunScanWithContext_CompletionStatus(t *testing.T) {
	cases := []struct {
		name   string
		nmap   func(t *testing.T, cancel context.CancelFunc)
		status string
	}{
		{"nmap finishes", func(t *testing.T, _ context.CancelFunc) {
			installFakeRun(t, &nmap.Run{}, nil, nil)
		}, "success"},
		{"nmap fails", func(t *testing.T, _ context.CancelFunc) {
			installFakeNmap(t, "exit 2\n")
		}, "error"},
		{"interrupted while nmap runs", func(t *testing.T, cancel context.CancelFunc) {
			installFakeRun(t, nil, nmap.ErrScanInterrupt, cancel)
		}, "error"},
		{"interrupted as nmap finishes", func(t *testing.T, cancel context.CancelFunc) {
			installFakeRun(t, &nmap.Run{}, nil, cancel)
		}, "error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tc.nmap(t, cancel)
			logged := captureCompletionStatus(t)
			succeeded, failed := scansTotal(t, "success"), scansTotal(t, "error")

			_, err := RunScanWithContext(ctx, fakeScanConfig(scanTypeConnect, 0), nil)

			assert.Equal(t, tc.status == "success", err == nil, "error: %v", err)
			assert.Equal(t, []string{tc.status}, logged())
			wantSucceeded, wantFailed := 0.0, 1.0
			if tc.status == "success" {
				wantSucceeded, wantFailed = 1, 0
			}
			assert.InDelta(t, wantSucceeded, scansTotal(t, "success")-succeeded, 0, "successful scans")
			assert.InDelta(t, wantFailed, scansTotal(t, "error")-failed, 0, "failed scans")
		})
	}
}

// TestRunScanWithContext_FailureBeforeNmap checks that a scan that fails before
// nmap starts is logged and counted as one too (#1759).
func TestRunScanWithContext_FailureBeforeNmap(t *testing.T) {
	cases := map[string]func(t *testing.T) (*ScanConfig, *db.DB){
		"invalid configuration": func(*testing.T) (*ScanConfig, *db.DB) {
			config := fakeScanConfig(scanTypeConnect, 0)
			config.Targets = nil
			return config, nil
		},
		"exclusions unreadable": func(t *testing.T) (*ScanConfig, *db.DB) {
			// The mock expects no query, so reading the exclusions fails.
			database, _, cleanup := newMockScanDB(t)
			t.Cleanup(cleanup)
			return fakeScanConfig(scanTypeConnect, 0), database
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			config, database := setup(t)
			logged := captureCompletionStatus(t)
			succeeded, failed := scansTotal(t, "success"), scansTotal(t, "error")

			_, err := RunScanWithContext(context.Background(), config, database)

			require.Error(t, err)
			assert.Equal(t, []string{"error"}, logged())
			assert.InDelta(t, 0, scansTotal(t, "success")-succeeded, 0, "successful scans")
			assert.InDelta(t, 1, scansTotal(t, "error")-failed, 0, "failed scans")
		})
	}
}

// installFakeRun makes nmapexec return run and err, calling cancel first when
// given, as a stop or shutdown would.
func installFakeRun(t *testing.T, run *nmap.Run, err error, cancel context.CancelFunc) {
	t.Helper()
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		if cancel != nil {
			cancel()
		}
		return run, nil, err
	})
}
