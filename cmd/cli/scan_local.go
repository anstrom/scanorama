package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	// scanImportEndpoint takes the report of a scan run on this machine.
	scanImportEndpoint = scansEndpoint + "/import"
	// scanSnapshotEndpoint marks the server's inventory before a scan here.
	scanSnapshotEndpoint = scanImportEndpoint + "/snapshot"
	// applicableExclusionsEndpoint lists what a scan of some targets must skip.
	applicableExclusionsEndpoint = "/exclusions/applicable"

	bytesPerKB = 1024

	// scanImportTimeout is how long sending a report may take: the server
	// gives an import two minutes, where another request gets seconds.
	scanImportTimeout = 150 * time.Second

	// savedReportPattern names the file a report the server did not take is
	// saved in.
	savedReportPattern = "scanorama-scan-*.xml"
)

// savedSnapshot finds, in a saved report, the snapshot the server gave
// before the scan: saveScanReport writes it after nmap's XML as a comment.
var savedSnapshot = regexp.MustCompile(`<!-- scanorama snapshot ([0-9:,]+) -->`)

// snapshotText matches a snapshot that can be kept in such a comment.
var snapshotText = regexp.MustCompile(`^[0-9:,]+$`)

// nmapReport is nmap's XML report of a scan and the snapshot the server gave
// before the scan ran. The server takes the two together: the snapshot tells
// it which addresses have changed hands since the scan.
type nmapReport struct {
	xml      []byte
	snapshot string
	partial  bool
}

// localRun says how a scan from this machine is run and waited for.
type localRun struct {
	// timeoutSec limits the nmap run; zero estimates it from the scan's size.
	timeoutSec int
	// wait is how the server's storing of the report is waited for.
	wait scanWait
	// scanner names this machine in the scan's name; empty leaves it out.
	scanner string
	// root says that this command runs as root, so nmap has raw sockets.
	root bool
	// reportDir is where a report the server did not take is saved; empty
	// is the system's directory for temporary files.
	reportDir string
}

// scanLocalRun runs the scan with this machine's nmap and sends nmap's
// report to the server, which stores it as a remote scan. With opts.Report
// nmap is not run: that file is the report of a scan this command made
// earlier and saved.
func scanLocalRun(ctx context.Context, client *APIClient, out io.Writer, opts *scanOptions, run localRun) error {
	client = client.forLocalProbe("the inventory snapshot, exclusions and report storage")
	targets, err := resolveScanTargets(client, out, opts)
	if err != nil || len(targets) == 0 {
		return err
	}
	// The server refuses the report of a larger scan; say so before nmap
	// spends its time on one.
	if len(targets) > maxScanTargets {
		return tooManyTargetsError(len(targets))
	}
	if err := services.ValidateTargetAddressCount(targets); err != nil {
		return err
	}
	cfg := &scanning.ScanConfig{Targets: targets, Ports: opts.Ports, ScanType: opts.ScanType}

	var report *nmapReport
	if opts.Report != "" {
		if report, err = readSavedReport(opts.Report); err != nil {
			return err
		}
	} else if report, err = runNmapHere(ctx, client, out, cfg, run); err != nil || report == nil {
		return err
	}

	scanID, err := sendScanReport(client, out, cfg, report, opts.Report, run)
	if err != nil {
		return err
	}
	outf(out, "Scan %s received; waiting for the server to store it...\n", scanID)
	deadline := time.Now().Add(run.wait.timeout)
	if err := waitForScanUntil(client, scanID, deadline, run.wait); err != nil {
		// The server took the report and then failed to store it.
		var failed *scanFailedError
		if errors.As(err, &failed) && opts.Report == "" && !report.partial {
			keepScanReport(out, run.reportDir, cfg, report)
		}
		return err
	}

	results, err := fetchScanResults(client, scanID, deadline, run.wait.interval)
	if err != nil {
		return err
	}
	outln(out, "\nScan completed successfully!")
	displayScanResults(out, results)
	return nil
}

