// Package services provides business logic services for Scanorama.
// This file implements network management functionality including
// config-based network seeding, exclusion management, and integration
// with the discovery engine.
package services

import (
	"context"
	"database/sql"
	"fmt"
	"net"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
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
	database *db.DB
}

// NewNetworkService creates a new network service.
func NewNetworkService(database *db.DB) *NetworkService {
	return &NetworkService{
		database: database,
	}
}

// NetworkWithExclusions represents a network with its exclusions.
type NetworkWithExclusions struct {
	Network    *db.Network
	Exclusions []*db.NetworkExclusion
}

// GetNetworkByID retrieves a network by ID with its exclusions.
func (s *NetworkService) GetNetworkByID(ctx context.Context, id uuid.UUID) (*NetworkWithExclusions, error) {
	// Get network
	query := `
		SELECT
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			host_count, active_host_count, created_at, updated_at, created_by
		FROM networks
		WHERE id = $1`

	network := &db.Network{}
	err := s.database.GetContext(ctx, network, query, id)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, apierrors.ErrNotFoundWithID("network", id.String())
		}
		return nil, fmt.Errorf("failed to get network %s: %w", id, err)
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
	var query string
	var args []interface{}

	if networkID == nil {
		// Global exclusions
		query = `
			SELECT
				id, network_id, excluded_cidr::text, reason, enabled,
				created_at, updated_at, created_by
			FROM network_exclusions
			WHERE network_id IS NULL AND enabled = true
			ORDER BY excluded_cidr`
		args = []interface{}{}
	} else {
		// Network-specific exclusions
		query = `
			SELECT
				id, network_id, excluded_cidr::text, reason, enabled,
				created_at, updated_at, created_by
			FROM network_exclusions
			WHERE network_id = $1 AND enabled = true
			ORDER BY excluded_cidr`
		args = []interface{}{*networkID}
	}

	var exclusions []*db.NetworkExclusion
	err := s.database.SelectContext(ctx, &exclusions, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query exclusions: %w", err)
	}

	return exclusions, nil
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

	query := `
		INSERT INTO network_exclusions (
			network_id,
			excluded_cidr,
			reason,
			enabled
		) VALUES (
			$1, $2, $3, true
		)
		RETURNING
			id, network_id, excluded_cidr::text, reason, enabled,
			created_at, updated_at, created_by`

	exclusion := &db.NetworkExclusion{}
	err = s.database.QueryRowContext(ctx, query, networkID, normalizedCIDR, reason).Scan(
		&exclusion.ID,
		&exclusion.NetworkID,
		&exclusion.ExcludedCIDR,
		&exclusion.Reason,
		&exclusion.Enabled,
		&exclusion.CreatedAt,
		&exclusion.UpdatedAt,
		&exclusion.CreatedBy,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to insert exclusion: %w", err)
	}

	return exclusion, nil
}

