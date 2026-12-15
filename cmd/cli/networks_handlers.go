// Package cli provides command-line interface commands for the Scanorama network scanner.
// This file contains the command run functions for the networks subcommands.
// Every command talks to the API server; none opens the database.
package cli

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/db"
)

// The API's enable and disable actions, which are also its path segments.
const (
	networkActionEnable  = "enable"
	networkActionDisable = "disable"
)

// networkDiscoveryMethods are the discovery methods the API accepts, shared
// by networks, discovery jobs and schedules.
var networkDiscoveryMethods = db.DiscoveryMethods

// discoveryMethodUsage describes the --method values for help text.
const discoveryMethodUsage = "Discovery method: ping (ICMP echo), tcp (TCP SYN ping), arp (ARP scan), " +
	"icmp (same probe as ping) or dns (reverse-DNS sweep); tcp_connect is accepted for tcp"

// normalizeDiscoveryMethod checks method against the shared discovery method
// names and returns its canonical spelling (tcp_connect becomes tcp).
func normalizeDiscoveryMethod(method string) (string, error) {
	canonical, ok := db.NormalizeDiscoveryMethod(method)
	if !ok {
		return "", fmt.Errorf("invalid discovery method '%s'. Valid methods: %s",
			method, strings.Join(networkDiscoveryMethods, ", "))
	}
	return canonical, nil
}

// runNetworksCommand runs fn with an API client and the command's output,
// and exits non-zero with a user-facing message when it fails.
func runNetworksCommand(cmd *cobra.Command, operation string, fn func(*APIClient, io.Writer) error) {
	client := mustCreateAPIClient()
	if err := fn(client, cmd.OutOrStdout()); err != nil {
		reportCommandError(cmd.ErrOrStderr(), operation, err)
		os.Exit(1)
	}
}

// reportCommandError prints err for the user. An error the command produced
// itself (an unknown name, a mapped conflict) is already a full sentence and
// is printed as is; an API error goes through the shared status-code hints.
func reportCommandError(errOut io.Writer, operation string, err error) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		handleAPIError(err, operation)
		return
	}
	outf(errOut, "Error: %v\n", err)
}

func runNetworksList(cmd *cobra.Command, _ []string) {
	runNetworksCommand(cmd, "list networks", func(client *APIClient, out io.Writer) error {
		return networksList(client, out, networksShowInactive)
	})
}

func networksList(client *APIClient, out io.Writer, showInactive bool) error {
	networks, err := fetchNetworks(client, showInactive, "")
	if err != nil {
		return err
	}
	displayNetworks(out, networks)
	return nil
}

// networkAddOptions are the inputs of `networks add`.
type networkAddOptions struct {
	Name        string
	CIDR        string
	Method      string
	Description string
	Active      bool
	ScanEnabled bool
	Verbose     bool
}

func runNetworksAdd(cmd *cobra.Command, _ []string) {
	opts := networkAddOptions{
		Name:        networksName,
		CIDR:        networksCIDR,
		Method:      networksMethod,
		Description: networksDescription,
		Active:      networksActive,
		ScanEnabled: networksScanEnabled,
		Verbose:     verbose,
	}
	if err := validateNetworkAdd(&opts); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	runNetworksCommand(cmd, "add network", func(client *APIClient, out io.Writer) error {
		return networksAdd(client, out, &opts)
	})
}

// validateNetworkAdd checks the CIDR and discovery method before any request
// is made, and normalizes the CIDR to its network address.
func validateNetworkAdd(opts *networkAddOptions) error {
	_, ipnet, err := net.ParseCIDR(opts.CIDR)
	if err != nil {
		return fmt.Errorf("invalid CIDR '%s': %w", opts.CIDR, err)
	}
	if ones, bits := ipnet.Mask.Size(); ones == bits {
		return fmt.Errorf("'%s' is a single host, not a network: use a broader prefix", opts.CIDR)
	}
	opts.CIDR = ipnet.String()

	method, err := normalizeDiscoveryMethod(opts.Method)
	if err != nil {
		return err
	}
	opts.Method = method
	return nil
}

