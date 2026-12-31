package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/nmapexec"
)

// localReport is what the fake nmap of these tests reports.
const localReport = `<?xml version="1.0"?><nmaprun scanner="nmap" start="1767225600" version="7.95">` +
	`<host><status state="up" reason="arp-response"/><address addr="10.0.5.10" addrtype="ipv4"/>` +
	`<ports><port protocol="tcp" portid="22"><state state="open" reason="syn-ack"/></port></ports></host>` +
	`<runstats><finished time="1767225605" elapsed="5.0" exit="success"/>` +
	`<hosts up="1" down="0" total="1"/></runstats></nmaprun>`

// fakeNmap stands in for the nmap on this machine.
type fakeNmap struct {
	// args are the arguments of each run.
	runs [][]string
	err  error
}

// useFakeNmap makes scans in this test run a fake nmap that returns
// localReport, or err when set.
func useFakeNmap(t *testing.T) *fakeNmap {
	t.Helper()
	fake := &fakeNmap{}
	nmapexec.SetForTest(t, func(
		ctx context.Context, _ string, opts ...nmap.Option,
	) (*nmapexec.Report, []string, error) {
		scanner, err := nmap.NewScanner(append(opts, nmap.WithBinaryPath("/bin/true"))...)
		require.NoError(t, err)
		fake.runs = append(fake.runs, scanner.Args())
		if fake.err != nil {
			return nil, nil, fake.err
		}
		run, parseErr := nmapexec.Parse([]byte(localReport))
		require.NoError(t, parseErr)
		return run, nil, nil
	})
	return fake
}

// serverSnapshot is the snapshot the fake server gives before a scan, and
// savedReportMark is how a saved report carries it.
const (
	serverSnapshot  = "731:740:735"
	savedReportMark = "\n<!-- scanorama snapshot " + serverSnapshot + " -->\n"
)

// newFakeImportAPI is the scan fake plus the endpoints a scan from this
// machine uses: the snapshot, the exclusions of its targets and the report
// import.
func newFakeImportAPI(t *testing.T, exclusions ...string) (*fakeProfilesAPI, *APIClient) {
	t.Helper()
	api, client := newFakeScanAPI(t)
	if exclusions == nil {
		exclusions = []string{}
	}
	api.overrides["GET /scans/import/snapshot"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, map[string]any{"snapshot": serverSnapshot})
	}
	api.overrides["GET /exclusions/applicable"] = func(w http.ResponseWriter, r *http.Request) {
		api.bodies["exclusions query"] = map[string]any{"targets": r.URL.Query().Get("targets")}
		writeTestJSON(w, http.StatusOK, map[string]any{"exclusions": exclusions})
	}
	api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusCreated, apiScan{ID: "scan-1", Status: "running"})
	}
	return api, client
}

var fastLocalRun = localRun{wait: fastScanWait, scanner: "laptop"}

func TestScanLocal_RunsNmapHereAndSendsTheReport(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeImportAPI(t, "10.0.5.7/32")
	api.results = apiScanResults{TotalHosts: 1, OpenPorts: 1, Results: []apiScanResult{
		{HostIP: "10.0.5.10", Port: 22, Protocol: "tcp", State: "open", Service: "ssh"},
	}}

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.0/24"}, Ports: "22,80", ScanType: "connect", Local: true}
	require.NoError(t, scanLocalRun(context.Background(), client, &out, opts, fastLocalRun))

	assert.Equal(t, "10.0.5.0/24", api.bodies["exclusions query"]["targets"])
	require.Len(t, nmapRuns.runs, 1)
	args := nmapRuns.runs[0]
	assert.Contains(t, args, "10.0.5.0/24")
	assert.Contains(t, args, "-sT")
	require.Contains(t, args, "--exclude", "the server's exclusions are passed to nmap")
	assert.Contains(t, args, "10.0.5.7/32")

	assert.Equal(t, map[string]any{
		"name": "Remote scan from laptop of 1 target(s)", "targets": []any{"10.0.5.0/24"},
		"ports": "22,80", "scan_type": "connect", "nmap_xml": localReport, "snapshot": serverSnapshot,
	}, api.bodies["POST /scans/import"])
	assert.NotContains(t, api.calls, "POST /scans", "the server is not asked to run the scan")
	require.GreaterOrEqual(t, len(api.calls), 3)
	assert.Equal(t, []string{"GET /scans/import/snapshot", "GET /exclusions/applicable", "POST /scans/import"},
		api.calls[:3], "the snapshot is taken and the exclusions are read before anything is scanned")

	got := out.String()
	assert.NotContains(t, got, "Skipping", "no target is excluded entirely")
	assert.Contains(t, got, "Scanning 1 target(s) from this machine (up to 8m32s)")
	assert.Contains(t, got, "Scan scan-1 received")
	assert.Contains(t, got, "Scan completed successfully!")
	assert.Contains(t, got, "22/tcp")
}

