// Package cli provides command-line interface commands for the Scanorama network scanner.
// This file holds the networks commands' API calls and output formatting.
package cli

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	networksEndpoint   = "/networks"
	exclusionsEndpoint = "/exclusions"

	// networksPageSize is the largest page the API serves.
	networksPageSize = 100
)

// apiNetwork is a network as the API returns it.
type apiNetwork struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	CIDR            string     `json:"cidr"`
	Description     *string    `json:"description,omitempty"`
	DiscoveryMethod string     `json:"discovery_method"`
	IsActive        bool       `json:"is_active"`
	ScanEnabled     bool       `json:"scan_enabled"`
	LastDiscovery   *time.Time `json:"last_discovery,omitempty"`
	LastScan        *time.Time `json:"last_scan,omitempty"`
	HostCount       int        `json:"host_count"`
	ActiveHostCount int        `json:"active_host_count"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	CreatedBy       *string    `json:"created_by,omitempty"`
}

// apiExclusion is a scan exclusion as the API returns it. NetworkID is nil
// for a global exclusion.
type apiExclusion struct {
	ID           string    `json:"id"`
	NetworkID    *string   `json:"network_id,omitempty"`
	ExcludedCIDR string    `json:"excluded_cidr"`
	Reason       *string   `json:"reason,omitempty"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
}

// apiNetworkStats is the body of GET /networks/stats.
type apiNetworkStats struct {
	Networks struct {
		Total       int `json:"total"`
		Active      int `json:"active"`
		ScanEnabled int `json:"scan_enabled"`
	} `json:"networks"`
	Hosts struct {
		Total  int `json:"total"`
		Active int `json:"active"`
	} `json:"hosts"`
	Exclusions struct {
		Total   int `json:"total"`
		Global  int `json:"global"`
		Network int `json:"network"`
	} `json:"exclusions"`
}

// fetchNetworks returns every network matching the filters, following the
// API's pagination. nameFilter is a case-insensitive substring; empty matches
// all. The API orders networks by name.
func fetchNetworks(client *APIClient, showInactive bool, nameFilter string) ([]apiNetwork, error) {
	networks := make([]apiNetwork, 0)
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("page_size", strconv.Itoa(networksPageSize))
		if showInactive {
			query.Set("show_inactive", "true")
		}
		if nameFilter != "" {
			query.Set("name", nameFilter)
		}

		resp, err := client.Get(networksEndpoint + "?" + query.Encode())
		if err != nil {
			return nil, err
		}
		var body struct {
			Data       []apiNetwork `json:"data"`
			Pagination struct {
				TotalPages int `json:"total_pages"`
			} `json:"pagination"`
		}
		if err := decodeBody(resp, &body); err != nil {
			return nil, err
		}
		networks = append(networks, body.Data...)
		if page >= body.Pagination.TotalPages || len(body.Data) == 0 {
			return networks, nil
		}
	}
}

// findNetworkByName returns the network whose name is exactly name. Inactive
// networks are included: every command that takes a name must be able to
// address them.
func findNetworkByName(client *APIClient, name string) (*apiNetwork, error) {
	candidates, err := fetchNetworks(client, true, name)
	if err != nil {
		return nil, err
	}
	for i := range candidates {
		if candidates[i].Name == name {
			return &candidates[i], nil
		}
	}
	return nil, fmt.Errorf("network '%s' not found", name)
}

// fetchExclusions returns the exclusions at endpoint, which is the global
// list or one network's list.
func fetchExclusions(client *APIClient, endpoint string) ([]apiExclusion, error) {
	resp, err := client.Get(endpoint)
	if err != nil {
		return nil, err
	}
	exclusions := make([]apiExclusion, 0)
	if err := decodeBody(resp, &exclusions); err != nil {
		return nil, err
	}
	return exclusions, nil
}

func networkExclusionsEndpoint(networkID string) string {
	return networksEndpoint + "/" + url.PathEscape(networkID) + exclusionsEndpoint
}

func yesNo(v bool) string {
	if v {
		return yesText
	}
	return "No"
}

func displayNetworks(out io.Writer, networks []apiNetwork) {
	if len(networks) == 0 {
		outln(out, "No networks found")
		return
	}

	outf(out, "Found %d network(s):\n\n", len(networks))
	outf(out, "%-36s %-20s %-18s %-8s %-8s %-8s %-6s %-6s %-30s\n",
		"ID", "Name", "CIDR", "Method", "Active", "Scan", "Hosts", "Up", "Description")
	outln(out, strings.Repeat("-", networksSeparatorLength))

	activeCount, totalHosts, totalActiveHosts := 0, 0, 0
	for i := range networks {
		network := &networks[i]
		description := ""
		if network.Description != nil {
			description = truncateText(*network.Description, maxDescriptionLength)
		}

		outf(out, "%-36s %-20s %-18s %-8s %-8s %-8s %-6d %-6d %-30s\n",
			network.ID,
			network.Name,
			network.CIDR,
			network.DiscoveryMethod,
			yesNo(network.IsActive),
			yesNo(network.ScanEnabled),
			network.HostCount,
			network.ActiveHostCount,
			description)

		if network.IsActive {
			activeCount++
		}
		totalHosts += network.HostCount
		totalActiveHosts += network.ActiveHostCount
	}

	outf(out, "\nSummary: %d total networks, %d active, %d total hosts, %d active hosts\n",
		len(networks), activeCount, totalHosts, totalActiveHosts)
}

// truncateText shortens s to at most limit characters, ending in "...".
func truncateText(s string, limit int) string {
	const ellipsis = "..."
	chars := []rune(s)
	if len(chars) <= limit {
		return s
	}
	return string(chars[:limit-len(ellipsis)]) + ellipsis
}