func networksAdd(client *APIClient, out io.Writer, opts *networkAddOptions) error {
	payload := map[string]interface{}{
		payloadKeyName:     opts.Name,
		"cidr":             opts.CIDR,
		"discovery_method": opts.Method,
		"is_active":        opts.Active,
		"scan_enabled":     opts.ScanEnabled,
	}
	if opts.Description != "" {
		payload["description"] = opts.Description
	}

	resp, err := client.Post(networksEndpoint, payload)
	if err != nil {
		if isAPIStatus(err, StatusConflict) {
			return fmt.Errorf("network with name '%s' or CIDR '%s' already exists", opts.Name, opts.CIDR)
		}
		return err
	}
	var created apiNetwork
	if err := decodeBody(resp, &created); err != nil {
		return err
	}

	outf(out, "Network '%s' (%s) added successfully\n", created.Name, created.CIDR)
	if opts.Verbose {
		outf(out, "Network ID: %s\n", created.ID)
		outf(out, "Discovery method: %s\n", created.DiscoveryMethod)
		outf(out, "Active: %t, Scan enabled: %t\n", created.IsActive, created.ScanEnabled)
	}
	return nil
}

func runNetworksRemove(cmd *cobra.Command, args []string) {
	runNetworksCommand(cmd, "remove network", func(client *APIClient, out io.Writer) error {
		return networksRemove(client, out, args[0])
	})
}

func networksRemove(client *APIClient, out io.Writer, name string) error {
	network, err := findNetworkByName(client, name)
	if err != nil {
		return err
	}
	if _, err := client.Delete(networkEndpoint(network.ID)); err != nil {
		return err
	}
	outf(out, "Network '%s' (%s) removed successfully\n", network.Name, network.CIDR)
	return nil
}

func runNetworksShow(cmd *cobra.Command, args []string) {
	runNetworksCommand(cmd, "show network", func(client *APIClient, out io.Writer) error {
		return networksShow(client, out, args[0])
	})
}

func networksShow(client *APIClient, out io.Writer, name string) error {
	network, err := findNetworkByName(client, name)
	if err != nil {
		return err
	}
	displayNetworkDetails(out, network)
	return nil
}

func runNetworksEnable(cmd *cobra.Command, args []string) {
	runNetworksCommand(cmd, "enable network", func(client *APIClient, out io.Writer) error {
		return networksSetEnabled(client, out, args[0], true)
	})
}

func runNetworksDisable(cmd *cobra.Command, args []string) {
	runNetworksCommand(cmd, "disable network", func(client *APIClient, out io.Writer) error {
		return networksSetEnabled(client, out, args[0], false)
	})
}

// networksSetEnabled enables or disables a network for both discovery and
// scanning.
func networksSetEnabled(client *APIClient, out io.Writer, name string, enabled bool) error {
	network, err := findNetworkByName(client, name)
	if err != nil {
		return err
	}
	action := networkActionDisable
	if enabled {
		action = networkActionEnable
	}
	if _, err := client.Post(networkEndpoint(network.ID)+"/"+action, nil); err != nil {
		return err
	}
	outf(out, "Network '%s' %sd successfully\n", name, action)
	return nil
}

func runNetworksRename(cmd *cobra.Command, args []string) {
	runNetworksCommand(cmd, "rename network", func(client *APIClient, out io.Writer) error {
		return networksRename(client, out, args[0], args[1])
	})
}

func networksRename(client *APIClient, out io.Writer, currentName, newName string) error {
	network, err := findNetworkByName(client, currentName)
	if err != nil {
		return err
	}
	payload := map[string]string{"new_name": newName}
	if _, err := client.Put(networkEndpoint(network.ID)+"/rename", payload); err != nil {
		if isAPIStatus(err, StatusConflict) {
			return fmt.Errorf("network with name '%s' already exists", newName)
		}
		return err
	}
	outf(out, "Network '%s' renamed to '%s' successfully\n", currentName, newName)
	outf(out, "Network ID: %s, CIDR: %s\n", network.ID, network.CIDR)
	return nil
}

func runNetworkExclusionsList(cmd *cobra.Command, _ []string) {
	runNetworksCommand(cmd, "list exclusions", func(client *APIClient, out io.Writer) error {
		return networkExclusionsList(client, out, exclusionsNetworkName, exclusionsGlobal)
	})
}

// networkExclusionsList shows the global exclusions, one network's, or, with
// neither selected, the global ones and every network's.
func networkExclusionsList(client *APIClient, out io.Writer, networkName string, globalOnly bool) error {
	var exclusions []apiExclusion
	var err error
	switch {
	case globalOnly:
		exclusions, err = fetchExclusions(client, exclusionsEndpoint)
	case networkName != "":
		var network *apiNetwork
		if network, err = findNetworkByName(client, networkName); err == nil {
			exclusions, err = fetchExclusions(client, networkExclusionsEndpoint(network.ID))
		}
	default:
		exclusions, err = fetchAllExclusions(client)
	}
	if err != nil {
		return err
	}
	displayNetworkExclusions(out, exclusions)
	return nil
}