func TestScanLocal_UsesTheGivenTimeout(t *testing.T) {
	useFakeNmap(t)
	_, client := newFakeImportAPI(t)

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.0/24"}, Ports: "22", ScanType: "connect", Local: true}
	run := fastLocalRun
	run.timeoutSec = 90
	require.NoError(t, scanLocalRun(context.Background(), client, &out, opts, run))

	assert.Contains(t, out.String(), "(up to 1m30s)")
}

func TestScanLocal_LiveHostsComeFromTheServer(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.overrides["GET /hosts"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, map[string]any{
			"data":       []hostRecord{{IP: "10.0.5.10", Status: "up"}, {IP: "10.0.5.11", Status: "up"}},
			"pagination": map[string]any{"total_pages": 1},
		})
	}

	var out bytes.Buffer
	opts := &scanOptions{LiveHosts: true, Ports: "22", ScanType: "connect", Local: true}
	require.NoError(t, scanLocalRun(context.Background(), client, &out, opts, fastLocalRun))

	require.Len(t, nmapRuns.runs, 1)
	assert.Contains(t, nmapRuns.runs[0], "10.0.5.10")
	assert.Contains(t, nmapRuns.runs[0], "10.0.5.11")
	assert.Equal(t, []any{"10.0.5.10", "10.0.5.11"}, api.bodies["POST /scans/import"]["targets"])
}

// Without the exclusions the scan could probe hosts that must not be touched.
func TestScanLocal_ScansNothingWhenExclusionsCannotBeRead(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.overrides["GET /exclusions/applicable"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "database unavailable")
	}

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.0/24"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, fastLocalRun)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was scanned")
	assert.Empty(t, nmapRuns.runs)
	assert.NotContains(t, api.calls, "POST /scans/import")
}

// Without the server's snapshot the server could not tell, when the report
// arrives, which addresses have changed hands since the scan.
func TestScanLocal_ScansNothingWithoutTheServersSnapshot(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"the server fails": func(w http.ResponseWriter, _ *http.Request) {
			writeTestError(w, http.StatusInternalServerError, "failed to take a scan snapshot")
		},
		"an older server": func(w http.ResponseWriter, _ *http.Request) {
			writeTestError(w, http.StatusNotFound, "not found")
		},
		"no snapshot in the answer": func(w http.ResponseWriter, _ *http.Request) {
			writeTestJSON(w, http.StatusOK, map[string]any{})
		},
		"a snapshot that cannot be kept": func(w http.ResponseWriter, _ *http.Request) {
			writeTestJSON(w, http.StatusOK, map[string]any{"snapshot": "731:740: --> <evil/>"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			nmapRuns := useFakeNmap(t)
			api, client := newFakeImportAPI(t)
			api.overrides["GET /scans/import/snapshot"] = answer

			var out bytes.Buffer
			opts := &scanOptions{Targets: []string{"10.0.5.0/24"}, Ports: "22", ScanType: "connect", Local: true}
			err := scanLocalRun(context.Background(), client, &out, opts, fastLocalRun)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "nothing was scanned")
			assert.Empty(t, nmapRuns.runs)
			assert.NotContains(t, api.calls, "POST /scans/import")
		})
	}
}

func TestScanLocal_ScansNothingWhenEveryTargetIsExcluded(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeImportAPI(t, "10.0.5.0/24")

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10", "10.0.5.11"}, Ports: "22", ScanType: "connect",
		Local: true}
	require.NoError(t, scanLocalRun(context.Background(), client, &out, opts, fastLocalRun))

	assert.Contains(t, out.String(), "nothing to scan")
	assert.Empty(t, nmapRuns.runs)
	assert.NotContains(t, api.calls, "POST /scans/import")
}

