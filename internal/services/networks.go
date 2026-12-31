// Package services provides business logic services for Scanorama.
// This file implements network management functionality including
// config-based network seeding, exclusion management, and integration
// with the discovery engine.
package services

import (
	"context"
	"fmt"
	"net"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
)

// NetworkService manages network configuration and exclusions.
type NetworkService struct {
	repo      *db.NetworkRepository
	scheduler ScheduleReloader
}

// NewNetworkService creates a new network service.
func NewNetworkService(database *db.DB) *NetworkService {
	return &NetworkService{
		repo: db.NewNetworkRepository(database),
	}
}

// WithScheduler wires the running scheduler to pick up schedule changes after a network is deleted.
func (s *NetworkService) WithScheduler(scheduler ScheduleReloader) {
	s.scheduler = scheduler
}

// NetworkWithExclusions represents a network with its exclusions.
type NetworkWithExclusions struct {
	Network    *db.Network
	Exclusions []*db.NetworkExclusion
}

// GetNetworkByID retrieves a network by ID with its exclusions.
func (s *NetworkService) GetNetworkByID(ctx context.Context, id uuid.UUID) (*NetworkWithExclusions, error) {
	network, err := s.repo.GetNetwork(ctx, id)
	if err != nil {
		return nil, err
	}

	// Get exclusions
	exclusions, err := s.getNetworkExclusions(ctx, &id)
	if err != nil {
		return nil, fmt.Errorf("failed to get exclusions for network %s: %w", id, err)
	}

	return &NetworkWithExclusions{
		Network:    network,
		Exclusions: exclusions,
	}, nil
}

// GetGlobalExclusions returns all global exclusions.
func (s *NetworkService) GetGlobalExclusions(ctx context.Context) ([]*db.NetworkExclusion, error) {
	return s.getNetworkExclusions(ctx, nil) // nil = global exclusions
}

// GetNetworkExclusions returns all exclusions for a specific network.
func (s *NetworkService) GetNetworkExclusions(
	ctx context.Context, networkID uuid.UUID,
) ([]*db.NetworkExclusion, error) {
	return s.getNetworkExclusions(ctx, &networkID)
}

// getNetworkExclusions retrieves exclusions for a network (or global if networkID is nil).
func (s *NetworkService) getNetworkExclusions(
	ctx context.Context,
	networkID *uuid.UUID,
) ([]*db.NetworkExclusion, error) {
	return s.repo.ListExclusions(ctx, networkID)
}

// ApplicableExclusions returns the exclusions a port scan applies to targets.
func (s *NetworkService) ApplicableExclusions(ctx context.Context, targets []string) (db.ExclusionList, error) {
	return s.repo.ApplicableExclusions(ctx, targets)
}

// ApplicableUserExclusions returns the user rules that apply to targets.
func (s *NetworkService) ApplicableUserExclusions(ctx context.Context, targets []string) (db.ExclusionList, error) {
	return s.repo.ApplicableUserExclusions(ctx, targets)
}

// AddExclusion adds a new exclusion rule.
func (s *NetworkService) AddExclusion(
	ctx context.Context,
	networkID *uuid.UUID,
	cidr, reason string,
) (*db.NetworkExclusion, error) {
	normalizedCIDR, err := s.normalizeCIDR(cidr)
	if err != nil {
		return nil, fmt.Errorf("invalid CIDR or IP address: %s: %w", cidr, err)
	}

	return s.repo.InsertExclusion(ctx, networkID, normalizedCIDR, reason)
}

// RemoveExclusion removes an exclusion rule.
func (s *NetworkService) RemoveExclusion(ctx context.Context, exclusionID uuid.UUID) error {
	return s.repo.DeleteExclusion(ctx, exclusionID)
}

// NetworkStatsSummary counts networks, the hosts in them, and exclusions.
type NetworkStatsSummary struct {
	Networks   NetworkCounts   `json:"networks"`
	Hosts      NetworkHosts    `json:"hosts"`
	Exclusions ExclusionCounts `json:"exclusions"`
}

// NetworkCounts counts registered networks.
type NetworkCounts struct {
	Total       int `json:"total"`
	Active      int `json:"active"`
	ScanEnabled int `json:"scan_enabled"`
}

// NetworkHosts counts the hosts across all networks.
type NetworkHosts struct {
	Total  int `json:"total"`
	Active int `json:"active"`
}

// ExclusionCounts counts exclusion rules: global ones and those of a network.
type ExclusionCounts struct {
	Total   int `json:"total"`
	Global  int `json:"global"`
	Network int `json:"network"`
}

// GetNetworkStats returns statistics about networks and exclusions.
func (s *NetworkService) GetNetworkStats(ctx context.Context) (*NetworkStatsSummary, error) {
	stats, err := s.repo.Stats(ctx)
	if err != nil {
		return nil, err
	}

	return &NetworkStatsSummary{
		Networks: NetworkCounts{
			Total:       stats.TotalNetworks,
			Active:      stats.ActiveNetworks,
			ScanEnabled: stats.ScanEnabledNetworks,
		},
		Hosts: NetworkHosts{Total: stats.TotalHosts, Active: stats.ActiveHosts},
		Exclusions: ExclusionCounts{
			Total:   stats.TotalExclusions,
			Global:  stats.GlobalExclusions,
			Network: stats.NetworkExclusions,
		},
	}, nil
}