func fetchAllExclusions(client *APIClient) ([]apiExclusion, error) {
	all, err := fetchExclusions(client, exclusionsEndpoint)
	if err != nil {
		return nil, err
	}
	networks, err := fetchNetworks(client, true, "")
	if err != nil {
		return nil, err
	}
	for i := range networks {
		scoped, err := fetchExclusions(client, networkExclusionsEndpoint(networks[i].ID))
		if err != nil {
			return nil, err
		}
		all = append(all, scoped...)
	}
	return all, nil
}

// exclusionAddOptions are the inputs of `networks exclusions add`.
type exclusionAddOptions struct {
	NetworkName string
	Global      bool
	CIDR        string
	Reason      string
	Verbose     bool
}

func runNetworkExclusionsAdd(cmd *cobra.Command, _ []string) {
	opts := exclusionAddOptions{
		NetworkName: exclusionsNetworkName,
		Global:      exclusionsGlobal,
		CIDR:        exclusionsCIDR,
		Reason:      exclusionsReason,
		Verbose:     verbose,
	}
	if err := validateExclusionAdd(&opts); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	runNetworksCommand(cmd, "add exclusion", func(client *APIClient, out io.Writer) error {
		return networkExclusionsAdd(client, out, &opts)
	})
}

func validateExclusionAdd(opts *exclusionAddOptions) error {
	normalized, err := validateAndNormalizeCIDR(opts.CIDR)
	if err != nil {
		return err
	}
	opts.CIDR = normalized

	if opts.NetworkName != "" && opts.Global {
		return fmt.Errorf("cannot specify both --network and --global flags")
	}
	return nil
}

func networkExclusionsAdd(client *APIClient, out io.Writer, opts *exclusionAddOptions) error {
	endpoint, scope := exclusionsEndpoint, "global"
	if opts.NetworkName != "" {
		network, err := findNetworkByName(client, opts.NetworkName)
		if err != nil {
			return err
		}
		endpoint, scope = networkExclusionsEndpoint(network.ID), fmt.Sprintf("network '%s'", opts.NetworkName)
	}

	payload := map[string]string{"excluded_cidr": opts.CIDR}
	if opts.Reason != "" {
		payload["reason"] = opts.Reason
	}
	resp, err := client.Post(endpoint, payload)
	if err != nil {
		return err
	}
	var created apiExclusion
	if err := decodeBody(resp, &created); err != nil {
		return err
	}

	outf(out, "Exclusion added successfully\n")
	outf(out, "CIDR: %s\n", created.ExcludedCIDR)
	outf(out, "Scope: %s\n", scope)
	if opts.Reason != "" {
		outf(out, "Reason: %s\n", opts.Reason)
	}
	if opts.Verbose {
		outf(out, "Exclusion ID: %s\n", created.ID)
	}
	return nil
}

func runNetworkExclusionsRemove(cmd *cobra.Command, args []string) {
	if _, err := uuid.Parse(args[0]); err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid exclusion ID '%s': %v\n", args[0], err)
		os.Exit(1)
	}
	runNetworksCommand(cmd, "remove exclusion", func(client *APIClient, out io.Writer) error {
		return networkExclusionsRemove(client, out, args[0])
	})
}

func networkExclusionsRemove(client *APIClient, out io.Writer, exclusionID string) error {
	if _, err := client.Delete(exclusionsEndpoint + "/" + url.PathEscape(exclusionID)); err != nil {
		if isAPIStatus(err, StatusNotFound) {
			return fmt.Errorf("exclusion with ID '%s' not found", exclusionID)
		}
		return err
	}
	outf(out, "Exclusion %s removed successfully\n", exclusionID)
	return nil
}

func runNetworksStats(cmd *cobra.Command, _ []string) {
	runNetworksCommand(cmd, "get network statistics", networksStats)
}

func networksStats(client *APIClient, out io.Writer) error {
	resp, err := client.Get(networksEndpoint + "/stats")
	if err != nil {
		return err
	}
	var stats apiNetworkStats
	if err := decodeBody(resp, &stats); err != nil {
		return err
	}
	displayNetworkStats(out, &stats)
	return nil
}

func networkEndpoint(networkID string) string {
	return networksEndpoint + "/" + url.PathEscape(networkID)
}
