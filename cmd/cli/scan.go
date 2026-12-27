// Package cli provides command-line interface commands for the Scanorama network scanner.
// This package implements the Cobra-based CLI structure with commands for scanning,
// discovery, host management, scheduling, and daemon operations.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	// Scan operation constants.
	defaultScanTimeout = 300 // default scan timeout in seconds

	// maxScanTargets is the most targets the API accepts in one scan.
	maxScanTargets = services.MaxTargetCount

	cliScanTypeList = "connect, syn, ack, udp, aggressive, comprehensive"
)

// validCLIScanTypes are the scan types the API accepts.
var validCLIScanTypes = map[string]bool{
	scanTypeConnect: true, "syn": true, "ack": true, "udp": true, "aggressive": true, "comprehensive": true,
}

var (
	scanTargets   string
	scanLiveHosts bool
	scanPorts     string
	scanType      string
	scanProfile   string
	scanTimeout   int
	scanOSFamily  string
	scanLocal     bool
	scanReport    string
)

// scanCmd represents the scan command.
var scanCmd = &cobra.Command{
	Use:   cmdScan,
	Short: "Scan hosts for open ports and services",
	Long: `Scan discovered hosts or specific targets for open ports,
running services, and other network information.

You can either scan specific targets using --targets, or scan all
discovered live hosts using --live-hosts. Various scan types are
available depending on your needs and privileges.

The scan runs on the Scanorama server, with the server's nmap and
privileges, and appears in the scan list like any other. This command
waits for it and prints the result. --live-hosts with more than 100 live
hosts starts one scan per 100 hosts.

With --local the scan runs on this machine instead, with its nmap, and
the report is sent to the server, which stores it as a remote scan. Use it
on a machine in a network segment the server cannot reach. That machine
needs only this executable, nmap, the server's URL (SCANORAMA_SERVER_URL)
and an API key. The server's exclusions still apply: they are read first
and nmap skips them. The server stores what the report says and does not
probe those hosts itself.

If the server does not take the report, the report is saved in a file and
the command to send it later is printed: --local --report FILE sends that
saved report of the given targets without running nmap. An nmap report
made any other way is refused: it lacks the mark the server gives before a
scan, which tells it what has changed since.`,
	Example: `  scanorama scan --live-hosts
  scanorama scan --targets 192.168.1.10-20
  scanorama scan --targets "192.168.1.1,192.168.1.10" --ports "22,80,443"
  scanorama scan --targets 192.168.1.10 --profile linux-server
  scanorama scan --live-hosts --type aggressive
  scanorama scan --live-hosts --os-family windows --type aggressive
  SCANORAMA_SERVER_URL=https://scanorama.lan:8080 scanorama scan --local --targets 10.0.5.0/24
  sudo -E scanorama scan --local --targets 10.0.5.0/24 --type syn`,
	Run: runScan,
}

func init() {
	rootCmd.AddCommand(scanCmd)

	// Define flags
	scanCmd.Flags().StringVar(&scanTargets, "targets", "", "Comma-separated list of targets to scan")
	scanCmd.Flags().BoolVar(&scanLiveHosts, "live-hosts", false, "Scan only discovered live hosts")
	scanCmd.Flags().StringVar(&scanPorts, "ports", "22,80,443,8080,8443", "Ports to scan (comma-separated)")
	scanCmd.Flags().StringVar(&scanType, "type", scanTypeConnect,
		"Scan type: "+cliScanTypeList)
	scanCmd.Flags().StringVar(&scanProfile, "profile", "", "Scan profile to use (overrides scan type)")
	scanCmd.Flags().IntVar(&scanTimeout, "timeout", defaultScanTimeout, "Scan timeout in seconds")
	scanCmd.Flags().StringVar(&scanOSFamily, "os-family", "",
		"Scan only hosts with specific OS family (windows, linux, macos)")

	scanCmd.Flags().BoolVar(&scanLocal, "local", false,
		"Run nmap on this machine and send its report to the server (a remote scan)")
	scanCmd.Flags().StringVar(&scanReport, "report", "",
		"With --local: send this report, which an earlier scan --local saved, instead of running nmap")

	// Make targets and live-hosts mutually exclusive
	scanCmd.MarkFlagsMutuallyExclusive("targets", "live-hosts")

	// Add detailed flag descriptions
	scanCmd.Flags().Lookup("targets").Usage = "Specific targets to scan " +
		"(e.g., '192.168.1.1,192.168.1.10' or '192.168.1.1-10')"
	scanCmd.Flags().Lookup("live-hosts").Usage = "Scan all hosts discovered as 'up' in previous discovery"
	scanCmd.Flags().Lookup("ports").Usage = "Port specification: '80,443' or '1-1000'"
	scanCmd.Flags().Lookup("type").Usage = "Scan type: connect (default), syn (the server's nmap needs " +
		"raw-socket rights), ack, udp, aggressive, comprehensive"
	scanCmd.Flags().Lookup("profile").Usage = "Use predefined scan profile (windows-server, linux-server, etc.)"
	scanCmd.Flags().Lookup("timeout").Usage = "Seconds to wait for the scan; it keeps running on the server " +
		"after that. With --local: seconds nmap may run (default: estimated from the ports and addresses)"
	scanCmd.Flags().Lookup("os-family").Usage = "Filter targets by OS family when using --live-hosts"
}

