// Package cli provides command-line interface commands for the Scanorama network scanner.
// This package implements the Cobra-based CLI structure with commands for scanning,
// discovery, host management, scheduling, and daemon operations.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/enrichment/dnssd"
)

const (
	// Discovery operation constants.
	defaultDiscoveryTimeout = 30 // seconds for discovery timeout

	// Dynamic timeout calculation constants - realistic values for network discovery
	minTimeoutSeconds      = 10   // minimum timeout: 10 seconds
	maxTimeoutSeconds      = 1800 // maximum timeout: 30 minutes
	baseTimeoutPerHost     = 0.5  // base seconds per host
	batchTimeoutSeconds    = 15   // base timeout for any network
	timeoutConcurrency     = 50   // default concurrency for timeout calculation
	batchOverheadThreshold = 100  // threshold above which to add batch overhead
	defaultNetworkSize     = 254  // default network size estimate for /24 network
	maxBatchBufferSeconds  = 3600 // maximum batch buffer: 1 hour

	discoveryEndpoint = "/discovery"
	// discoveryPollInterval is how often a running job's status is read.
	discoveryPollInterval = 2 * time.Second
	// minDiscoveryWait covers the server's own five-minute limit on a
	// discovery run plus time spent queued.
	minDiscoveryWait = 6 * time.Minute
	// maxDiscoveryPrefix is the largest network the server discovers (/16).
	maxDiscoveryPrefix = 16
	ipv4Bits           = 32
)

var (
	discoverAllNetworks    bool
	discoverConfiguredNets bool
	discoverNetworkName    string
	discoverMethod         string
	discoverTimeout        int
	discoverAdd            bool
	discoverAddName        string
	discoverLocal          bool
	discoverMDNS           bool
	discoverDryRun         bool
)

// discoverCmd represents the discover command.
var discoverCmd = &cobra.Command{
	Use:   "discover [network]",
	Short: "Perform network discovery",
	Long: `Discover active hosts using various methods like ping sweeps, ARP discovery, or TCP probes.

Discovery can be performed on:
- Specific CIDR networks (e.g., 192.168.1.0/24)
- Configured networks (--configured-networks or --network)
- Auto-discovered local networks (--all-networks)

The server skips every address covered by a global exclusion or by an
exclusion of a registered network that overlaps the target (see
"scanorama networks exclusions").

Discovery runs on the Scanorama server; this command starts the job, waits
for it and prints what it found. A configured network is discovered with its
own discovery method.

With --local the sweep runs on this machine instead, with its nmap, and the
report is sent to the server, which stores it as a remote discovery. Use it
on a machine in a network segment the server cannot reach: on its own
segment nmap also reports the MAC address and vendor of each host, when it
has raw sockets (run the command with sudo). That machine needs only this
executable, nmap, the server's URL (SCANORAMA_SERVER_URL) and an API key.
The server's exclusions still apply: they are read first and nmap skips
them. A configured network is swept with its own method unless --method is
given; the dns method only runs on the server.

With --local --mdns, browse catalog services on one directly connected IPv4
network. Multicast questions reach the whole link. Excluded replies are
filtered out. The server saves observations for existing hosts without
changing host status. Use --dry-run to preview without uploading. Both
modes require the server for exclusions and network names.`,
	Example: `  scanorama discover 192.168.1.0/24
  scanorama discover --configured-networks
  scanorama discover --network corp-lan
  scanorama discover 192.168.1.0/24 --add --name "corp-lan"
  scanorama discover --all-networks --method arp
  sudo -E scanorama discover --local 10.0.5.0/24 --method arp
  sudo -E scanorama discover --local --all-networks
  scanorama discover --local --mdns --network home
  scanorama discover --local --mdns 10.0.5.0/24 --dry-run`,
	Args: func(cmd *cobra.Command, args []string) error {
		// Count exclusive flags
		flagCount := 0
		if discoverAllNetworks {
			flagCount++
		}
		if discoverConfiguredNets {
			flagCount++
		}
		if discoverNetworkName != "" {
			flagCount++
		}

		// Validate --add flag usage
		if discoverAdd {
			if flagCount > 0 {
				return fmt.Errorf("--add can only be used with specific CIDR networks, " +
					"not with --all-networks, --configured-networks, or --network")
			}
			// --add requires exactly one CIDR argument
			return cobra.ExactArgs(1)(cmd, args)
		}

		// If any network flag is specified, no positional args needed
		if flagCount > 0 {
			if flagCount > 1 {
				return fmt.Errorf("only one of --all-networks, --configured-networks, or --network can be specified")
			}
			return cobra.MaximumNArgs(0)(cmd, args)
		}

		// Otherwise, exactly one network argument is required
		return cobra.ExactArgs(1)(cmd, args)
	},
	Run: runDiscovery,
}