func TestScanLocal_ExplainsMissingRawSocketRights(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	nmapRuns.err = errors.New("You requested a scan type which requires root privileges")
	api, client := newFakeImportAPI(t)

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "syn", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, fastLocalRun)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "sudo")
	assert.Contains(t, err.Error(), "--type connect")
	assert.NotContains(t, api.calls, "POST /scans/import")
}

// nmap exits with an error when it lacks raw sockets, without this command
// seeing why. A scan type that needs them gets the advice all the same.
func TestScanLocal_AdvisesOnRawSocketsWhenNmapExitsWithAnError(t *testing.T) {
	for name, tc := range map[string]struct {
		scanType string
		root     bool
		advised  bool
	}{
		"syn scan as a user":     {"syn", false, true},
		"syn scan as root":       {"syn", true, false},
		"connect scan as a user": {"connect", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			nmapRuns := useFakeNmap(t)
			nmapRuns.err = &exec.ExitError{}
			_, client := newFakeImportAPI(t)
			run := fastLocalRun
			run.root = tc.root

			var out bytes.Buffer
			opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: tc.scanType, Local: true}
			err := scanLocalRun(context.Background(), client, &out, opts, run)

			require.Error(t, err)
			if tc.advised {
				assert.Contains(t, err.Error(), "sudo")
				assert.Contains(t, err.Error(), "--type connect")
			} else {
				assert.NotContains(t, err.Error(), "sudo")
			}
		})
	}
}

// savedReports returns the reports saved in dir.
func savedReports(t *testing.T, dir string) []string {
	t.Helper()
	saved, err := filepath.Glob(filepath.Join(dir, savedReportPattern))
	require.NoError(t, err)
	return saved
}

// A report the server does not take is kept, so the scan need not run again.
func TestScanLocal_SavesAReportTheServerDidNotTake(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		message string
	}{
		"report refused":     {http.StatusBadRequest, "the report is not nmap XML"},
		"server unavailable": {http.StatusInternalServerError, "failed to import scan"},
	} {
		t.Run(name, func(t *testing.T) {
			useFakeNmap(t)
			api, client := newFakeImportAPI(t)
			api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
				writeTestError(w, tc.status, tc.message)
			}
			run := fastLocalRun
			run.reportDir = t.TempDir()

			var out bytes.Buffer
			opts := &scanOptions{Targets: []string{"10.0.5.10", "10.0.5.11"}, Ports: "22,80", ScanType: "connect",
				Local: true}
			err := scanLocalRun(context.Background(), client, &out, opts, run)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "the scan ran but the server did not take its report")
			assert.Contains(t, err.Error(), tc.message)
			saved := savedReports(t, run.reportDir)
			require.Len(t, saved, 1)
			content, readErr := os.ReadFile(saved[0])
			require.NoError(t, readErr)
			assert.Equal(t, localReport+savedReportMark, string(content),
				"the report is saved with the snapshot of before the scan")
			assert.Contains(t, out.String(), "scanorama scan --local --report "+saved[0]+
				" --targets 10.0.5.10,10.0.5.11 --type connect --ports 22,80")
			assert.NotContains(t, out.String(), "may have taken the report",
				"the server answered: it did not take the report")
			info, statErr := os.Stat(saved[0])
			require.NoError(t, statErr)
			assert.Zero(t, info.Mode().Perm()&0o077, "only this user reads a saved report: %s", info.Mode())
		})
	}
}

// Sending a report the server finds too large again would fail the same way.
func TestScanLocal_DoesNotSaveAReportTooLargeForTheServer(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusRequestEntityTooLarge, "request body too large")
	}
	run := fastLocalRun
	run.reportDir = t.TempDir()

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, run)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "smaller parts")
	assert.Empty(t, savedReports(t, run.reportDir))
}

func TestScanLocal_SaysWhenTheReportCannotBeSaved(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "failed to import scan")
	}
	run := fastLocalRun
	run.reportDir = filepath.Join(t.TempDir(), "missing")

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, run)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to import scan")
	assert.Contains(t, out.String(), "The report could not be saved")
}

// Without an answer the server may have the report: sending it again could
// store the scan twice.
func TestScanLocal_WarnsThatAnUnansweredReportMayHaveArrived(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
		hijacker, ok := w.(http.Hijacker)
		require.True(t, ok)
		conn, _, err := hijacker.Hijack()
		require.NoError(t, err)
		_ = conn.Close()
	}
	run := fastLocalRun
	run.reportDir = t.TempDir()

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, run)

	require.Error(t, err)
	assert.Len(t, savedReports(t, run.reportDir), 1)
	assert.Contains(t, out.String(), "The server may have taken the report all the same")
}

