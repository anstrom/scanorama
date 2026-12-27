// Package cli provides command-line interface commands for the Scanorama network scanner.
// This file holds the profiles commands, which run against the API.
package cli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/scanning"
)

const (
	profilesEndpoint = "/profiles"
	scansEndpoint    = "/scans"

	profileDetailSeparator   = 50
	profilesPageSize         = 100
	profileListSeparatorLen  = 100
	maxOSFamilyDisplayLen    = 15
	maxDescriptionDisplayLen = 40
	maxPortsBeforeTruncate   = 5
	maxPortsListedInFull     = 10

	scanStatusCompleted = "completed"
	scanStatusFailed    = "failed"

	// profileTestPollInterval is how often a test scan's status is read.
	profileTestPollInterval = 2 * time.Second
	// profileTestTimeout bounds how long `profiles test` waits for the scan.
	profileTestTimeout = 10 * time.Minute

	// maxScanNameLen is the longest scan name the API accepts.
	maxScanNameLen = 100
	// scanResultsPageSize is the largest page of results the API serves.
	scanResultsPageSize = 100
)

var (
	profileTestTarget string
	profileTestDryRun bool
)

// profilesCmd represents the profiles command.
var profilesCmd = &cobra.Command{
	Use:   "profiles",
	Short: "Manage scan profiles",
	Long: `View and manage scan profiles that define scanning configurations
for different operating systems and use cases. Profiles contain
predefined port lists, scan types, and timing configurations.

These commands talk to the Scanorama API server.`,
	Example: `  scanorama profiles list
  scanorama profiles show windows-server
  scanorama profiles test linux-server --target 192.168.1.10`,
}

// profilesListCmd represents the profiles list command.
var profilesListCmd = &cobra.Command{
	Use:   cmdList,
	Short: "List all available scan profiles",
	Long: `Display a list of all available scan profiles with their
basic information including name, description, and target OS family.`,
	Run: runProfilesList,
}

// profilesShowCmd represents the profiles show command.
var profilesShowCmd = &cobra.Command{
	Use:   "show <profile>",
	Short: "Show details of a specific scan profile",
	Long: `Display detailed information about a specific scan profile
including all configuration options, port specifications, and usage examples.
The profile is given by its ID or its name.`,
	Args: cobra.ExactArgs(1),
	Run:  runProfilesShow,
}

// profilesTestCmd represents the profiles test command.
var profilesTestCmd = &cobra.Command{
	Use:   "test <profile>",
	Short: "Test a scan profile against a target",
	Long: `Run a scan of one target host with a profile and print what it finds.
The server runs the scan, so it uses the server's nmap and privileges, and
the scan appears in the scan list like any other. Use --dry-run to print
the profile's configuration without scanning.`,
	Args: cobra.ExactArgs(1),
	Run:  runProfilesTest,
}

func init() {
	rootCmd.AddCommand(profilesCmd)
	profilesCmd.AddCommand(profilesListCmd)
	profilesCmd.AddCommand(profilesShowCmd)
	profilesCmd.AddCommand(profilesTestCmd)

	profilesTestCmd.Flags().StringVar(&profileTestTarget, "target", "",
		"Target host or IP address to test the profile against")
	profilesTestCmd.Flags().BoolVar(&profileTestDryRun, "dry-run", false,
		"Show scan configuration without actually running the scan")

	if err := profilesTestCmd.MarkFlagRequired("target"); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to mark target flag as required: %v\n", err)
	}
}