func init() {
	rootCmd.AddCommand(discoverCmd)

	// Define flags
	discoverCmd.Flags().BoolVar(&discoverAllNetworks, "all-networks", false, "Discover all local network interfaces")
	discoverCmd.Flags().BoolVar(&discoverConfiguredNets, "configured-networks", false,
		"Discover all configured networks")
	discoverCmd.Flags().StringVar(&discoverNetworkName, "network", "", "Discover specific configured network by name")
	discoverCmd.Flags().StringVar(&discoverMethod, "method", "ping", "Discovery method: ping, tcp, arp, icmp or dns")
	discoverCmd.Flags().IntVar(&discoverTimeout, "timeout", defaultDiscoveryTimeout, "Discovery timeout in seconds")
	discoverCmd.Flags().BoolVar(&discoverAdd, "add", false, "Add the discovered network to configured networks")
	discoverCmd.Flags().StringVar(&discoverAddName, "name", "",
		"Name for the network when using --add (defaults to CIDR if not specified)")
	discoverCmd.Flags().BoolVar(&discoverLocal, "local", false,
		"Run discovery here and upload the nmap report or local mDNS observations")

	discoverCmd.Flags().BoolVar(&discoverMDNS, "mdns", false,
		"Browse and save mDNS services (requires --local and one CIDR or --network)")
	discoverCmd.Flags().BoolVar(&discoverDryRun, "dry-run", false,
		"Preview local mDNS observations without uploading them (requires --local --mdns)")
	// Add flag descriptions
	discoverCmd.Flags().Lookup("all-networks").Usage = "Discover the networks of this machine's interfaces " +
		"(the machine running the command, not the server)"
	discoverCmd.Flags().Lookup("configured-networks").Usage = "Discover all active configured networks"
	discoverCmd.Flags().Lookup("network").Usage = "Discover specific configured network by name"
	discoverCmd.Flags().Lookup("method").Usage = discoveryMethodUsage
	discoverCmd.Flags().Lookup("timeout").Usage = "Base seconds to wait for a job, scaled up with the size " +
		"of the network; the job keeps running on the server after that. Not used with --local"
	discoverCmd.Flags().Lookup("add").Usage = "Add the discovered network to configured networks after discovery"
	discoverCmd.Flags().Lookup("name").Usage = "Name for the network when using --add (defaults to CIDR)"

	// Add shell completion for network names
	if err := discoverCmd.RegisterFlagCompletionFunc("network", completeNetworkNames); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to register completion for network flag: %v\n", err)
	}
	if err := discoverCmd.RegisterFlagCompletionFunc("method", completeDiscoveryMethods); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to register completion for method flag: %v\n", err)
	}
}

// calculateDiscoveryTimeout calculates realistic timeout based on network size and user timeout.
// It uses the user's specified timeout as a foundation and adds intelligent scaling based on
// the estimated number of hosts in the target network.
//
// Parameters:
//   - network: CIDR notation network (e.g., "192.168.1.0/24")
//   - baseTimeoutSeconds: User-specified timeout in seconds (must be >= 0)
//
// Returns:
//   - time.Duration representing the calculated timeout
//
// Examples:
//   - Single host (/32): baseTimeout + ~0.5s = ~30s for baseTimeout=30
//   - Small network (/28): baseTimeout + ~8s = ~38s for baseTimeout=30
//   - Standard /24: baseTimeout + ~127s = ~157s for baseTimeout=30
//   - Large network (/16): capped at 30 minutes
func calculateDiscoveryTimeout(network string, baseTimeoutSeconds int) time.Duration {
	// Validate input parameters
	if baseTimeoutSeconds < 0 {
		baseTimeoutSeconds = 0 // Treat negative values as zero
	}

	// Estimate target count from CIDR
	targetCount := estimateNetworkTargets(network)

	// Calculate timeout: user base timeout + scaled time per host batch
	// Formula: baseTimeout + (targetCount * baseTimeoutPerHost) + buffer for concurrency
	// Use user's baseTimeout as the foundation, then add per-host scaling
	scalingTime := int(float64(targetCount) * baseTimeoutPerHost)

	// Prevent integer overflow by capping scaling time
	const maxScalingTime = 1000000 // ~11.5 days max scaling
	if scalingTime > maxScalingTime {
		scalingTime = maxScalingTime
	}

	timeoutSeconds := baseTimeoutSeconds + scalingTime

	// Add buffer for network latency and processing overhead
	if targetCount > batchOverheadThreshold {
		batchBuffer := (targetCount / timeoutConcurrency) * 2 // 2 seconds per batch of hosts
		// Cap batch buffer to prevent excessive timeouts
		if batchBuffer > maxBatchBufferSeconds { // Max 1 hour batch buffer
			batchBuffer = maxBatchBufferSeconds
		}
		timeoutSeconds += batchBuffer
	}

	// Apply reasonable minimum bound
	if timeoutSeconds < minTimeoutSeconds {
		timeoutSeconds = minTimeoutSeconds
	}

	// Only apply maximum timeout ceiling if user hasn't explicitly set a higher timeout
	// This allows users to override the 30-minute ceiling with --timeout flag
	if timeoutSeconds > maxTimeoutSeconds && baseTimeoutSeconds <= maxTimeoutSeconds {
		timeoutSeconds = maxTimeoutSeconds
	}

	return time.Duration(timeoutSeconds) * time.Second
}