func displayNetworkDetails(out io.Writer, network *apiNetwork) {
	outf(out, "=== Network Details ===\n\n")
	outf(out, "ID: %s\n", network.ID)
	outf(out, "Name: %s\n", network.Name)
	outf(out, "CIDR: %s\n", network.CIDR)
	if network.Description != nil && *network.Description != "" {
		outf(out, "Description: %s\n", *network.Description)
	}
	outf(out, "Discovery Method: %s\n", network.DiscoveryMethod)
	outf(out, "Active: %t\n", network.IsActive)
	outf(out, "Scan Enabled: %t\n", network.ScanEnabled)

	outf(out, "\n=== Statistics ===\n")
	outf(out, "Total Hosts: %d\n", network.HostCount)
	outf(out, "Active Hosts: %d\n", network.ActiveHostCount)

	outf(out, "\n=== Timestamps ===\n")
	outf(out, "Created: %s\n", network.CreatedAt.Format(time.RFC3339))
	outf(out, "Updated: %s\n", network.UpdatedAt.Format(time.RFC3339))
	outf(out, "Last Discovery: %s\n", formatOptionalTime(network.LastDiscovery))
	outf(out, "Last Scan: %s\n", formatOptionalTime(network.LastScan))
	if network.CreatedBy != nil && *network.CreatedBy != "" {
		outf(out, "Created By: %s\n", *network.CreatedBy)
	}

	displayIPv4Range(out, network.CIDR)
}

func formatOptionalTime(t *time.Time) string {
	if t == nil {
		return neverText
	}
	return t.Format(time.RFC3339)
}

// displayIPv4Range prints the address arithmetic for an IPv4 CIDR. Anything
// else, including a CIDR that does not parse, prints nothing.
func displayIPv4Range(out io.Writer, cidr string) {
	const ipv4Bits = 32
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return
	}
	ones, bits := ipnet.Mask.Size()
	if bits != ipv4Bits {
		return
	}

	totalAddresses := 1 << (ipv4Bits - ones)
	if ones < subnetMaskThreshold {
		totalAddresses -= 2 // Subtract network and broadcast
	}

	outf(out, "\n=== Network Information ===\n")
	outf(out, "Network: %s\n", ipnet.IP.Mask(ipnet.Mask))
	outf(out, "Netmask: %s\n", net.IP(ipnet.Mask))
	outf(out, "Broadcast: %s\n", getBroadcastAddr(*ipnet))
	outf(out, "Total Addresses: %d\n", totalAddresses)
	if ones < subnetMaskThreshold {
		outf(out, "Usable Addresses: %d\n", totalAddresses)
	}
}

func getBroadcastAddr(ipnet net.IPNet) net.IP {
	ip := ipnet.IP.Mask(ipnet.Mask)
	for i := 0; i < len(ip); i++ {
		ip[i] |= ^ipnet.Mask[i]
	}
	return ip
}

func displayNetworkExclusions(out io.Writer, exclusions []apiExclusion) {
	if len(exclusions) == 0 {
		outln(out, "No network exclusions found")
		return
	}

	outf(out, "Found %d exclusion(s):\n\n", len(exclusions))
	outf(out, "%-36s %-18s %-12s %-20s %s\n", "ID", "CIDR", "Scope", "Created", "Reason")
	outln(out, strings.Repeat("-", exclusionsSeparatorLength))

	for i := range exclusions {
		exclusion := &exclusions[i]
		scope := "Global"
		if exclusion.NetworkID != nil {
			scope = "Network"
		}
		reason := ""
		if exclusion.Reason != nil {
			reason = truncateText(*exclusion.Reason, maxDescriptionLength)
		}

		outf(out, "%-36s %-18s %-12s %-20s %s\n",
			exclusion.ID,
			exclusion.ExcludedCIDR,
			scope,
			exclusion.CreatedAt.Format("2006-01-02 15:04"),
			reason)
	}

	globalCount := 0
	for i := range exclusions {
		if exclusions[i].NetworkID == nil {
			globalCount++
		}
	}
	outf(out, "\nSummary: %d global exclusions, %d network-specific exclusions\n",
		globalCount, len(exclusions)-globalCount)
}

func displayNetworkStats(out io.Writer, stats *apiNetworkStats) {
	header := strings.Repeat("=", statsHeaderLength)

	outln(out, "Network Statistics")
	outln(out, header)
	outf(out, "Total Networks:        %d\n", stats.Networks.Total)
	outf(out, "Active Networks:       %d\n", stats.Networks.Active)
	outf(out, "Scan Enabled:          %d\n", stats.Networks.ScanEnabled)
	outf(out, "Inactive Networks:     %d\n", stats.Networks.Total-stats.Networks.Active)
	outln(out)

	outln(out, "Host Statistics")
	outln(out, header)
	outf(out, "Total Hosts:           %d\n", stats.Hosts.Total)
	outf(out, "Active Hosts:          %d\n", stats.Hosts.Active)
	outf(out, "Inactive Hosts:        %d\n", stats.Hosts.Total-stats.Hosts.Active)
	outln(out)

	outln(out, "Exclusion Statistics")
	outln(out, header)
	outf(out, "Total Exclusions:      %d\n", stats.Exclusions.Total)
	outf(out, "Global Exclusions:     %d\n", stats.Exclusions.Global)
	outf(out, "Network Exclusions:    %d\n", stats.Exclusions.Network)
}

// outf and outln write command output. A failed write to the terminal has no
// useful recovery, so the error is dropped here, in one place.
func outf(out io.Writer, format string, args ...interface{}) {
	_, _ = fmt.Fprintf(out, format, args...)
}

func outln(out io.Writer, args ...interface{}) {
	_, _ = fmt.Fprintln(out, args...)
}
