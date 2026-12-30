// Package cli provides command-line interface commands for the Scanorama network scanner.
// This package implements the Cobra-based CLI structure with commands for scanning,
// discovery, host management, scheduling, and daemon operations.
package cli

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/osfamily"
)

const (
	// Host management constants.
	hostsSeparatorLength = 100 // characters for host list separator
	ipAddressParts       = 4   // expected parts in IP address
	hoursPerDay          = 24  // hours in a day for duration calculation

	hostStatusUp      = db.HostStatusUp
	hostStatusDown    = db.HostStatusDown
	hostStatusGone    = db.HostStatusGone
	hostStatusUnknown = db.HostStatusUnknown
	osFamilyUnknown   = "unknown"

	hostsEndpoint = "/hosts"
	// hostsPageSize is the largest page the API serves.
	hostsPageSize = 100
)

var (
	hostsPlatforms   bool
	hostsStatus      string
	hostsOSFamily    string
	hostsLastSeen    string
	hostsShowIgnored bool
	hostsPendingMAC  bool
	hostsMDNS        bool
)

// hostsCmd represents the hosts command.
var hostsCmd = &cobra.Command{
	Use:   "hosts",
	Short: "Manage discovered hosts",
	Long: `View and manage hosts that have been discovered during network scans.
You can filter hosts by status, operating system family, last seen time,
and whether to include ignored hosts.`,
	Example: `  scanorama hosts
  scanorama hosts --status up
  scanorama hosts --status gone
  scanorama hosts --os windows --last-seen 24h
  scanorama hosts --status down --show-ignored
  scanorama hosts ignore 192.168.1.1`,
	Run: runHosts,
}

// hostsIgnoreCmd represents the hosts ignore command.
var hostsIgnoreCmd = &cobra.Command{
	Use:   "ignore [IP]",
	Short: "Ignore a host from future scans",
	Long: `Mark a host as ignored so it will be excluded from future
automatic scans. An ignored host is left out of host listings
unless --show-ignored is used.`,
	Example: `  scanorama hosts ignore 192.168.1.1
  scanorama hosts ignore 10.0.0.1`,
	Args: cobra.ExactArgs(1),
	Run:  runHostsIgnore,
}

// hostsUnignoreCmd represents the hosts unignore command.
var hostsUnignoreCmd = &cobra.Command{
	Use:   "unignore [IP]",
	Short: "Remove ignore flag from a host",
	Long: `Remove the ignore flag from a host so it will be included
in future automatic scans again.`,
	Example: `  scanorama hosts unignore 192.168.1.1
  scanorama hosts unignore 10.0.0.1`,
	Args: cobra.ExactArgs(1),
	Run:  runHostsUnignore,
}

func init() {
	rootCmd.AddCommand(hostsCmd)
	hostsCmd.AddCommand(hostsJoinCmd, hostsSeparateCmd)
	hostsCmd.AddCommand(hostsIgnoreCmd)
	hostsCmd.AddCommand(hostsUnignoreCmd)

	hostsCmd.Flags().BoolVar(&hostsPlatforms, "platforms", false, "Show possible platforms from stored observations")

	hostsCmd.Flags().BoolVar(&hostsPendingMAC, "pending-mac", false,
		"Show hosts with pending MAC conflicts, including ignored hosts")
	hostsCmd.Flags().BoolVar(&hostsMDNS, "mdns", false, "Show stored mDNS services and hardware identity")
	hostsCmd.MarkFlagsMutuallyExclusive("platforms", "mdns")
	hostsCmd.Flags().StringVar(&hostsStatus, "status", "", "Filter by host status")
	hostsCmd.Flags().StringVar(&hostsOSFamily, "os", "", "Filter by platform name or OS family: "+hostOSChoices())
	hostsCmd.Flags().StringVar(&hostsLastSeen, "last-seen", "", "Filter by last seen time (e.g., 1h, 24h, 7d)")
	hostsCmd.Flags().BoolVar(&hostsShowIgnored, "show-ignored", false, "Include ignored hosts in results")

	// Add detailed flag descriptions
	hostsCmd.Flags().Lookup("status").Usage = "Show only hosts with this status: " +
		strings.Join(db.HostStatuses, ", ") + " (gone = was up and stopped answering discovery)"
	hostsCmd.Flags().Lookup("last-seen").Usage = "Show hosts seen within time period (1h, 6h, 24h, 7d, 30d)"
	hostsCmd.Flags().Lookup("show-ignored").Usage = "Include hosts marked as ignored in the results"
}