// estimateNetworkTargets estimates the number of hosts in a network for timeout calculation.
// It parses CIDR notation and calculates the theoretical host count, applying safety caps
// to prevent excessive timeout calculations for very large networks.
//
// Parameters:
//   - network: CIDR notation string (e.g., "192.168.1.0/24", "10.0.0.0/8")
//
// Returns:
//   - int: Estimated number of targetable hosts (excludes network/broadcast addresses)
//
// Examples:
//   - "192.168.1.1/32" -> 1 host
//   - "192.168.1.0/24" -> 254 hosts
//   - "10.0.0.0/8" -> 65534 hosts (capped at /16 equivalent)
//   - "invalid" -> 254 hosts (default fallback)
func estimateNetworkTargets(network string) int {
	// Validate input - empty strings should use default
	if network == "" {
		return defaultNetworkSize
	}

	_, ipNet, err := net.ParseCIDR(network)
	if err != nil {
		// If we can't parse the CIDR (invalid format, malformed network, etc.),
		// assume a reasonable default equivalent to /24 network for timeout calculation
		return defaultNetworkSize
	}

	ones, bits := ipNet.Mask.Size()

	// Sanity check: ensure we have valid mask data
	if ones < 0 || bits <= 0 || ones > bits {
		return defaultNetworkSize
	}

	hostBits := bits - ones

	// Safety cap: For very large networks (>/16), limit to /16 equivalent
	// This prevents timeout calculations from becoming unreasonably long
	// while still scaling appropriately for realistic network sizes
	const maxHostBits = 16 // Equivalent to /16 network (65534 hosts)
	if hostBits > maxHostBits {
		hostBits = maxHostBits
	}

	// Calculate target count: 2^hostBits - 2 (subtract network and broadcast addresses)
	// Use bit shifting for efficient power-of-2 calculation
	targetCount := 1 << hostBits
	if bits == ipv4Bits && hostBits > 1 {
		targetCount -= 2
	}

	return targetCount
}

// discoverLocalNetworks discovers local network interfaces for --all-networks option.
func discoverLocalNetworks() ([]string, error) {
	var networks []string

	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("failed to get network interfaces: %w", err)
	}

	for _, iface := range interfaces {
		// Skip loopback and down interfaces
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
				if ipnet.IP.To4() != nil {
					// IPv4 address
					networks = append(networks, ipnet.String())
				}
			}
		}
	}

	return networks, nil
}

func runDiscovery(cmd *cobra.Command, args []string) {
	method, err := normalizeDiscoveryMethod(discoverMethod)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	opts := &discoverOptions{
		AllNetworks: discoverAllNetworks, Configured: discoverConfiguredNets, NetworkName: discoverNetworkName,
		Method: method, MethodSet: cmd.Flags().Changed("method"),
		TimeoutSeconds: discoverTimeout, Add: discoverAdd, AddName: discoverAddName, DryRun: discoverDryRun,
	}
	if len(args) > 0 {
		opts.CIDR = args[0]
	}
	if discoverLocal {
		opts.Local = newLocalSweep(cmd.Context())
	}

	if discoverMDNS {
		opts.Browse = dnssd.Browse
	}
	client := mustCreateAPIClient()
	if err := discoverRun(client, cmd.OutOrStdout(), cmd.ErrOrStderr(), opts, discoveryPollInterval); err != nil {
		reportCommandError(cmd.ErrOrStderr(), "run discovery", err)
		os.Exit(1)
	}
}