// RemoveExclusion removes an exclusion rule.
func (s *NetworkService) RemoveExclusion(ctx context.Context, exclusionID uuid.UUID) error {
	query := `
		DELETE FROM network_exclusions
		WHERE id = $1`

	result, err := s.database.ExecContext(ctx, query, exclusionID)
	if err != nil {
		return fmt.Errorf("failed to delete exclusion: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return fmt.Errorf("exclusion not found")
	}

	return nil
}

// GetNetworkStats returns statistics about networks and exclusions.
func (s *NetworkService) GetNetworkStats(ctx context.Context) (map[string]interface{}, error) {
	statsQuery := `
		SELECT
			COUNT(*) as total_networks,
			COUNT(*) FILTER (WHERE is_active = true) as active_networks,
			COUNT(*) FILTER (WHERE scan_enabled = true) as scan_enabled_networks
		FROM networks`

	var stats struct {
		TotalNetworks       int `db:"total_networks"`
		ActiveNetworks      int `db:"active_networks"`
		ScanEnabledNetworks int `db:"scan_enabled_networks"`
	}

	err := s.database.GetContext(ctx, &stats, statsQuery)
	if err != nil {
		return nil, fmt.Errorf("failed to get network stats: %w", err)
	}

	var totalHosts int
	err = s.database.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts`).Scan(&totalHosts)
	if err != nil {
		return nil, fmt.Errorf("failed to get total host count: %w", err)
	}

	var activeHosts int
	err = s.database.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts WHERE status = 'up'`).Scan(&activeHosts)
	if err != nil {
		return nil, fmt.Errorf("failed to get active host count: %w", err)
	}

	// Get exclusion stats
	exclusionQuery := `
		SELECT
			COUNT(*) as total_exclusions,
			COUNT(*) FILTER (WHERE network_id IS NULL) as global_exclusions,
			COUNT(*) FILTER (WHERE network_id IS NOT NULL) as network_exclusions
		FROM network_exclusions
		WHERE enabled = true`

	var exclusionStats struct {
		TotalExclusions   int `db:"total_exclusions"`
		GlobalExclusions  int `db:"global_exclusions"`
		NetworkExclusions int `db:"network_exclusions"`
	}

	err = s.database.GetContext(ctx, &exclusionStats, exclusionQuery)
	if err != nil {
		return nil, fmt.Errorf("failed to get exclusion stats: %w", err)
	}

	return map[string]interface{}{
		"networks": map[string]interface{}{
			statsKeyTotal:  stats.TotalNetworks,
			"active":       stats.ActiveNetworks,
			"scan_enabled": stats.ScanEnabledNetworks,
		},
		"hosts": map[string]interface{}{
			statsKeyTotal: totalHosts,
			"active":      activeHosts,
		},
		"exclusions": map[string]interface{}{
			statsKeyTotal: exclusionStats.TotalExclusions,
			"global":      exclusionStats.GlobalExclusions,
			"network":     exclusionStats.NetworkExclusions,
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

	query := `
		INSERT INTO networks (
			name,
			cidr,
			description,
			discovery_method,
			is_active,
			scan_enabled
		) VALUES (
			$1, $2, $3, $4, $5, $6
		)
		RETURNING
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			host_count, active_host_count, created_at, updated_at, created_by`

	network := &db.Network{}
	err = s.database.QueryRowContext(ctx, query, name, cidr, description, method, isActive, scanEnabled).Scan(
		&network.ID,
		&network.Name,
		&network.CIDR,
		&network.Description,
		&network.DiscoveryMethod,
		&network.IsActive,
		&network.ScanEnabled,
		&network.LastDiscovery,
		&network.LastScan,
		&network.HostCount,
		&network.ActiveHostCount,
		&network.CreatedAt,
		&network.UpdatedAt,
		&network.CreatedBy,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to insert network: %w", err)
	}

	// Backfill host counts from any pre-existing hosts that fall inside
	// the newly registered CIDR. The update_network_host_counts trigger
	// only fires on hosts INSERT/UPDATE/DELETE, so without this step
	// host_count stays at zero until something touches the hosts table.
	const backfillQuery = `
		UPDATE networks
		SET
			host_count = (
				SELECT COUNT(*) FROM hosts WHERE ip_address <<= $1
			),
			active_host_count = (
				SELECT COUNT(*) FROM hosts
				WHERE ip_address <<= $1 AND status = 'up'
			),
			updated_at = NOW()
		WHERE id = $2
		RETURNING host_count, active_host_count, updated_at`
	if err := s.database.QueryRowContext(
		ctx, backfillQuery, cidr, network.ID,
	).Scan(&network.HostCount, &network.ActiveHostCount, &network.UpdatedAt); err != nil {
		return nil, fmt.Errorf("failed to backfill host counts: %w", err)
	}

	return network, nil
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

	// Always recount hosts for the network's CIDR in the same statement. The
	// update_network_host_counts trigger only fires on hosts changes, so a
	// CIDR edit would otherwise keep the old range's counts.
	query := `
		UPDATE networks
		SET
			name = $2,
			cidr = $3,
			description = $4,
			discovery_method = $5,
			is_active = $6,
			scan_enabled = $7,
			host_count = (
				SELECT COUNT(*) FROM hosts WHERE ip_address <<= $3::cidr
			),
			active_host_count = (
				SELECT COUNT(*) FROM hosts
				WHERE ip_address <<= $3::cidr AND status = 'up'
			),
			updated_at = NOW()
		WHERE id = $1
		RETURNING
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			host_count, active_host_count, created_at, updated_at, created_by`

	network := &db.Network{}
	err := s.database.QueryRowContext(ctx, query, id, name, cidr, description, method, active, scanEnabled).Scan(
		&network.ID,
		&network.Name,
		&network.CIDR,
		&network.Description,
		&network.DiscoveryMethod,
		&network.IsActive,
		&network.ScanEnabled,
		&network.LastDiscovery,
		&network.LastScan,
		&network.HostCount,
		&network.ActiveHostCount,
		&network.CreatedAt,
		&network.UpdatedAt,
		&network.CreatedBy,
	)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, apierrors.ErrNotFoundWithID("network", id.String())
		}
		if pqErr := pq.As(err); pqErr != nil && pqErr.Code == pqerror.UniqueViolation {
			return nil, apierrors.ErrConflictWithReason("network", "name or cidr already in use")
		}
		return nil, fmt.Errorf("failed to update network: %w", err)
	}

	return network, nil
}

// DeleteNetwork deletes a network and all its exclusions.
func (s *NetworkService) DeleteNetwork(ctx context.Context, id uuid.UUID) error {
	query := `
		DELETE FROM networks
		WHERE id = $1`

	result, err := s.database.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to delete network: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return apierrors.ErrNotFoundWithID("network", id.String())
	}

	return nil
}

// ListNetworks returns all networks with optional filtering.
func (s *NetworkService) ListNetworks(ctx context.Context, activeOnly bool) ([]*db.Network, error) {
	query := `
		SELECT
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			host_count, active_host_count, created_at, updated_at, created_by
		FROM networks`

	if activeOnly {
		query += ` WHERE is_active = true`
	}

	query += ` ORDER BY name`

	var networks []*db.Network
	err := s.database.SelectContext(ctx, &networks, query)
	if err != nil {
		return nil, fmt.Errorf("failed to list networks: %w", err)
	}

	return networks, nil
}

// SearchNetworks returns networks whose name or CIDR matches the given query.
func (s *NetworkService) SearchNetworks(ctx context.Context, query string, limit int) ([]*db.Network, error) {
	q := `
		SELECT
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			host_count, active_host_count, created_at, updated_at, created_by
		FROM networks
		WHERE name ILIKE $1 OR cidr::text ILIKE $1
		ORDER BY name
		LIMIT $2`

	pattern := "%" + query + "%"
	var networks []*db.Network
	if err := s.database.SelectContext(ctx, &networks, q, pattern, limit); err != nil {
		return nil, fmt.Errorf("search networks: %w", err)
	}
	if networks == nil {
		networks = []*db.Network{}
	}
	return networks, nil
}