// The server took the report and then could not store it: the scan is
// failed there, and the report is the only copy of an nmap run.
func TestScanLocal_SavesTheReportOfAScanTheServerCouldNotStore(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	reason := "3 hosts had result storage failures"
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "failed", ErrorMessage: &reason}}
	run := fastLocalRun
	run.reportDir = t.TempDir()

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, run)

	require.Error(t, err)
	assert.Contains(t, err.Error(), reason)
	saved := savedReports(t, run.reportDir)
	require.Len(t, saved, 1)
	assert.Contains(t, out.String(), "--report "+saved[0])
}

// A scan the server is still storing when the wait ends may yet complete.
func TestScanLocal_DoesNotSaveTheReportOfAScanStillBeingStored(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "running"}}
	run := fastLocalRun
	run.reportDir = t.TempDir()
	run.wait.timeout = 0

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, run)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "still running")
	assert.Empty(t, savedReports(t, run.reportDir))
}

// An interrupt stops nmap, and nothing is sent.
func TestScanLocal_AnInterruptStopsNmap(t *testing.T) {
	started := make(chan struct{})
	nmapexec.SetForTest(t, func(ctx context.Context, _ string, _ ...nmap.Option) (*nmapexec.Report, []string, error) {
		close(started)
		select {
		case <-ctx.Done():
			return nil, nil, nmap.ErrScanInterrupt
		case <-time.After(10 * time.Second):
			return nil, nil, errors.New("nmap was not interrupted")
		}
	})
	api, client := newFakeImportAPI(t)
	go func() {
		<-started
		// Until the scan takes the signal over it would end the test binary.
		time.Sleep(50 * time.Millisecond)
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, fastLocalRun)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "nmap was not interrupted")
	assert.NotContains(t, api.calls, "POST /scans/import")
}

func TestShellQuote(t *testing.T) {
	assert.Equal(t, "/tmp/scanorama-scan-1.xml", shellQuote("/tmp/scanorama-scan-1.xml"))
	assert.Equal(t, "10.0.5.0/24,printer.lan", shellQuote("10.0.5.0/24,printer.lan"))
	assert.Equal(t, "T:22,U:53", shellQuote("T:22,U:53"))
	assert.Equal(t, `'/tmp/my files/scan.xml'`, shellQuote("/tmp/my files/scan.xml"))
	assert.Equal(t, `'it'\''s'`, shellQuote("it's"))
	assert.Equal(t, "''", shellQuote(""))
}

// earlierSnapshot is the snapshot of the scan writeReportFile's report is of.
const earlierSnapshot = "600:610:605"

// writeReportFile saves localReport as a scan made earlier would have, with
// the snapshot the server gave before that scan.
func writeReportFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scan.xml")
	content := localReport + "\n<!-- scanorama snapshot " + earlierSnapshot + " -->\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestScanLocal_SendsASavedReportWithoutScanning(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.results = apiScanResults{TotalHosts: 1, OpenPorts: 1, Results: []apiScanResult{
		{HostIP: "10.0.5.10", Port: 22, Protocol: "tcp", State: "open", Service: "ssh"},
	}}

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.0/24"}, Ports: "22,80", ScanType: "syn", Local: true,
		Report: writeReportFile(t)}
	require.NoError(t, scanLocalRun(context.Background(), client, &out, opts, fastLocalRun))

	assert.Empty(t, nmapRuns.runs, "nmap is not run")
	assert.NotContains(t, api.calls, "GET /exclusions/applicable", "the server applies its exclusions to the report")
	assert.NotContains(t, api.calls, "GET /scans/import/snapshot",
		"a snapshot taken now would hide what changed since the scan")
	body := api.bodies["POST /scans/import"]
	assert.Equal(t, earlierSnapshot, body["snapshot"], "the snapshot of before the scan is sent")
	assert.Contains(t, body["nmap_xml"], localReport)
	assert.Equal(t, "syn", body["scan_type"])
	assert.Equal(t, []any{"10.0.5.0/24"}, body["targets"])
	assert.Contains(t, out.String(), "Scan completed successfully!")
}