// discoverOptions is what the discover flags ask for.
type discoverOptions struct {
	CIDR        string
	AllNetworks bool
	Configured  bool
	NetworkName string
	Method      string
	// MethodSet is true when --method was given rather than defaulted.
	MethodSet      bool
	TimeoutSeconds int
	Add            bool
	AddName        string
	// Local, when set, sweeps with this machine's nmap instead of the
	// server's and sends the server the report.
	Local  *localSweep
	Browse browseFunc
	DryRun bool
}

// discoveryTarget is one network to discover. A registered network is
// discovered through its own endpoint, with its own method.
type discoveryTarget struct {
	CIDR      string
	Name      string
	NetworkID string
	// Method is a registered network's own discovery method.
	Method string
	// Disabled is set for a registered network that has discovery disabled.
	Disabled bool
}

// registeredTarget is the discovery target of a registered network.
func registeredTarget(network *apiNetwork) discoveryTarget {
	return discoveryTarget{
		CIDR: network.CIDR, Name: network.Name, NetworkID: network.ID, Method: network.DiscoveryMethod,
		Disabled: !network.IsActive,
	}
}

// apiDiscoveryJob is the part of a discovery job the command reads.
type apiDiscoveryJob struct {
	ID            string  `json:"id"`
	Status        string  `json:"status"`
	Progress      float64 `json:"progress"`
	HostsFound    int     `json:"hosts_found"`
	HostsReported *int    `json:"hosts_reported,omitempty"`
	HostsSkipped  *int    `json:"hosts_skipped,omitempty"`
	LastError     string  `json:"last_error"`
}