// runNmapHere scans cfg's targets with this machine's nmap and returns
// nmap's report. The server's snapshot is taken and its exclusions are read
// first, and the exclusions taken out of cfg; nothing is scanned when either
// cannot be had. A nil report without an error means every target is
// excluded.
func runNmapHere(
	ctx context.Context, client *APIClient, out io.Writer, cfg *scanning.ScanConfig, run localRun,
) (*nmapReport, error) {
	// Before nmap runs: what changes on the server from here on is newer
	// than the scan.
	snapshot, err := fetchScanSnapshot(client)
	if err != nil {
		return nil, fmt.Errorf("could not ask the server to mark its inventory, so nothing was scanned: %w", err)
	}
	excluded, err := fetchApplicableExclusions(client, cfg.Targets, false)
	if err != nil {
		return nil, fmt.Errorf("could not read the server's exclusions, so nothing was scanned: %w", err)
	}
	skipped := cfg.Exclude(db.ParseExclusionList(excluded))
	if len(cfg.Targets) == 0 {
		outln(out, "Every target is covered by an exclusion on the server; nothing to scan.")
		return nil, nil
	}
	if skipped > 0 {
		outf(out, "Skipping %d target(s) the server excludes.\n", skipped)
	}
	cfg.TimeoutSec = run.timeoutSec
	if cfg.TimeoutSec <= 0 {
		cfg.TimeoutSec = scanning.CalculateTimeout(cfg.Ports, targetAddressCount(cfg.Targets), cfg.ScanType)
	}

	outf(out, "Scanning %d target(s) from this machine (up to %s)...\n",
		len(cfg.Targets), time.Duration(cfg.TimeoutSec)*time.Second)
	// An interrupt stops nmap. The signals are handed back as soon as nmap
	// has returned: nothing after it looks at ctx, so holding on to them
	// would leave Ctrl-C without effect while the report is sent and stored.
	nmapCtx, handBack := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	xml, err := scanning.RunReport(nmapCtx, cfg)
	handBack()
	if len(xml) == 0 {
		if err != nil {
			return nil, localScanError(err, cfg, run.root)
		}
		outln(out, "Every target is covered by an exclusion on the server; nothing to scan.")
		return nil, nil
	}
	if err != nil {
		outf(out, "Scan partially finished: %v\n", err)
	} else {
		outln(out, "Scan finished.")
	}
	return &nmapReport{xml: xml, snapshot: snapshot, partial: err != nil}, nil
}

// readSavedReport reads a report that saveScanReport wrote. A file without
// the server's snapshot is refused: it may be any nmap report, of any age,
// and nothing says which of its addresses have changed hands since.
func readSavedReport(path string) (*nmapReport, error) {
	content, err := os.ReadFile(path) // #nosec G304 -- the file the user named
	if err != nil {
		return nil, fmt.Errorf("read the nmap report: %w", err)
	}
	marks := savedSnapshot.FindAllSubmatch(content, -1)
	if len(marks) == 0 {
		return nil, fmt.Errorf("%s is not a report that scan --local saved: it lacks the mark the server "+
			"gives before a scan, without which the server cannot tell whether the scanned addresses "+
			"have changed hands since. Run the scan again", path)
	}
	return &nmapReport{xml: content, snapshot: string(marks[len(marks)-1][1])}, nil
}

// sendScanReport sends report to the server and returns the ID of the scan
// the server made of it. A report of a scan just run (savedAs is empty) that
// the server does not take is kept in a file, so the scan need not be run
// again; savedAs is the file a report read from one came from.
func sendScanReport(
	client *APIClient, out io.Writer, cfg *scanning.ScanConfig, report *nmapReport, savedAs string, run localRun,
) (string, error) {
	outln(out, "Sending the report to the server...")
	scanID, err := importScanReport(client, cfg, localScanName(run.scanner, len(cfg.Targets)), report)
	switch {
	case err == nil:
		return scanID, nil
	case isAPIStatus(err, StatusPayloadTooLarge):
		return "", fmt.Errorf("the report (%d KB) is larger than the server takes; "+
			"scan the targets in smaller parts", len(report.xml)/bytesPerKB)
	case savedAs != "":
		return "", fmt.Errorf("the server did not take the report in %s: %w", savedAs, err)
	}

	keepScanReport(out, run.reportDir, cfg, report)
	var refused *APIError
	if !errors.As(err, &refused) {
		// No answer, or one that cannot be read: the report may have arrived.
		outln(out, "The server may have taken the report all the same: "+
			"look at its scan list before sending it again.")
	}
	return "", fmt.Errorf("the scan ran but the server did not take its report: %w", err)
}

// keepScanReport saves the report of a scan the server did not store and
// says, on out, where it is and how to send it without scanning again.
func keepScanReport(out io.Writer, dir string, cfg *scanning.ScanConfig, report *nmapReport) {
	path, err := saveScanReport(dir, report)
	if err != nil {
		outf(out, "The report could not be saved: %v\n", err)
		return
	}
	outf(out, "The report is saved in %s. To send it without scanning again:\n  %s\n",
		path, resendCommand(cfg, path))
}

