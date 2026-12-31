package scanning

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/test/helpers"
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
	labels := map[string]string{"scan_type": scanTypeConnect, "status": status}
	return helpers.MetricCount(t, "scanorama_scan_total", labels)
}

// scanErrors reads the scan errors counter for connect scans, all types.
func scanErrors(t *testing.T) float64 {
	t.Helper()
	return helpers.MetricCount(t, "scanorama_scan_errors_total", map[string]string{"scan_type": scanTypeConnect})
}

func TestRunScanWithContext_ResultMetrics(t *testing.T) {
	// One of the three "up" hosts never answered. The down host appears
	// only in the summary, and one host has only summarized ports.
	xml := "<nmaprun>" + pnXMLOneOpen + pnXMLFilteredOnly + pnXMLClosedExtraports +
		`<runstats><hosts up="3" down="1" total="4"/></runstats></nmaprun>`
	run, parseErr := nmapexec.Parse([]byte(xml))
	require.NoError(t, parseErr)
	installFakeRun(t, run, nil, nil)

	hosts := func(status string) float64 {
		return helpers.MetricCount(t, "scanorama_scan_hosts_total",
			map[string]string{"scan_type": scanTypeConnect, "host_status": status})
	}
	ports := func(status string) float64 {
		return helpers.MetricCount(t, "scanorama_scan_ports_total",
			map[string]string{"scan_type": scanTypeConnect, "port_status": status})
	}
	up, down, unknown := hosts("up"), hosts("down"), hosts("unknown")
	open, closed, filtered := ports("open"), ports("closed"), ports("filtered")

	_, err := RunScanWithContext(context.Background(), fakeScanConfig(scanTypeConnect, 0), nil)

	require.NoError(t, err)
	assert.InDelta(t, 2, hosts("up")-up, 0, "up hosts")
	assert.InDelta(t, 1, hosts("down")-down, 0, "down hosts")
	assert.InDelta(t, 1, hosts("unknown")-unknown, 0, "unknown hosts")
	assert.InDelta(t, 1, ports("open")-open, 0, "open ports")
	assert.InDelta(t, 51, ports("closed")-closed, 0, "summarized closed ports")
	assert.InDelta(t, 3, ports("filtered")-filtered, 0, "filtered ports")
}

// TestRunScanWithContext_CompletionStatus checks that a scan returning an error
// is logged and counted as one (#1759), and one stopped while it ran as
// cancelled, without an error (#1825).
func TestRunScanWithContext_CompletionStatus(t *testing.T) {
	cases := []struct {
		name   string
		nmap   func(t *testing.T, cancel context.CancelFunc)
		status string
	}{
		{"nmap finishes", func(t *testing.T, _ context.CancelFunc) {
			installFakeRun(t, oneDownHost(), nil, nil)
		}, "success"},
		{"nmap fails", func(t *testing.T, _ context.CancelFunc) {
			installFakeNmap(t, "exit 2\n")
		}, "error"},
		{"interrupted while nmap runs", func(t *testing.T, cancel context.CancelFunc) {
			installFakeRun(t, nil, nmap.ErrScanInterrupt, cancel)
		}, "cancelled"},
		{"interrupted as nmap finishes", func(t *testing.T, cancel context.CancelFunc) {
			installFakeRun(t, &nmapexec.Report{}, nil, cancel)
		}, "cancelled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tc.nmap(t, cancel)
			logged := captureCompletionStatus(t)
			statuses := []string{"success", "error", "cancelled"}
			before := make(map[string]float64, len(statuses))
			for _, status := range statuses {
				before[status] = scansTotal(t, status)
			}
			errorsBefore := scanErrors(t)

			_, err := RunScanWithContext(ctx, fakeScanConfig(scanTypeConnect, 0), nil)

			assert.Equal(t, tc.status == "success", err == nil, "error: %v", err)
			assert.Equal(t, []string{tc.status}, logged())
			for _, status := range statuses {
				want := 0.0
				if status == tc.status {
					want = 1
				}
				assert.InDelta(t, want, scansTotal(t, status)-before[status], 0, "%s scans", status)
			}
			wantErrors := 0.0
			if tc.status == "error" {
				wantErrors = 1
			}
			assert.InDelta(t, wantErrors, scanErrors(t)-errorsBefore, 0, "scan errors")
		})
	}
}

// TestRunScanWithContext_CancelledOutsideNmap checks that a stop that makes a
// database step of the scan fail is not counted as that step's error (#1825).
func TestRunScanWithContext_CancelledOutsideNmap(t *testing.T) {
	database, _, cleanup := newMockScanDB(t)
	t.Cleanup(cleanup)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled, failed, errorsBefore := scansTotal(t, "cancelled"), scansTotal(t, "error"), scanErrors(t)

	_, err := RunScanWithContext(ctx, fakeScanConfig(scanTypeConnect, 0), database)

	require.Error(t, err)
	assert.InDelta(t, 1, scansTotal(t, "cancelled")-cancelled, 0, "cancelled scans")
	assert.InDelta(t, 0, scansTotal(t, "error")-failed, 0, "failed scans")
	assert.InDelta(t, 0, scanErrors(t)-errorsBefore, 0, "scan errors")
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
func installFakeRun(t *testing.T, run *nmapexec.Report, err error, cancel context.CancelFunc) {
	t.Helper()
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		if cancel != nil {
			cancel()
		}
		return run, nil, err
	})
}