// apiProfile is a scan profile as the API returns it.
type apiProfile struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	ScanType    string            `json:"scan_type"`
	Ports       string            `json:"ports"`
	Options     map[string]string `json:"options"`
	Timing      struct {
		Template string `json:"template"`
	} `json:"timing"`
	OSFamily         []string  `json:"os_family"`
	OSPattern        []string  `json:"os_pattern"`
	Priority         int       `json:"priority"`
	Scripts          []string  `json:"scripts"`
	ServiceDetection bool      `json:"service_detection"`
	OSDetection      bool      `json:"os_detection"`
	ScriptScan       bool      `json:"script_scan"`
	MaxRetries       int       `json:"max_retries"`
	MaxRatePPS       int       `json:"max_rate_pps"`
	BuiltIn          bool      `json:"default"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// apiScan is the part of a scan the profile test reads.
type apiScan struct {
	ID           string  `json:"id"`
	Status       string  `json:"status"`
	ErrorMessage *string `json:"error_message"`
}

// apiScanResults is the outcome of a finished scan.
type apiScanResults struct {
	TotalHosts int             `json:"total_hosts"`
	OpenPorts  int             `json:"open_ports"`
	Results    []apiScanResult `json:"results"`
}

// apiScanResult is one port a scan found on one host.
type apiScanResult struct {
	HostIP   string `json:"host_ip"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	State    string `json:"state"`
	Service  string `json:"service"`
}

// runProfilesCommand runs fn against the API and exits non-zero on failure.
func runProfilesCommand(cmd *cobra.Command, operation string, fn func(*APIClient, io.Writer) error) {
	client := mustCreateAPIClient()
	if err := fn(client, cmd.OutOrStdout()); err != nil {
		reportCommandError(cmd.ErrOrStderr(), operation, printableProfileError(err))
		os.Exit(1)
	}
}

// printableProfileError applies the terminal security fix to error details
// while preserving the API status hints and any context such as a scan ID.
func printableProfileError(err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if prefix, ok := strings.CutSuffix(err.Error(), apiErr.Error()); ok {
			detail := *apiErr
			detail.Message = printable(detail.Message)
			detail.RequestID = printable(detail.RequestID)
			return fmt.Errorf("%s%w", printable(prefix), &detail)
		}
	}
	return errors.New(printable(err.Error()))
}

func runProfilesList(cmd *cobra.Command, _ []string) {
	runProfilesCommand(cmd, "list profiles", profilesList)
}

func runProfilesShow(cmd *cobra.Command, args []string) {
	runProfilesCommand(cmd, "show profile", func(client *APIClient, out io.Writer) error {
		return profilesShow(client, out, args[0])
	})
}

func runProfilesTest(cmd *cobra.Command, args []string) {
	runProfilesCommand(cmd, "test profile", func(client *APIClient, out io.Writer) error {
		wait := scanWait{interval: profileTestPollInterval, timeout: profileTestTimeout}
		return profilesTest(client, out, args[0], profileTestTarget, profileTestDryRun, wait)
	})
}

func profilesList(client *APIClient, out io.Writer) error {
	profiles, err := fetchProfiles(client)
	if err != nil {
		return err
	}
	displayProfiles(out, profiles)
	return nil
}

func profilesShow(client *APIClient, out io.Writer, nameOrID string) error {
	profile, err := findProfile(client, nameOrID)
	if err != nil {
		return err
	}
	displayProfileDetails(out, profile)
	return nil
}

// scanWait says how often and for how long to poll a running scan.
type scanWait struct {
	interval time.Duration
	timeout  time.Duration
}

func profilesTest(client *APIClient, out io.Writer, nameOrID, target string, dryRun bool, wait scanWait) error {
	if err := scanning.ValidateTargetFamilies(target); err != nil {
		return err
	}
	if err := validateIP(target); err != nil {
		return fmt.Errorf("invalid target IP '%s': %w", printable(target), printableProfileError(err))
	}
	profile, err := findProfile(client, nameOrID)
	if err != nil {
		return err
	}
	if dryRun {
		displayTestConfiguration(out, profile, target)
		return nil
	}

	name := printable(profile.Name)
	outf(out, "Testing profile '%s' against target '%s'...\n", name, printable(target))
	outln(out, strings.Repeat("-", profileDetailSeparator))
	outf(out, "  Scan type: %s\n  Ports: %s\n  Timing: %s\n\n",
		printable(profile.ScanType), printable(profile.Ports), printable(profile.Timing.Template))

	scanID, err := startProfileTestScan(client, profile, target)
	if err != nil {
		return err
	}
	outf(out, "Scan %s started; waiting for it to finish...\n", printable(scanID))

	if err := waitForScan(client, scanID, wait); err != nil {
		return err
	}

	results, err := fetchScanResults(client, scanID)
	if err != nil {
		return err
	}
	displayScanResults(out, results)
	outf(out, "\nProfile '%s' test completed\n", name)
	return nil
}