func runScan(cmd *cobra.Command, _ []string) {
	opts, err := buildScanOptions(cmd.Flags().Changed("ports"), cmd.Flags().Changed("type"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	client := mustCreateAPIClient()
	wait := scanWait{interval: profileTestPollInterval, timeout: time.Duration(scanTimeout) * time.Second}
	if opts.Local {
		err = runScanLocal(cmd, client, opts, wait)
	} else {
		err = scanRun(client, cmd.OutOrStdout(), opts, wait)
	}
	if err != nil {
		reportCommandError(cmd.ErrOrStderr(), "run scan", err)
		os.Exit(1)
	}
}

// runScanLocal runs the scan with this machine's nmap.
func runScanLocal(cmd *cobra.Command, client *APIClient, opts *scanOptions, wait scanWait) error {
	run := localRun{wait: wait, scanner: scannerName(), root: os.Geteuid() == 0}
	if cmd.Flags().Changed("timeout") {
		run.timeoutSec = scanTimeout
	}
	return scanLocalRun(cmd.Context(), client, cmd.OutOrStdout(), opts, run)
}

// scanOptions is what the scan flags ask for. An empty ScanType or Ports means
// "let the profile decide".
type scanOptions struct {
	targetHostIDs map[string]string
	Targets       []string
	LiveHosts     bool
	OSFamily      string
	Ports         string
	ScanType      string
	Profile       string
	// Local runs nmap on this machine instead of on the server.
	Local bool
	// Report, with Local, is an nmap XML report to send instead of
	// running nmap.
	Report string
}

// checkLocalFlags refuses the flag combinations that make no sense for a
// scan run on this machine, or without one.
func checkLocalFlags() error {
	switch {
	case scanLocal && scanProfile != "":
		return fmt.Errorf("--profile cannot be used with --local: profiles are applied by the server; " +
			"give --type and --ports instead")
	case scanReport != "" && !scanLocal:
		return fmt.Errorf("--report needs --local: it sends the report of a scan run on this machine")
	case scanReport != "" && scanLiveHosts:
		return fmt.Errorf("--report needs --targets: name the targets the report is of")
	}
	return nil
}

// buildScanOptions validates the scan flags. With a profile, ports and scan
// type are sent only when the user set them explicitly.
func buildScanOptions(portsSet, typeSet bool) (*scanOptions, error) {
	if !scanLiveHosts && scanTargets == "" {
		return nil, fmt.Errorf("either --targets or --live-hosts must be specified")
	}
	if !validCLIScanTypes[scanType] {
		return nil, fmt.Errorf("invalid scan type '%s'. Valid types: %s", scanType, cliScanTypeList)
	}
	if err := validatePorts(scanPorts); err != nil {
		return nil, fmt.Errorf("invalid port specification '%s': %w", scanPorts, err)
	}
	if scanTimeout <= 0 {
		return nil, fmt.Errorf("--timeout must be positive")
	}
	if err := checkLocalFlags(); err != nil {
		return nil, err
	}

	opts := &scanOptions{
		LiveHosts: scanLiveHosts, OSFamily: scanOSFamily, Profile: scanProfile,
		Ports: scanPorts, ScanType: scanType, Local: scanLocal, Report: scanReport,
	}
	if scanProfile != "" {
		if !portsSet {
			opts.Ports = ""
		}
		if !typeSet {
			opts.ScanType = ""
		}
	}
	if !scanLiveHosts {
		opts.Targets = parseTargets(scanTargets)
		if err := scanning.ValidateTargetFamilies(opts.Targets...); err != nil {
			return nil, err
		}
		if len(opts.Targets) == 0 {
			return nil, fmt.Errorf("no valid targets found in '%s'", scanTargets)
		}
	}
	return opts, nil
}

// scanRun scans the targets on the server, waits and prints what was found.
// One scan takes at most maxScanTargets targets, so more live hosts than that
// are split over several scans, each checked by the server like any other.
func scanRun(client *APIClient, out io.Writer, opts *scanOptions, wait scanWait) error {
	targets, err := resolveScanTargets(client, out, opts)
	if err != nil || len(targets) == 0 {
		return err
	}
	if !opts.LiveHosts && len(targets) > maxScanTargets {
		return tooManyTargetsError(len(targets))
	}

	outf(out, "Starting scan of %d target(s)...\n", len(targets))
	ids, err := startScans(client, out, opts, slices.Collect(slices.Chunk(targets, maxScanTargets)))
	if err != nil {
		return err
	}
	return reportScans(client, out, ids, wait)
}

// startScans creates and starts one scan per batch and returns their IDs. All
// are started before any is waited for, so a wait that times out leaves none
// of the targets unsubmitted. A batch that network exclusions cover entirely
// is skipped, unless that leaves nothing to scan.
func startScans(client *APIClient, out io.Writer, opts *scanOptions, batches [][]string) ([]string, error) {
	ids := make([]string, 0, len(batches))
	var excluded error
	for i, targets := range batches {
		name := fmt.Sprintf("CLI scan of %d target(s)", len(targets))
		if len(batches) > 1 {
			name = fmt.Sprintf("%s, part %d of %d", name, i+1, len(batches))
		}
		id, err := createAndStartScan(client, scanRequestBody(opts, name, targets))
		switch {
		case err == nil:
			ids = append(ids, id)
			outf(out, "Scan %s started; waiting for it to finish...\n", id)
		case isAllExcluded(err) && len(batches) > 1:
			excluded = err
			outf(out, "Skipped %d host(s): all are covered by network exclusions\n", len(targets))
		default:
			// Said here, not in the error: how an error is reported depends
			// on its kind.
			if len(ids) > 0 {
				outf(out, "Already started and still running on the server: %s\n", strings.Join(ids, ", "))
			}
			return nil, err
		}
	}
	if len(ids) == 0 {
		return nil, excluded
	}
	return ids, nil
}

// isAllExcluded reports whether the server refused a scan because network
// exclusions cover all of its targets.
func isAllExcluded(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == StatusBadRequest &&
		strings.Contains(apiErr.Message, services.AllTargetsExcludedMessage)
}

// scanRequestBody builds the POST /scans body for one batch of targets.
func scanRequestBody(opts *scanOptions, name string, targets []string) map[string]interface{} {
	body := map[string]interface{}{
		payloadKeyName:    name,
		payloadKeyTargets: targets,
	}
	if opts.LiveHosts {
		ids := make(map[string]string, len(targets))
		for _, ip := range targets {
			ids[ip] = opts.targetHostIDs[ip]
		}
		body["target_host_ids"] = ids
	}
	if opts.Ports != "" {
		body["ports"] = opts.Ports
	}
	if opts.ScanType != "" {
		body["scan_type"] = opts.ScanType
	}
	if opts.Profile != "" {
		body[payloadKeyProfileID] = opts.Profile
	}
	return body
}

// reportScans waits for the scans, at most wait.timeout for all of them, and
// prints the results of those that completed. It fails if any did not.
func reportScans(client *APIClient, out io.Writer, ids []string, wait scanWait) error {
	deadline := time.Now().Add(wait.timeout)
	var all apiScanResults
	var failures []error
	for _, id := range ids {
		results, err := awaitScanResults(client, id, deadline, wait)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		all.TotalHosts += results.TotalHosts
		all.OpenPorts += results.OpenPorts
		all.Results = append(all.Results, results.Results...)
	}

	switch completed := len(ids) - len(failures); {
	case len(failures) == 0:
		outln(out, "\nScan completed successfully!")
	case completed == 0:
		return errors.Join(failures...)
	default:
		outf(out, "\n%d of %d scans completed; results of those:\n", completed, len(ids))
	}
	displayScanResults(out, &all)
	return errors.Join(failures...)
}

// awaitScanResults waits until the deadline for a scan and reads its results.
func awaitScanResults(client *APIClient, id string, deadline time.Time, wait scanWait) (*apiScanResults, error) {
	if err := waitForScanUntil(client, id, deadline, wait); err != nil {
		return nil, err
	}
	return fetchScanResults(client, id)
}

// resolveScanTargets returns what opts asks to scan: its targets, or the live
// hosts the server knows, whose IDs it keeps in opts. With no live host to
// scan it says so on out and returns no targets.
func resolveScanTargets(client *APIClient, out io.Writer, opts *scanOptions) ([]string, error) {
	targets := opts.Targets
	if opts.LiveHosts {
		var err error
		targets, opts.targetHostIDs, err = liveHostTargets(client, opts.OSFamily)
		if err != nil {
			return nil, err
		}
	}
	if len(targets) == 0 {
		if opts.OSFamily != "" {
			outf(out, "No live hosts found with OS family '%s'\n", opts.OSFamily)
		} else {
			outln(out, "No live hosts found. Run discovery first.")
		}
		return nil, nil
	}
	if err := scanning.ValidateTargetFamilies(targets...); err != nil {
		return nil, err
	}
	return targets, nil
}

// tooManyTargetsError says that count targets are more than one scan takes.
func tooManyTargetsError(count int) error {
	return fmt.Errorf("%d targets is more than one scan accepts (%d); narrow the selection or use a CIDR",
		count, maxScanTargets)
}

// liveHostTargets returns the addresses of the hosts that are up, not ignored
// and still hold their address, optionally of one OS family.
func liveHostTargets(client *APIClient, osFamily string) (targets []string, ids map[string]string, err error) {
	filters := HostFilters{Status: hostStatusUp, OSFamily: osFamily}
	hosts, err := fetchHosts(client, filters)
	if err != nil {
		return nil, nil, err
	}
	ids = make(map[string]string)
	live := filterHosts(hosts, filters, time.Now())
	targets = make([]string, 0, len(live))
	for i := range live {
		if !live[i].IPVacated {
			targets = append(targets, live[i].IP)
			ids[live[i].IP] = live[i].ID
		}
	}
	return targets, ids, nil
}

func validatePorts(ports string) error {
	if ports == "" {
		return fmt.Errorf("empty port specification")
	}
	// The server's rule, checked before the shortcut below skips the entries.
	if err := scanning.CheckPortEntries(ports); err != nil {
		return err
	}

	// Handle special cases
	if strings.HasPrefix(ports, "T:") {
		return nil // Top ports specification
	}

	// Split by commas and validate each part
	parts := strings.Split(ports, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		if err := validatePortPart(part); err != nil {
			return err
		}
	}

	return nil
}

func validatePortPart(part string) error {
	// Check for range (e.g., "80-443")
	if strings.Contains(part, "-") {
		return validatePortRange(part)
	}
	// Single port
	return validateSinglePort(part)
}

func validatePortRange(part string) error {
	rangeParts := strings.Split(part, "-")
	if len(rangeParts) != 2 {
		return fmt.Errorf("invalid port range: %s", part)
	}

	start, err := parsePort(rangeParts[0])
	if err != nil {
		return fmt.Errorf("invalid start port in range: %s", rangeParts[0])
	}

	end, err := parsePort(rangeParts[1])
	if err != nil {
		return fmt.Errorf("invalid end port in range: %s", rangeParts[1])
	}

	if start > end {
		return fmt.Errorf("start port cannot be greater than end port: %s", part)
	}

	return nil
}

func validateSinglePort(part string) error {
	_, err := parsePort(part)
	if err != nil {
		return fmt.Errorf("invalid port: %s", part)
	}
	return nil
}

func parsePort(portStr string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(portStr))
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("port must be between 1 and 65535")
	}
	return port, nil
}

func parseTargets(targets string) []string {
	if targets == "" {
		return nil
	}

	var result []string
	parts := strings.Split(targets, ",")

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		// Handle range notation (e.g., "192.168.1.1-10")
		if strings.Contains(part, "-") && strings.Count(part, ".") >= 3 {
			// This is an IP range, expand it
			expanded := expandIPRange(part)
			result = append(result, expanded...)
		} else {
			result = append(result, part)
		}
	}

	return result
}

func expandIPRange(ipRange string) []string {
	// Simple implementation for IP ranges like "192.168.1.1-10"
	// For now, just return the original range - the scan engine should handle expansion
	return []string{ipRange}
}