func runHosts(cmd *cobra.Command, _ []string) {
	filters, err := buildHostsFilters()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	runHostsCommand(cmd, "list hosts", func(client *APIClient, out io.Writer) error {
		filters.Platforms = hostsPlatforms
		filters.MDNS = hostsMDNS
		return hostsList(client, out, filters, time.Now())
	})
}

func runHostsIgnore(cmd *cobra.Command, args []string) {
	runHostsCommand(cmd, "ignore host", func(client *APIClient, out io.Writer) error {
		return hostsSetIgnored(client, out, args[0], true)
	})
}

func runHostsUnignore(cmd *cobra.Command, args []string) {
	runHostsCommand(cmd, "unignore host", func(client *APIClient, out io.Writer) error {
		return hostsSetIgnored(client, out, args[0], false)
	})
}

// runHostsCommand runs fn against the API and exits non-zero on failure.
func runHostsCommand(cmd *cobra.Command, operation string, fn func(*APIClient, io.Writer) error) {
	client := mustCreateAPIClient()
	if err := fn(client, cmd.OutOrStdout()); err != nil {
		reportCommandError(cmd.ErrOrStderr(), operation, err)
		os.Exit(1)
	}
}

// HostFilters holds filter criteria for host queries.
type HostFilters struct {
	Platforms   bool
	Status      string
	OSFamily    string
	LastSeenDur time.Duration
	ShowIgnored bool
	PendingMAC  bool
	MDNS        bool
}

// hostRecord is the part of a host the hosts commands read from the API.
type hostRecord struct {
	Addresses             []hostAddress `json:"addresses"`
	UnrecognizedMDNSTypes []string      `json:"unrecognized_mdns_types"`

	PlatformHints   []devicetype.PlatformHint `json:"platform_hints"`
	MDNSServices    []db.MDNSService          `json:"mdns_services"`
	DeviceType      string                    `json:"device_type"`
	Identity        identity.HostIdentity     `json:"identity"`
	ID              string                    `json:"id"`
	IP              string                    `json:"ip_address"`
	Status          string                    `json:"status"`
	OSApplicability string                    `json:"os_applicability"`
	KubernetesRole  string                    `json:"kubernetes_role"`
	LastSeen        *time.Time                `json:"last_seen"`
	IsIgnored       bool                      `json:"ignore_scanning"`
	IPVacated       bool                      `json:"ip_vacated"` // another host holds the address now
	OpenPorts       int                       `json:"open_ports"`
	DiscoveryMethod string                    `json:"discovery_method"`

	PendingMACConflicts int `json:"pending_mac_conflicts"`
}

func hostOSChoices() string {
	return strings.ToLower(strings.Join(append(osfamily.Families(), osFamilyUnknown), ", "))
}

// buildHostsFilters validates the list flags and turns them into filters.
func buildHostsFilters() (HostFilters, error) {
	filters := HostFilters{
		Status: hostsStatus, OSFamily: hostsOSFamily, ShowIgnored: hostsShowIgnored, PendingMAC: hostsPendingMAC,
	}

	if hostsStatus != "" && !slices.Contains(db.HostStatuses, hostsStatus) {
		return filters, fmt.Errorf("invalid status '%s'. Valid statuses: %s",
			hostsStatus, strings.Join(db.HostStatuses, ", "))
	}
	if hostsOSFamily != "" && !strings.EqualFold(hostsOSFamily, osFamilyUnknown) {
		family, known := osfamily.Known(hostsOSFamily)
		if known {
			filters.OSFamily = strings.ToLower(family)
		} else {
			filters.OSFamily = identity.FirmwareName(identity.Target{Label: hostsOSFamily})
			if filters.OSFamily == "" {
				return filters, fmt.Errorf("invalid OS family or firmware name %q", hostsOSFamily)
			}
		}
	}
	if hostsLastSeen != "" {
		dur, err := parseDuration(hostsLastSeen)
		if err != nil {
			return filters, fmt.Errorf("invalid last-seen format '%s': %w (valid formats: 1h, 6h, 24h, 7d, 30d)",
				hostsLastSeen, err)
		}
		filters.LastSeenDur = dur
	}
	return filters, nil
}

func hostsList(client *APIClient, out io.Writer, filters HostFilters, now time.Time) error {
	hosts, err := fetchHosts(client, filters)
	if err != nil {
		return err
	}
	filtered := filterHosts(hosts, filters, now)
	if filters.Platforms {
		displayPlatforms(out, filtered)
	} else if filters.MDNS {
		displayHostMDNS(out, filtered)
	} else {
		displayHosts(out, filtered, now)
	}
	return nil
}