// startProfileTestScan creates a scan of target with the profile and starts it.
func startProfileTestScan(client *APIClient, profile *apiProfile, target string) (string, error) {
	return createAndStartScan(client, map[string]interface{}{
		payloadKeyName:      truncateText(fmt.Sprintf("Profile test: %s on %s", profile.ID, target), maxScanNameLen),
		payloadKeyTargets:   []string{target},
		payloadKeyProfileID: profile.ID,
	})
}

// createAndStartScan creates a scan from the request body and starts it.
func createAndStartScan(client *APIClient, body map[string]interface{}) (string, error) {
	resp, err := client.Post(scansEndpoint, body)
	if err != nil {
		return "", err
	}
	var scan apiScan
	if err := decodeBody(resp, &scan); err != nil {
		return "", err
	}
	if _, err := client.Post(scansEndpoint+"/"+url.PathEscape(scan.ID)+"/start", nil); err != nil {
		return "", fmt.Errorf("scan %s was created but could not be started: %w", printable(scan.ID), err)
	}
	return scan.ID, nil
}

// fetchScanResults returns every result row of a scan. The endpoint pages
// without saying how many pages there are, so a short page ends the read.
func fetchScanResults(client *APIClient, scanID string) (*apiScanResults, error) {
	var all apiScanResults
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("page_size", strconv.Itoa(scanResultsPageSize))

		resp, err := client.Get(scansEndpoint + "/" + url.PathEscape(scanID) + "/results?" + query.Encode())
		if err != nil {
			return nil, err
		}
		if err := requireFields(resp, "results", "total_hosts", "open_ports"); err != nil {
			return nil, err
		}
		var body apiScanResults
		if err := decodeBody(resp, &body); err != nil {
			return nil, err
		}
		all.TotalHosts, all.OpenPorts = body.TotalHosts, body.OpenPorts
		all.Results = append(all.Results, body.Results...)
		if len(body.Results) < scanResultsPageSize {
			return &all, nil
		}
	}
}

// scanFailedError is waitForScan's error for a scan the server ended as failed.
type scanFailedError struct {
	scanID, reason string
}

func (e *scanFailedError) Error() string {
	return fmt.Sprintf("scan %s failed: %s", printable(e.scanID), printable(e.reason))
}

// waitForScan polls the scan until it completes, fails, or wait.timeout passes.
func waitForScan(client *APIClient, scanID string, wait scanWait) error {
	return waitForScanUntil(client, scanID, time.Now().Add(wait.timeout), wait)
}

// waitForScanUntil is waitForScan with a deadline several scans can share.
// A scan that has finished is reported also after the deadline.
func waitForScanUntil(client *APIClient, scanID string, deadline time.Time, wait scanWait) error {
	for {
		resp, err := client.Get(scansEndpoint + "/" + url.PathEscape(scanID))
		if err != nil {
			return err
		}
		var scan apiScan
		if err := decodeBody(resp, &scan); err != nil {
			return err
		}
		switch scan.Status {
		case scanStatusCompleted:
			return nil
		case scanStatusFailed:
			reason := "no reason given"
			if scan.ErrorMessage != nil && *scan.ErrorMessage != "" {
				reason = *scan.ErrorMessage
			}
			return &scanFailedError{scanID: scanID, reason: reason}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("scan %s is still %s after %s; it keeps running on the server (see Scans in the web UI)",
				printable(scanID), printable(scan.Status), wait.timeout)
		}
		time.Sleep(wait.interval)
	}
}

// fetchProfiles returns every profile, following the API's pagination.
func fetchProfiles(client *APIClient) ([]apiProfile, error) {
	profiles := make([]apiProfile, 0)
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("page_size", strconv.Itoa(profilesPageSize))

		resp, err := client.Get(profilesEndpoint + "?" + query.Encode())
		if err != nil {
			return nil, err
		}
		items, totalPages, err := decodePage[apiProfile](resp)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, items...)
		if page >= totalPages || len(items) == 0 {
			return profiles, nil
		}
	}
}

