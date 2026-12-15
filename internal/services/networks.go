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
)

const (
	discoveryMethodPing = "ping"
	discoveryMethodTCP  = "tcp"
	discoveryMethodARP  = "arp"
	discoveryMethodICMP = "icmp"

	statsKeyTotal = "total"
)

// NetworkService manages network configuration and exclusions.
type NetworkService struct {
	repo *db.NetworkRepository
}

// NewNetworkService creates a new network service.
func NewNetworkService(database *db.DB) *NetworkService {
	return &NetworkService{
		repo: db.NewNetworkRepository(database),
	}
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

// GetNetworkStats returns statistics about networks and exclusions.
func (s *NetworkService) GetNetworkStats(ctx context.Context) (map[string]interface{}, error) {
	stats, err := s.repo.Stats(ctx)
	if err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"networks": map[string]interface{}{
			statsKeyTotal:  stats.TotalNetworks,
			"active":       stats.ActiveNetworks,
			"scan_enabled": stats.ScanEnabledNetworks,
		},
		"hosts": map[string]interface{}{
			statsKeyTotal: stats.TotalHosts,
			"active":      stats.ActiveHosts,
		},
		"exclusions": map[string]interface{}{
			statsKeyTotal: stats.TotalExclusions,
			"global":      stats.GlobalExclusions,
			"network":     stats.NetworkExclusions,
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

// CreateNetwork creates a new network.
func (s *NetworkService) CreateNetwork(
	ctx context.Context,
	name, cidr, description, method string,
	isActive, scanEnabled bool,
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

	// Validate method
	validMethods := map[string]bool{
		discoveryMethodPing: true,
		discoveryMethodTCP:  true,
		discoveryMethodARP:  true,
		discoveryMethodICMP: true,
	}
	if !validMethods[method] {
		return nil, fmt.Errorf("invalid discovery method: %s", method)
	}

	return s.repo.InsertNetwork(ctx, name, cidr, description, method, isActive, scanEnabled)
}

// UpdateNetwork updates an existing network.
func (s *NetworkService) UpdateNetwork(
	ctx context.Context,
	id uuid.UUID,
	name, cidr, description, method string,
	active, scanEnabled bool,
) (*db.Network, error) {
	// Validate CIDR
	if _, _, err := net.ParseCIDR(cidr); err != nil {
		return nil, fmt.Errorf("invalid CIDR %s: %w", cidr, err)
	}

	// Validate method
	validMethods := map[string]bool{
		discoveryMethodPing: true,
		discoveryMethodTCP:  true,
		discoveryMethodARP:  true,
		discoveryMethodICMP: true,
	}
	if !validMethods[method] {
		return nil, fmt.Errorf("invalid discovery method: %s", method)
	}

	return s.repo.UpdateNetwork(ctx, id, name, cidr, description, method, active, scanEnabled)
}

// DeleteNetwork deletes a network and all its exclusions.
func (s *NetworkService) DeleteNetwork(ctx context.Context, id uuid.UUID) error {
	return s.repo.DeleteNetwork(ctx, id)
}

// ListNetworks returns all networks with optional filtering.
func (s *NetworkService) ListNetworks(ctx context.Context, activeOnly bool) ([]*db.Network, error) {
	return s.repo.ListNetworks(ctx, activeOnly)
}

// SearchNetworks returns networks whose name or CIDR matches the given query.
func (s *NetworkService) SearchNetworks(ctx context.Context, query string, limit int) ([]*db.Network, error) {
	return s.repo.SearchNetworks(ctx, query, limit)
}