// A report this command saved can be sent as it is, and takes the snapshot
// of its own scan along.
func TestScanLocal_SendsTheReportItSavedWithTheSnapshotOfItsScan(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "failed to import scan")
	}
	run := fastLocalRun
	run.reportDir = t.TempDir()
	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true}
	require.Error(t, scanLocalRun(context.Background(), client, &out, opts, run))
	saved := savedReports(t, run.reportDir)
	require.Len(t, saved, 1)

	// Later the server is back, and its inventory has moved on.
	api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusCreated, apiScan{ID: "scan-1", Status: "running"})
	}
	api.overrides["GET /scans/import/snapshot"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, map[string]any{"snapshot": "900:900:"})
	}
	opts.Report = saved[0]
	require.NoError(t, scanLocalRun(context.Background(), client, &out, opts, run))

	assert.Equal(t, serverSnapshot, api.bodies["POST /scans/import"]["snapshot"])
}

// Any other nmap report says nothing about the server's inventory at the
// time of its scan, so it is not sent.
func TestScanLocal_RefusesAReportWithoutTheServersSnapshot(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	report := filepath.Join(t.TempDir(), "nmap.xml")
	require.NoError(t, os.WriteFile(report, []byte(localReport), 0o600))

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true,
		Report: report}
	err := scanLocalRun(context.Background(), client, &out, opts, fastLocalRun)

	require.Error(t, err)
	assert.Contains(t, err.Error(), report+" is not a report that scan --local saved")
	assert.Contains(t, err.Error(), "Run the scan again")
	assert.Empty(t, nmapRuns.runs)
	assert.NotContains(t, api.calls, "POST /scans/import")
}

func TestScanLocal_ASavedReportTheServerDoesNotTakeIsNotSavedAgain(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, "failed to import scan")
	}
	run := fastLocalRun
	run.reportDir = t.TempDir()
	report := writeReportFile(t)

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true,
		Report: report}
	err := scanLocalRun(context.Background(), client, &out, opts, run)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "the server did not take the report in "+report)
	assert.Empty(t, savedReports(t, run.reportDir))
}

func TestScanLocal_SaysWhenTheReportFileCannotBeRead(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeImportAPI(t)

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true,
		Report: filepath.Join(t.TempDir(), "missing.xml")}
	err := scanLocalRun(context.Background(), client, &out, opts, fastLocalRun)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "read the nmap report")
	assert.Empty(t, nmapRuns.runs)
	assert.NotContains(t, api.calls, "POST /scans/import")
}

// The server refuses the report of a scan this large, so nmap is not run.
func TestScanLocal_RefusesMoreAddressesThanTheServerTakes(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeImportAPI(t)

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.0.0/12"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, fastLocalRun)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "too large")
	assert.Empty(t, nmapRuns.runs)
	assert.Empty(t, api.calls)
}

func TestScanLocal_ReportsAScanTheServerCouldNotStore(t *testing.T) {
	useFakeNmap(t)
	api, client := newFakeImportAPI(t)
	reason := "3 hosts had result storage failures"
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "failed", ErrorMessage: &reason}}

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10"}, Ports: "22", ScanType: "connect", Local: true}
	err := scanLocalRun(context.Background(), client, &out, opts, fastLocalRun)

	require.Error(t, err)
	assert.Contains(t, err.Error(), reason)
}

func TestBuildScanOptions_Local(t *testing.T) {
	reset := func() {
		scanTargets, scanLiveHosts, scanPorts, scanType = "", false, "22,80", scanTypeConnect
		scanProfile, scanTimeout, scanOSFamily, scanLocal = "", defaultScanTimeout, "", false
		scanReport = ""
	}
	t.Cleanup(reset)

	reset()
	scanTargets, scanLocal = "10.0.5.0/24", true
	opts, err := buildScanOptions(false, false)
	require.NoError(t, err)
	assert.True(t, opts.Local)
	assert.Equal(t, "22,80", opts.Ports)

	scanReport = "scan.xml"
	opts, err = buildScanOptions(false, false)
	require.NoError(t, err)
	assert.Equal(t, "scan.xml", opts.Report)

	scanLocal = false
	_, err = buildScanOptions(false, false)
	require.Error(t, err, "a report is only sent for a scan made on this machine")
	assert.Contains(t, err.Error(), "--report needs --local")

	scanLocal, scanTargets, scanLiveHosts = true, "", true
	_, err = buildScanOptions(false, false)
	require.Error(t, err, "the report's targets are not the hosts the server knows")
	assert.Contains(t, err.Error(), "--report needs --targets")
	scanTargets, scanLiveHosts = "10.0.5.0/24", false

	scanLocal, scanReport, scanProfile = true, "", "linux-server"
	_, err = buildScanOptions(false, false)
	require.Error(t, err, "a profile is applied by the server, which does not run this scan")
	assert.Contains(t, err.Error(), "--local")
}