// normalizeCIDR converts IP addresses to CIDR notation and validates CIDR ranges.
func (s *NetworkService) normalizeCIDR(cidr string) (string, error) {
	// Try to parse as CIDR first
	if _, _, err := net.ParseCIDR(cidr); err == nil {
		return cidr, nil
	}

	// Try to parse as single IP
	if ip := net.ParseIP(cidr); ip != nil {
		// Convert single IP to /32 CIDR
		if ip.To4() != nil {
			return cidr + "/32", nil
		}
		return cidr + "/128", nil // IPv6
	}

	return "", fmt.Errorf("invalid CIDR or IP address: %s", cidr)
}

// CreateNetwork creates a new network. gatewayIP is the router whose ARP
// table supplies MAC addresses for its hosts, or empty for none.
func (s *NetworkService) CreateNetwork(
	ctx context.Context,
	name, cidr, description, method string,
	isActive, scanEnabled bool,
	gatewayIP string,
) (*db.Network, error) {
	return createNetwork(ctx, s.repo, name, cidr, description, method, isActive, scanEnabled, gatewayIP)
}

// networkInserter is satisfied by *db.NetworkRepository and *db.NetworkTx.
type networkInserter interface {
	InsertNetwork(
		ctx context.Context,
		name, cidr, description, method string,
		isActive, scanEnabled bool,
		gatewayIP string,
	) (*db.Network, error)
}

// createNetwork validates a new network and stores it with repo.
func createNetwork(
	ctx context.Context,
	repo networkInserter,
	name, cidr, description, method string,
	isActive, scanEnabled bool,
	gatewayIP string,
) (*db.Network, error) {
	// Validate CIDR
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, fmt.Errorf("invalid CIDR %s: %w", cidr, err)
	}
	ones, bits := ipNet.Mask.Size()
	if ones == bits {
		return nil, fmt.Errorf("a /%d address is a single host, not a network — use a broader prefix", ones)
	}

	canonical, ok := db.NormalizeDiscoveryMethod(method)
	if !ok {
		return nil, fmt.Errorf("invalid discovery method: %s", method)
	}

	if err := validateGatewayIP(gatewayIP); err != nil {
		return nil, err
	}

	// Store the network address: the cidr column rejects host bits (10.0.1.7/24).
	return repo.InsertNetwork(ctx, name, ipNet.String(), description, canonical, isActive, scanEnabled, gatewayIP)
}

// UpdateNetwork updates an existing network. gatewayIP replaces its gateway
// when not nil, an empty value clearing it; nil keeps the stored one.
func (s *NetworkService) UpdateNetwork(
	ctx context.Context,
	id uuid.UUID,
	name, cidr, description, method string,
	active, scanEnabled bool,
	gatewayIP *string,
) (*db.Network, error) {
	// Validate CIDR
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, fmt.Errorf("invalid CIDR %s: %w", cidr, err)
	}
	if ones, bits := ipNet.Mask.Size(); ones == bits {
		return nil, fmt.Errorf("a /%d address is a single host, not a network — use a broader prefix", ones)
	}

	canonical, ok := db.NormalizeDiscoveryMethod(method)
	if !ok {
		return nil, fmt.Errorf("invalid discovery method: %s", method)
	}

	if gatewayIP != nil {
		if err := validateGatewayIP(*gatewayIP); err != nil {
			return nil, err
		}
	}

	return s.repo.UpdateNetwork(ctx, id, name, cidr, description, canonical, active, scanEnabled, gatewayIP)
}

// validateGatewayIP accepts an IP address or an empty value, meaning no gateway.
func validateGatewayIP(gatewayIP string) error {
	if gatewayIP != "" && net.ParseIP(gatewayIP) == nil {
		return fmt.Errorf("invalid gateway IP %q", gatewayIP)
	}
	return nil
}

// DeleteNetwork deletes a network and its exclusions and disables its schedules.
func (s *NetworkService) DeleteNetwork(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.DeleteNetwork(ctx, id); err != nil {
		return err
	}
	if s.scheduler != nil {
		reloadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), schedulerReloadTimeout)
		defer cancel()
		if err := s.scheduler.Reload(reloadCtx); err != nil {
			logging.Error("Failed to reload the scheduler after deleting a network", "network_id", id, "error", err)
		}
	}
	return nil
}

// ListNetworks returns the networks that match filters, in the order they ask for.
func (s *NetworkService) ListNetworks(ctx context.Context, filters db.NetworkFilters) ([]*db.Network, error) {
	return s.repo.ListNetworks(ctx, filters)
}

// SearchNetworks returns networks whose name or CIDR matches the given query.
func (s *NetworkService) SearchNetworks(ctx context.Context, query string, limit int) ([]*db.Network, error) {
	return s.repo.SearchNetworks(ctx, query, limit)
}