// fetchHosts returns every host matching the status and OS filters, most recently
// seen first, following the API's pagination. The other filters are applied
// by filterHosts.
func fetchHosts(client *APIClient, filters HostFilters) ([]hostRecord, error) {
	hosts := make([]hostRecord, 0)
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("page_size", strconv.Itoa(hostsPageSize))
		// A unique, unchanging sort key: last_seen moves while a discovery
		// runs, which would repeat or skip hosts across pages.
		query.Set("sort_by", "ip_address")
		if filters.PendingMAC {
			query.Set("pending_mac", "true")
		}
		if filters.Status != "" {
			query.Set("status", filters.Status)
		}

		if filters.OSFamily != "" {
			query.Set("os", filters.OSFamily)
		}
		resp, err := client.Get(hostsEndpoint + "?" + query.Encode())
		if err != nil {
			return nil, err
		}
		items, totalPages, err := decodePage[hostRecord](resp)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, items...)
		if page >= totalPages || len(items) == 0 {
			sortHostsByLastSeen(hosts)
			return hosts, nil
		}
	}
}

// sortHostsByLastSeen orders hosts most recently seen first, then by address.
func sortHostsByLastSeen(hosts []hostRecord) {
	sort.SliceStable(hosts, func(i, j int) bool {
		a, b := hosts[i].LastSeen, hosts[j].LastSeen
		switch {
		case a != nil && b != nil && !a.Equal(*b):
			return a.After(*b)
		case (a == nil) != (b == nil):
			return a != nil
		default:
			return hosts[i].IP < hosts[j].IP
		}
	})
}

// filterHosts applies the inventory OS group, last-seen and ignored filters.
func filterHosts(hosts []hostRecord, filters HostFilters, now time.Time) []hostRecord {
	kept := make([]hostRecord, 0, len(hosts))
	for i := range hosts {
		host := hosts[i]
		group := ""
		if name := host.Identity.OS.InventoryGroup(); name != nil {
			group = *name
		}
		if group == "" && host.OSApplicability == identity.OSGeneral {
			group = osFamilyUnknown
		}
		if filters.OSFamily != "" && !strings.EqualFold(group, filters.OSFamily) {
			continue
		}
		if !filters.ShowIgnored && !filters.PendingMAC && host.IsIgnored {
			continue
		}
		if filters.LastSeenDur > 0 && (host.LastSeen == nil || host.LastSeen.Before(now.Add(-filters.LastSeenDur))) {
			continue
		}
		kept = append(kept, host)
	}
	return kept
}

func displayHosts(out io.Writer, hosts []hostRecord, now time.Time) {
	if len(hosts) == 0 {
		outln(out, "No hosts found matching the specified criteria")
		return
	}

	outf(out, "Found %d host(s):\n\n", len(hosts))
	outf(out, "%-15s %-8s %-14s %-12s %-8s %-8s %-8s %s\n",
		"IP Address", "Status", "Role", "Last Seen", "Method", "Ports", "Ignored", "Host ID")
	outln(out, strings.Repeat("-", hostsSeparatorLength))

	statusCounts := map[string]int{}
	ignoredCount := 0
	for i := range hosts {
		host := &hosts[i]
		lastSeen := neverText
		if host.LastSeen != nil {
			lastSeen = formatDuration(now.Sub(*host.LastSeen))
		}
		ignored := ""
		if host.IsIgnored {
			ignored = "YES"
			ignoredCount++
		}
		statusCounts[host.Status]++
		outf(out, "%-15s %-8s %-14s %-12s %-8s %-8d %-8s %s\n",
			host.addressList(), host.Status, printable(host.DeviceType), lastSeen, host.DiscoveryMethod,
			host.OpenPorts, ignored, host.ID)
		for _, a := range host.Addresses {
			if a.ID != host.ID {
				outf(out, "  %s  %s  %s\n", a.IP, a.Status, a.ID)
			}
		}
		displayPendingMAC(out, host)
		displayIdentity(out, host)
	}

	outf(out, "\nSummary: %d up, %d down", statusCounts[hostStatusUp], statusCounts[hostStatusDown])
	for _, status := range []string{hostStatusGone, hostStatusUnknown} {
		if statusCounts[status] > 0 {
			outf(out, ", %d %s", statusCounts[status], status)
		}
	}
	if ignoredCount > 0 {
		outf(out, ", %d ignored", ignoredCount)
	}
	outln(out)
}