func TestLocalScanName(t *testing.T) {
	assert.Equal(t, "Remote scan from laptop of 3 target(s)", localScanName("laptop", 3))
	assert.Equal(t, "Remote scan of 1 target(s)", localScanName("", 1))
	assert.LessOrEqual(t, len(localScanName(string(bytes.Repeat([]byte("h"), 200)), 1)), maxScanNameLen)
}

func TestTargetAddressCount(t *testing.T) {
	assert.Equal(t, 1, targetAddressCount([]string{"10.0.5.1"}))
	assert.Equal(t, 258, targetAddressCount([]string{"10.0.5.0/24", "10.0.6.1", "printer.lan"}))
	assert.Equal(t, 1<<16, targetAddressCount([]string{"10.0.0.0/16", "10.1.0.0/24"}), "capped")
	assert.Equal(t, 1<<16, targetAddressCount([]string{"fd00::/64"}), "an IPv6 network does not overflow")
}

func TestAPIClient_WithTimeout(t *testing.T) {
	_, client := newFakeImportAPI(t)
	usual := client.httpClient.Timeout

	slow := client.withTimeout(scanImportTimeout)

	assert.Equal(t, scanImportTimeout, slow.httpClient.Timeout)
	assert.Equal(t, usual, client.httpClient.Timeout, "the client it was made from keeps its timeout")
	assert.Equal(t, client.baseURL, slow.baseURL)
}

func TestScanLocal_SaysWhichTargetsTheServerExcludes(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	_, client := newFakeImportAPI(t, "10.0.5.11/32")

	var out bytes.Buffer
	opts := &scanOptions{Targets: []string{"10.0.5.10", "10.0.5.11"}, Ports: "22", ScanType: "connect",
		Local: true}
	require.NoError(t, scanLocalRun(context.Background(), client, &out, opts, fastLocalRun))

	assert.Contains(t, out.String(), "Skipping 1 target(s) the server excludes.")
	require.Len(t, nmapRuns.runs, 1)
	assert.NotContains(t, nmapRuns.runs[0], "10.0.5.11", "the excluded target is not scanned")
	assert.Contains(t, nmapRuns.runs[0], "10.0.5.10")
}

func TestLocalScanUploadsPartialReport(t *testing.T) {
	api, client := newFakeImportAPI(t)
	api.scanStatuses = []apiScan{{ID: "scan-1", Status: "failed"}}
	nmapexec.SetForTest(t, func(
		ctx context.Context, _ string, opts ...nmap.Option,
	) (*nmapexec.Report, []string, error) {
		scanner, err := nmap.NewScanner(append(opts, nmap.WithBinaryPath("/bin/true"))...)
		require.NoError(t, err)
		for _, arg := range scanner.Args() {
			if arg == "-6" {
				return nil, nil, errors.New("IPv6 unavailable")
			}
		}
		run, parseErr := nmapexec.Parse([]byte(localReport))
		require.NoError(t, parseErr)
		return run, nil, nil
	})
	api.overrides["POST /scans/import"] = func(w http.ResponseWriter, _ *http.Request) {
		raw := api.bodies["POST /scans/import"]["nmap_xml"]
		assert.Contains(t, raw, "IPv6 failed: IPv6 unavailable")
		assert.Contains(t, raw, "10.0.5.10")
		writeTestJSON(w, http.StatusCreated, apiScan{ID: "scan-1", Status: "running"})
	}
	err := scanLocalRun(t.Context(), client, &bytes.Buffer{}, &scanOptions{
		Targets: []string{"10.0.5.10", "2001:db8::1"}, ScanType: "connect",
	}, localRun{wait: fastScanWait, reportDir: t.TempDir()})
	require.ErrorContains(t, err, "failed")
	assert.Contains(t, api.calls, "POST /scans/import")
}

func TestLocalScanTimeoutCountsOctetRange(t *testing.T) {
	assert.Equal(t, 8, targetAddressCount([]string{"192.0.2.1-7", "2001:db8::1"}))
}