// findProfile returns the profile with the given ID or, failing that, the
// one profile with the given name.
func findProfile(client *APIClient, nameOrID string) (*apiProfile, error) {
	// An argument such as "." or "x/stats" would address another route.
	if !strings.ContainsAny(nameOrID, "/") && nameOrID != "." && nameOrID != ".." {
		resp, err := client.Get(profilesEndpoint + "/" + url.PathEscape(nameOrID))
		switch {
		case err == nil:
			var profile apiProfile
			if err := decodeBody(resp, &profile); err != nil {
				return nil, err
			}
			if profile.ID != "" {
				return &profile, nil
			}
		case !isAPIStatus(err, http.StatusNotFound):
			return nil, err
		}
	}

	profiles, err := fetchProfiles(client)
	if err != nil {
		return nil, err
	}
	var matches []*apiProfile
	for i := range profiles {
		if profiles[i].Name == nameOrID {
			matches = append(matches, &profiles[i])
		}
	}
	switch len(matches) {
	case 0:
		return nil, errors.New("profile '" + printable(nameOrID) + "' not found")
	case 1:
		return matches[0], nil
	default:
		ids := make([]string, len(matches))
		for i, m := range matches {
			ids[i] = m.ID
		}
		return nil, fmt.Errorf("%d profiles are named '%s'; use an ID: %s",
			len(matches), printable(nameOrID), printable(strings.Join(ids, ", ")))
	}
}

func displayProfiles(out io.Writer, profiles []apiProfile) {
	if len(profiles) == 0 {
		outln(out, "No scan profiles found")
		return
	}

	outf(out, "Found %d scan profile(s):\n\n", len(profiles))
	outf(out, "%-20s %-12s %-15s %-40s %s\n", "Name", "Scan Type", "OS Family", "Description", "Built-in")
	outln(out, strings.Repeat("-", profileListSeparatorLen))

	for i := range profiles {
		profile := &profiles[i]
		osFamily := "Any"
		if len(profile.OSFamily) > 0 {
			osFamily = truncateText(printable(strings.Join(profile.OSFamily, ",")), maxOSFamilyDisplayLen)
		}
		builtIn := "No"
		if profile.BuiltIn {
			builtIn = "Yes"
		}
		outf(out, "%-20s %-12s %-15s %-40s %s\n",
			printable(profile.Name),
			printable(profile.ScanType),
			osFamily,
			truncateText(printable(profile.Description), maxDescriptionDisplayLen),
			builtIn)
	}

	outf(out, "\nUse 'scanorama profiles show <name>' to view profile details\n")
	outf(out, "Use 'scanorama profiles test <name> --target <host>' to test a profile\n")
}

func displayProfileDetails(out io.Writer, profile *apiProfile) {
	outf(out, "Profile: %s\n", printable(profile.Name))
	outln(out, strings.Repeat("=", profileDetailSeparator))
	outf(out, "ID: %s\n", printable(profile.ID))
	outf(out, "Description: %s\n", printable(profile.Description))

	if len(profile.OSFamily) > 0 {
		outf(out, "OS Family: %s\n", printable(strings.Join(profile.OSFamily, ", ")))
	} else {
		outf(out, "OS Family: Any\n")
	}
	if len(profile.OSPattern) > 0 {
		outf(out, "OS Patterns: %s\n", printable(strings.Join(profile.OSPattern, ", ")))
	}

	outf(out, "Scan Type: %s\n", printable(profile.ScanType))
	outf(out, "Ports: %s\n", printable(profile.Ports))
	outf(out, "Timing: %s\n", printable(profile.Timing.Template))
	outf(out, "Priority: %d\n", profile.Priority)
	outf(out, "Built-in: %t\n", profile.BuiltIn)
	outf(out, "Created: %s\n", profile.CreatedAt.Format(timeFormatSeconds))
	outf(out, "Updated: %s\n", profile.UpdatedAt.Format(timeFormatSeconds))

	if len(profile.Scripts) > 0 {
		outf(out, "Scripts: %s\n", printable(strings.Join(profile.Scripts, ", ")))
	}
	outf(out, "Service detection: %t\n", profile.ServiceDetection)
	outf(out, "OS detection: %t\n", profile.OSDetection)
	outf(out, "Script scan: %t\n", profile.ScriptScan)
	if profile.MaxRetries > 0 {
		outf(out, "Max retries: %d\n", profile.MaxRetries)
	}
	if profile.MaxRatePPS > 0 {
		outf(out, "Max rate: %d packets/s\n", profile.MaxRatePPS)
	}
	if len(profile.Options) > 0 {
		outf(out, "Options: %s\n", printable(fmt.Sprintf("%+v", profile.Options)))
	}
	if profile.Ports != "" {
		outln(out, "\nPort Configuration:")
		displayPortList(out, profile.Ports)
	}

	// The ID, not the name: scan takes only the ID.
	id := profileIDArg(profile.ID)
	outf(out, "\nTo use this profile:\n")
	outf(out, "  scanorama scan --targets <host> --profile %s\n", id)
	outf(out, "  scanorama profiles test %s --target <host>\n", id)
}