// hostsSetIgnored marks the host with the given IP as ignored or not.
func hostsSetIgnored(client *APIClient, out io.Writer, ip string, ignored bool) error {
	addr := net.ParseIP(ip).To4()
	if addr == nil {
		return fmt.Errorf("invalid IP address '%s': expected an IPv4 address such as 192.168.1.1", ip)
	}
	ip = addr.String()
	host, err := findHostByIP(client, ip)
	if err != nil {
		return err
	}
	endpoint := hostsEndpoint + "/" + url.PathEscape(host.ID)
	if _, err := client.Put(endpoint, map[string]bool{"active": !ignored}); err != nil {
		return err
	}

	if ignored {
		outf(out, "Host %s has been marked as ignored\n", ip)
		outln(out, "It will be excluded from future automatic scans")
	} else {
		outf(out, "Host %s is no longer ignored\n", ip)
		outln(out, "It will be included in future automatic scans")
	}
	return nil
}

// findHostByIP returns the host whose address is exactly ip. The network
// filter matches addresses inside a CIDR, and a bare address is a /32.
func findHostByIP(client *APIClient, ip string) (*hostRecord, error) {
	query := url.Values{}
	query.Set("network", ip)

	resp, err := client.Get(hostsEndpoint + "?" + query.Encode())
	if err != nil {
		return nil, err
	}
	items, _, err := decodePage[hostRecord](resp)
	if err != nil {
		return nil, err
	}
	for i := range items {
		for _, a := range items[i].Addresses {
			if a.IP == ip {
				return &hostRecord{ID: a.ID, IP: a.IP, Status: a.Status}, nil
			}
		}
		if items[i].IP == ip {
			return &items[i], nil
		}
	}
	return nil, fmt.Errorf("host %s not found", ip)
}

func parseDuration(duration string) (time.Duration, error) {
	// Handle common duration formats
	duration = strings.ToLower(strings.TrimSpace(duration))

	// Parse using Go's standard duration parsing first
	if dur, err := time.ParseDuration(duration); err == nil {
		return dur, nil
	}

	// Handle day notation (e.g., "7d", "30d")
	if strings.HasSuffix(duration, "d") {
		daysStr := strings.TrimSuffix(duration, "d")
		days, err := strconv.Atoi(daysStr)
		if err != nil {
			return 0, fmt.Errorf("invalid day format: %s", duration)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}

	return 0, fmt.Errorf("invalid duration format: %s", duration)
}

func validateIP(ip string) error {
	// Simple IP validation - in real implementation you'd use net.ParseIP
	parts := strings.Split(ip, ".")
	if len(parts) != ipAddressParts {
		return fmt.Errorf("invalid IP format")
	}

	for _, part := range parts {
		num, err := strconv.Atoi(part)
		if err != nil || num < 0 || num > 255 {
			return fmt.Errorf("invalid IP octet: %s", part)
		}
	}

	return nil
}

func formatDuration(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%.0fm", d.Minutes())
	} else if d < 24*time.Hour {
		return fmt.Sprintf("%.1fh", d.Hours())
	}
	days := int(d.Hours() / hoursPerDay)
	return fmt.Sprintf("%dd", days)
}

func displayPendingMAC(out io.Writer, host *hostRecord) {
	if host.PendingMACConflicts > 0 {
		outf(out, "  Pending MAC conflicts: %d\n", host.PendingMACConflicts)
	}
}

func displayHostMDNS(out io.Writer, hosts []hostRecord) {
	count := 0
	for i := range hosts {
		host := &hosts[i]
		if len(host.MDNSServices) == 0 && len(host.UnrecognizedMDNSTypes) == 0 {
			continue
		}
		count++
		outf(out, "%s  %s  role=%s\n", host.addressList(), host.Status, printable(host.DeviceType))
		displayPendingMAC(out, host)
		displayAnswer(out, "Hardware", &host.Identity.Hardware, "")
		for _, s := range host.MDNSServices {
			outf(out, "  %s:%d  %s\n", printable(s.Type), s.Port, printable(s.Model))
		}
		for _, name := range host.UnrecognizedMDNSTypes {
			outf(out, "  Unrecognized: %s\n", printable(name))
		}
	}
	outf(out, "%d hosts with stored mDNS services.\n", count)
}

func displayPlatforms(out io.Writer, hosts []hostRecord) {
	count := 0
	for i := range hosts {
		h := &hosts[i]
		if len(h.PlatformHints) == 0 {
			continue
		}
		count++
		outf(out, "%s  %s\n", h.IP, h.Status)
		displayPendingMAC(out, h)
		for _, hint := range h.PlatformHints {
			label := hint.Name
			if hint.Role != "" {
				label += " (" + hint.Role + ")"
			}
			if hint.SharedAddress {
				label += " [VIP or shared MAC]"
			}
			outf(out, "  Possible %s  %s\n", label, strings.Join(hint.Evidence, ", "))
		}
	}
	outf(out, "%d addresses with platform hints.\n", count)
}