// discoverRun starts a discovery job on the server for each target network,
// waits for it and prints what it found to out. With opts.Local each network
// is swept from this machine instead and the server stores the report. One
// failing network does not stop the others: its error goes to errOut, and
// the returned error reports how many failed.
func discoverRun(client *APIClient, out, errOut io.Writer, opts *discoverOptions, poll time.Duration) error {
	if opts.DryRun && (opts.Browse == nil || opts.Local == nil) {
		return fmt.Errorf("--dry-run requires --local --mdns")
	}
	if opts.Browse != nil {
		return discoverMDNSLocal(client, out, opts)
	}
	// Refuse before --add registers a network for a sweep that cannot run.
	if opts.Local != nil {
		if opts.Method == db.DiscoveryMethodDNS {
			return fmt.Errorf("the dns method only runs on the server: use ping, tcp, arp or icmp with --local")
		}
		client = client.forLocalProbe("network lookup, exclusions and report storage")
	}
	targets, err := discoveryTargets(client, out, opts)
	if err != nil {
		return err
	}
	discover := func(target *discoveryTarget) error { return discoverOne(client, out, target, opts, poll) }
	if opts.Local != nil {
		discover = func(target *discoveryTarget) error { return discoverOneLocal(client, out, target, opts) }
	}

	failed := 0
	for i, target := range targets {
		if len(targets) > 1 {
			outf(out, "\n=== Discovering Network %d/%d: %s ===\n", i+1, len(targets), target.CIDR)
		}
		err := discover(&target)
		if errors.Is(err, errDiscoveryInterrupted) {
			return fmt.Errorf("interrupted during the sweep of %s; nothing of it was sent", target.CIDR)
		}
		if err != nil {
			failed++
			outf(errOut, "Error: discovery of %s failed: %v\n", target.CIDR, err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("discovery failed for %d of %d network(s)", failed, len(targets))
	}

	outln(out, "\nDiscovery complete!")
	outln(out, "Use 'scanorama hosts' to view all discovered hosts")
	if opts.Local != nil {
		// The server may not reach what was found from here.
		outln(out, "Use 'scanorama scan --local --targets <network>' to scan a network from this machine")
		return nil
	}
	outln(out, "Use 'scanorama scan --live-hosts' to scan discovered hosts")
	return nil
}

// discoveryTargets resolves the flags to the networks to discover.
func discoveryTargets(client *APIClient, out io.Writer, opts *discoverOptions) ([]discoveryTarget, error) {
	switch {
	case opts.AllNetworks:
		return localDiscoveryTargets(out)

	case opts.Configured:
		networks, err := fetchNetworks(client, false, "")
		if err != nil {
			return nil, err
		}
		if len(networks) == 0 {
			return nil, fmt.Errorf("no active configured networks; add one with 'scanorama networks add'")
		}
		targets := make([]discoveryTarget, len(networks))
		for i := range networks {
			targets[i] = registeredTarget(&networks[i])
		}
		return targets, nil

	case opts.NetworkName != "":
		network, err := findNetworkByName(client, opts.NetworkName)
		if err != nil {
			return nil, err
		}
		return []discoveryTarget{registeredTarget(network)}, nil

	case opts.CIDR == "":
		return nil, fmt.Errorf("a network is required: give a CIDR, --network, --configured-networks or --all-networks")

	case opts.Add:
		network, err := addDiscoveredNetwork(client, out, opts)
		if err != nil {
			return nil, err
		}
		return []discoveryTarget{registeredTarget(network)}, nil

	default:
		cidr, err := discoveryCIDR(opts.CIDR)
		if err != nil {
			return nil, err
		}
		return []discoveryTarget{{CIDR: cidr}}, nil
	}
}

// localDiscoveryTargets returns the networks of this machine's interfaces.
func localDiscoveryTargets(out io.Writer) ([]discoveryTarget, error) {
	outln(out, "Auto-discovering the local networks of this machine...")
	local, err := discoverLocalNetworks()
	if err != nil {
		return nil, fmt.Errorf("failed to discover local networks: %w", err)
	}
	if len(local) == 0 {
		return nil, fmt.Errorf("no local networks found")
	}
	// An interface address is a host inside its network: discover the
	// network, once.
	targets := make([]discoveryTarget, 0, len(local))
	seen := make(map[string]bool, len(local))
	for _, address := range local {
		cidr, err := discoveryCIDR(address)
		if err != nil || seen[cidr] {
			continue
		}
		seen[cidr] = true
		targets = append(targets, discoveryTarget{CIDR: cidr})
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("no local networks small enough to discover (the limit is /%d)", maxDiscoveryPrefix)
	}
	return targets, nil
}

// discoveryCIDR normalizes an address or CIDR and checks the discovery size limit.
func discoveryCIDR(target string) (string, error) {
	if err := nmapexec.RejectZoneID(target); err != nil {
		return "", err
	}
	if addr, err := netip.ParseAddr(target); err == nil && addr.Zone() == "" {
		addr = addr.Unmap()
		target = netip.PrefixFrom(addr, addr.BitLen()).String()
	}
	_, ipnet, err := net.ParseCIDR(target)
	if err != nil {
		return "", fmt.Errorf("invalid network '%s': expected a CIDR such as 192.168.1.0/24", target)
	}
	if err := discovery.ValidateNetworkSize(*ipnet); err != nil {
		return "", err
	}
	return ipnet.String(), nil
}

// addDiscoveredNetwork registers the CIDR as a network, or returns the
// network that already has that name or CIDR.
func addDiscoveredNetwork(client *APIClient, out io.Writer, opts *discoverOptions) (*apiNetwork, error) {
	cidr, err := discoveryCIDR(opts.CIDR)
	if err != nil {
		return nil, err
	}
	name := opts.AddName
	if name == "" {
		name = cidr
	}

	resp, err := client.Post(networksEndpoint, map[string]interface{}{
		payloadKeyName: name, "cidr": cidr, "discovery_method": opts.Method, "is_active": true,
	})
	if err == nil {
		var network apiNetwork
		if err := decodeBody(resp, &network); err != nil {
			return nil, err
		}
		outf(out, "Added network '%s' (%s)\n", network.Name, network.CIDR)
		return &network, nil
	}
	if !isAPIStatus(err, StatusConflict) {
		return nil, err
	}

	networks, listErr := fetchNetworks(client, true, "")
	if listErr != nil {
		return nil, listErr
	}
	// Reuse the network only if it is the same network. A different network
	// that merely has the name must not be discovered in its place.
	for i := range networks {
		if networks[i].CIDR == cidr {
			note := " and uses its own discovery method"
			if opts.Local != nil && opts.MethodSet {
				note = "" // a sweep from this machine uses --method when given
			}
			outf(out, "Network '%s' (%s) is already configured%s\n", networks[i].Name, networks[i].CIDR, note)
			return &networks[i], nil
		}
	}
	for i := range networks {
		if networks[i].Name == name {
			return nil, fmt.Errorf("the name '%s' is taken by network %s; choose another with --name",
				name, networks[i].CIDR)
		}
	}
	return nil, err
}

// discoverOne runs discovery of one target and prints the outcome.
func discoverOne(
	client *APIClient, out io.Writer, target *discoveryTarget, opts *discoverOptions, poll time.Duration,
) error {
	// The server gives nmap up to five minutes and may queue the job behind
	// scans, so a shorter wait would give up on jobs that go on to succeed.
	timeout := calculateDiscoveryTimeout(target.CIDR, opts.TimeoutSeconds)
	if timeout < minDiscoveryWait {
		timeout = minDiscoveryWait
	}
	job, err := startDiscovery(client, out, target, opts)
	if err != nil {
		return err
	}
	outf(out, "Discovery job started (ID: %s); waiting up to %v...\n", job.ID, timeout)

	done, err := waitForDiscovery(client, job.ID, scanWait{interval: poll, timeout: timeout})
	if err != nil {
		return err
	}
	outf(out, "Discovery of %s completed: %d host(s) found\n", target.CIDR, done.HostsFound)
	showDiscoveryChanges(client, out, job.ID)
	return nil
}

// startDiscovery creates and starts the job. A registered network is
// discovered with its own method; a bare CIDR with opts.Method.
func startDiscovery(
	client *APIClient, out io.Writer, target *discoveryTarget, opts *discoverOptions,
) (*apiDiscoveryJob, error) {
	var job apiDiscoveryJob
	if target.NetworkID != "" {
		if opts.MethodSet && !opts.Add {
			outf(out, "Note: --method is ignored for the configured network '%s'; it uses its own method\n",
				target.Name)
		}
		outf(out, "Discovering hosts on %s (%s)...\n", target.Name, target.CIDR)
		resp, err := client.Post(networksEndpoint+"/"+url.PathEscape(target.NetworkID)+"/discover", nil)
		if err != nil {
			return nil, err
		}
		if err := decodeBody(resp, &job); err != nil {
			return nil, err
		}
		return &job, nil
	}

	outf(out, "Discovering hosts on %s using %s method...\n", target.CIDR, opts.Method)
	resp, err := client.Post(discoveryEndpoint, map[string]interface{}{
		"networks": []string{target.CIDR}, payloadKeyMethod: opts.Method,
	})
	if err != nil {
		return nil, err
	}
	if err := decodeBody(resp, &job); err != nil {
		return nil, err
	}
	if _, err := client.Post(discoveryEndpoint+"/"+url.PathEscape(job.ID)+"/start", nil); err != nil {
		return nil, fmt.Errorf("discovery job %s was created but could not be started: %w", job.ID, err)
	}
	return &job, nil
}

// waitForDiscovery polls the job until it completes, fails or the wait ends.
func waitForDiscovery(client *APIClient, jobID string, wait scanWait) (*apiDiscoveryJob, error) {
	deadline := time.Now().Add(wait.timeout)
	for {
		resp, err := client.Get(discoveryEndpoint + "/" + url.PathEscape(jobID))
		if err != nil {
			return nil, err
		}
		var job apiDiscoveryJob
		if err := decodeBody(resp, &job); err != nil {
			return nil, err
		}
		switch job.Status {
		case scanStatusCompleted:
			return &job, nil
		case scanStatusFailed:
			// The API does not report why a job failed.
			if job.LastError != "" {
				return nil, fmt.Errorf("job %s failed: %s", jobID, job.LastError)
			}
			return nil, fmt.Errorf("job %s failed; the server log has the reason", jobID)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("job %s is still %s after %v; it keeps running on the server", jobID, job.Status,
				wait.timeout)
		}
		time.Sleep(wait.interval)
	}
}

// showDiscoveryChanges prints what the run changed. The summary is extra, so
// a failure to read it is not an error.
func showDiscoveryChanges(client *APIClient, out io.Writer, jobID string) {
	resp, err := client.Get(discoveryEndpoint + "/" + url.PathEscape(jobID) + "/diff")
	if err != nil {
		return
	}
	var diff struct {
		NewHosts []struct {
			IP string `json:"ip_address"`
		} `json:"new_hosts"`
		GoneHosts    []json.RawMessage `json:"gone_hosts"`
		ChangedHosts []json.RawMessage `json:"changed_hosts"`
	}
	if err := decodeBody(resp, &diff); err != nil {
		return
	}
	outf(out, "  %d new, %d gone, %d changed\n", len(diff.NewHosts), len(diff.GoneHosts), len(diff.ChangedHosts))
	for _, host := range diff.NewHosts {
		outf(out, "  new: %s\n", host.IP)
	}
}
