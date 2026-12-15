// Package cli provides command-line interface commands for the Scanorama network scanner.
// This package implements the Cobra-based CLI structure with commands for scanning,
// discovery, host management, scheduling, and daemon operations.
package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const (
	// Scan operation constants.
	defaultScanTimeout = 300 // default scan timeout in seconds

	// maxScanTargets is the most targets the API accepts in one scan.
	maxScanTargets = 100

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
waits for it and prints the result.`,
	Example: `  scanorama scan --live-hosts
  scanorama scan --targets 192.168.1.10-20
  scanorama scan --targets "192.168.1.1,192.168.1.10" --ports "22,80,443"
  scanorama scan --targets 192.168.1.10 --profile linux-server
  scanorama scan --live-hosts --type aggressive
  scanorama scan --live-hosts --os-family windows --type aggressive`,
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
	scanCmd.Flags().Lookup("timeout").Usage = "Seconds to wait for the scan; it keeps running on the server after that"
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
	if err := scanRun(client, cmd.OutOrStdout(), opts, wait); err != nil {
		reportCommandError(cmd.ErrOrStderr(), "run scan", err)
		os.Exit(1)
	}
}

// scanOptions is what the scan flags ask for. An empty ScanType or Ports means
// "let the profile decide".
type scanOptions struct {
	Targets   []string
	LiveHosts bool
	OSFamily  string
	Ports     string
	ScanType  string
	Profile   string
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

	opts := &scanOptions{
		LiveHosts: scanLiveHosts, OSFamily: scanOSFamily, Profile: scanProfile,
		Ports: scanPorts, ScanType: scanType,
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
		if len(opts.Targets) == 0 {
			return nil, fmt.Errorf("no valid targets found in '%s'", scanTargets)
		}
	}
	return opts, nil
}

// scanRun creates a scan on the server, starts it, waits for it and prints
// what it found.
func scanRun(client *APIClient, out io.Writer, opts *scanOptions, wait scanWait) error {
	targets := opts.Targets
	if opts.LiveHosts {
		var err error
		targets, err = liveHostTargets(client, opts.OSFamily)
		if err != nil {
			return err
		}
	}
	if len(targets) == 0 {
		if opts.OSFamily != "" {
			outf(out, "No live hosts found with OS family '%s'\n", opts.OSFamily)
		} else {
			outln(out, "No live hosts found. Run discovery first.")
		}
		return nil
	}
	if len(targets) > maxScanTargets {
		return fmt.Errorf("%d targets is more than one scan accepts (%d); narrow the selection or use a CIDR",
			len(targets), maxScanTargets)
	}

	body := map[string]interface{}{
		payloadKeyName: fmt.Sprintf("CLI scan of %d target(s)", len(targets)),
		"targets":      targets,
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

	outf(out, "Starting scan of %d target(s)...\n", len(targets))
	scanID, err := createAndStartScan(client, body)
	if err != nil {
		return err
	}
	outf(out, "Scan %s started; waiting for it to finish...\n", scanID)
	if err := waitForScan(client, scanID, wait); err != nil {
		return err
	}

	results, err := fetchScanResults(client, scanID)
	if err != nil {
		return err
	}
	outln(out, "\nScan completed successfully!")
	displayScanResults(out, results)
	return nil
}

// liveHostTargets returns the addresses of the hosts that are up and not
// ignored, optionally of one OS family.
func liveHostTargets(client *APIClient, osFamily string) ([]string, error) {
	filters := HostFilters{Status: hostStatusUp, OSFamily: osFamily}
	hosts, err := fetchHosts(client, filters)
	if err != nil {
		return nil, err
	}
	live := filterHosts(hosts, filters, time.Now())
	targets := make([]string, len(live))
	for i := range live {
		targets[i] = live[i].IP
	}
	return targets, nil
}

func validatePorts(ports string) error {
	if ports == "" {
		return fmt.Errorf("empty port specification")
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