// harmlessArg matches text that every shell reads as one unchanged word and
// that a command does not take for a flag.
var harmlessArg = regexp.MustCompile(`^[\p{L}\p{N}_.][\p{L}\p{N}_.-]*$`)

// profileIDArg returns the ID for a command that is printed to be copied, or a
// placeholder. An ID is made from the profile's name, so it can hold anything.
func profileIDArg(id string) string {
	if harmlessArg.MatchString(id) {
		return id
	}
	return "<profile-id>"
}

// printable returns s with the characters that would act on a terminal, such
// as escapes and newlines, replaced by spaces.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, s)
}

func displayPortList(out io.Writer, ports string) {
	ports = printable(ports)
	switch {
	case strings.Contains(ports, ","):
		portList := strings.Split(ports, ",")
		outf(out, "  Specific ports: %d ports specified\n", len(portList))
		if len(portList) <= maxPortsListedInFull {
			outf(out, "  Ports: %s\n", ports)
		} else {
			first := strings.Join(portList[:maxPortsBeforeTruncate], ",")
			outf(out, "  Ports: %s... (and %d more)\n", first, len(portList)-maxPortsBeforeTruncate)
		}
	case strings.Contains(ports, "-"):
		outf(out, "  Port range: %s\n", ports)
	case strings.HasPrefix(ports, "T:"):
		outf(out, "  Top ports: %s\n", ports)
	default:
		outf(out, "  Port specification: %s\n", ports)
	}
}

func displayTestConfiguration(out io.Writer, profile *apiProfile, target string) {
	target = printable(target)
	outf(out, "Test Configuration for Profile: %s\n", printable(profile.Name))
	outln(out, strings.Repeat("=", profileDetailSeparator))
	outf(out, "Target: %s\n", target)
	outf(out, "Scan Type: %s\n", printable(profile.ScanType))
	outf(out, "Ports: %s\n", printable(profile.Ports))
	outf(out, "Timing: %s\n", printable(profile.Timing.Template))

	if len(profile.Scripts) > 0 {
		outf(out, "Scripts: %s\n", printable(strings.Join(profile.Scripts, ", ")))
	}

	outln(out, "\nThis configuration would perform:")
	displayPortList(out, profile.Ports)

	outf(out, "\nTo actually run this test:\n")
	outf(out, "  scanorama profiles test %s --target %s\n", profileIDArg(profile.ID), target)
}

func displayScanResults(out io.Writer, results *apiScanResults) {
	outf(out, "\nHosts with results: %d\n", results.TotalHosts)
	outf(out, "Open ports found: %d\n", results.OpenPorts)
	if len(results.Results) == 0 {
		return
	}

	outf(out, "\n%-16s %-10s %-10s %s\n", "Host", "Port", "State", "Service")
	for i := range results.Results {
		r := &results.Results[i]
		port := fmt.Sprintf("%d/%s", r.Port, printable(r.Protocol))
		outf(out, "%-16s %-10s %-10s %s\n", printable(r.HostIP), port, printable(r.State), printable(r.Service))
	}
}
