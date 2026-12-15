// Package cli provides command-line interface commands for the Scanorama network scanner.
// This file contains shell completion helper functions for the networks subcommands.
package cli

import (
	"fmt"
	"net"
	"strings"

	"github.com/spf13/cobra"
)

// completeNetworkNames offers network names from the API for shell
// completion. Completion must never print or fail, so any error (no API key,
// server down) yields no suggestions.
func completeNetworkNames(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	const maxSuggestions = 20

	client, err := NewAPIClient()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return networkNameCompletions(client, toComplete, maxSuggestions), cobra.ShellCompDirectiveNoFileComp
}

// networkNameCompletions returns up to limit network names starting with
// prefix, case-insensitively.
func networkNameCompletions(client *APIClient, prefix string, limit int) []string {
	networks, err := fetchNetworks(client, true, prefix)
	if err != nil {
		return nil
	}
	var names []string
	for i := range networks {
		if len(names) == limit {
			break
		}
		if strings.HasPrefix(strings.ToLower(networks[i].Name), strings.ToLower(prefix)) {
			names = append(names, networks[i].Name)
		}
	}
	return names
}

func completeDiscoveryMethods(cmd *cobra.Command, args []string, toComplete string) (
	[]string, cobra.ShellCompDirective) {
	methods := networkDiscoveryMethods
	var matches []string

	for _, method := range methods {
		if strings.HasPrefix(method, toComplete) {
			matches = append(matches, method)
		}
	}

	return matches, cobra.ShellCompDirectiveNoFileComp
}

// validateAndNormalizeCIDR validates a CIDR string or IP address and normalizes it to CIDR format.
func validateAndNormalizeCIDR(cidr string) (string, error) {
	// Try parsing as CIDR first
	// Keep the network address only: the column rejects host bits (10.0.0.9/24).
	if _, ipnet, err := net.ParseCIDR(cidr); err == nil {
		return ipnet.String(), nil
	}

	// Try as single IP
	if ip := net.ParseIP(cidr); ip != nil {
		if strings.Contains(cidr, ":") {
			return cidr + "/128", nil // IPv6
		}
		return cidr + "/32", nil // IPv4
	}

	return "", fmt.Errorf("invalid CIDR or IP address")
}