// saveScanReport writes report to a new file in dir that only this user can
// read, and returns the file's path. The file is nmap's XML followed by the
// server's snapshot in a comment, which readSavedReport reads back.
func saveScanReport(dir string, report *nmapReport) (string, error) {
	file, err := os.CreateTemp(dir, savedReportPattern)
	if err != nil {
		return "", err
	}
	content := fmt.Appendf(bytes.Clone(report.xml), "\n<!-- scanorama snapshot %s -->\n", report.snapshot)
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return file.Name(), nil
}

// resendCommand is the command that sends the saved report of the scan cfg
// describes.
func resendCommand(cfg *scanning.ScanConfig, path string) string {
	command := fmt.Sprintf("scanorama scan --local --report %s --targets %s --type %s",
		shellQuote(path), shellQuote(strings.Join(cfg.Targets, ",")), cfg.ScanType)
	if cfg.Ports != "" {
		command += " --ports " + shellQuote(cfg.Ports)
	}
	return command
}

// shellSafe matches text a shell takes as one word, unchanged.
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellQuote returns s as one word of a POSIX shell command.
func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// fetchApplicableExclusions returns the address ranges the server says a
// scan of targets must skip.
func fetchApplicableExclusions(client *APIClient, targets []string, userOnly bool) ([]string, error) {
	query := url.Values{}
	query.Set("targets", strings.Join(targets, ","))
	if userOnly {
		query.Set("user_only", "true")
	}
	resp, err := client.Get(applicableExclusionsEndpoint + "?" + query.Encode())
	if err != nil {
		return nil, err
	}
	var body struct {
		Exclusions []string `json:"exclusions"`
	}
	if err := decodeBody(resp, &body); err != nil {
		return nil, err
	}
	return body.Exclusions, nil
}

// fetchScanSnapshot asks the server to mark its inventory as it is now.
func fetchScanSnapshot(client *APIClient) (string, error) {
	resp, err := client.Get(scanSnapshotEndpoint)
	if err != nil {
		return "", err
	}
	var body struct {
		Snapshot string `json:"snapshot"`
	}
	if err := decodeBody(resp, &body); err != nil {
		return "", err
	}
	if !snapshotText.MatchString(body.Snapshot) {
		return "", fmt.Errorf("the server's answer has no snapshot this command can keep")
	}
	return body.Snapshot, nil
}

// importScanReport sends the report of the scan cfg describes to the server
// and returns the ID of the scan it created.
func importScanReport(
	client *APIClient, cfg *scanning.ScanConfig, name string, report *nmapReport,
) (string, error) {
	body := map[string]interface{}{
		payloadKeyName:    name,
		payloadKeyTargets: cfg.Targets,
		"scan_type":       cfg.ScanType,
		"nmap_xml":        string(report.xml),
		"snapshot":        report.snapshot,
	}
	if cfg.Ports != "" {
		body["ports"] = cfg.Ports
	}
	resp, err := client.withTimeout(scanImportTimeout).Post(scanImportEndpoint, body)
	if err != nil {
		return "", err
	}
	var scan apiScan
	if err := decodeBody(resp, &scan); err != nil {
		return "", err
	}
	if scan.ID == "" {
		return "", fmt.Errorf("the server's answer names no scan")
	}
	return scan.ID, nil
}

// localScanName names a scan after the machine that ran it.
func localScanName(scanner string, targets int) string {
	name := fmt.Sprintf("Remote scan of %d target(s)", targets)
	if scanner != "" {
		name = fmt.Sprintf("Remote scan from %s of %d target(s)", scanner, targets)
	}
	return truncateText(name, maxScanNameLen)
}

// localScanError explains a failed nmap run to the person at this machine.
// nmap names missing raw-socket rights in more than one way, and not always
// in a way this command sees, so a scan type that needs them gets the advice
// whenever nmap itself exited with an error and this command is not root.
func localScanError(err error, cfg *scanning.ScanConfig, root bool) error {
	const advice = "run the command with sudo, or use --type connect"
	if errors.Is(err, scanning.ErrRawSocketsRequired) {
		return fmt.Errorf("%w\nThis scan type needs raw sockets: %s", err, advice)
	}
	var nmapExit *exec.ExitError
	if !root && errors.As(err, &nmapExit) && scanning.NeedsRawSockets(cfg) {
		return fmt.Errorf("%w\nThis scan type needs raw sockets. If nmap lacks them here, %s", err, advice)
	}
	return err
}

// targetAddressCount returns how many addresses targets cover, for a timeout
// estimate. CIDRs and octet ranges count the addresses they contain.
func targetAddressCount(targets []string) int {
	total := 0
	for _, target := range targets {
		total += services.TargetAddressCount(target)
		if total >= services.MaxScanAddresses {
			return services.MaxScanAddresses
		}
	}
	return total
}

// scannerName returns this machine's host name for the scan's name, or ""
// when it has none.
func scannerName() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}
