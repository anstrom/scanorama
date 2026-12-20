// Package db provides typed repository for networks and scan exclusions.
package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// NetworkStats counts registered networks, known hosts and enabled exclusions.
type NetworkStats struct {
	TotalNetworks       int
	ActiveNetworks      int
	ScanEnabledNetworks int
	TotalHosts          int
	ActiveHosts         int
	TotalExclusions     int
	GlobalExclusions    int
	NetworkExclusions   int
}

// NetworkRepository stores networks and their scan exclusions.
type NetworkRepository struct {
	db *DB
}

// NewNetworkRepository creates a new NetworkRepository.
func NewNetworkRepository(db *DB) *NetworkRepository {
	return &NetworkRepository{db: db}
}

// GetNetwork returns the network with the given ID, or a not-found error.
func (r *NetworkRepository) GetNetwork(ctx context.Context, id uuid.UUID) (*Network, error) {
	query := `
		SELECT
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			scan_interval_seconds, scan_ports, scan_type,
			host_count, active_host_count, created_at, updated_at, created_by
		FROM networks
		WHERE id = $1`

	network := &Network{}
	err := r.db.GetContext(ctx, network, query, id)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, apierrors.ErrNotFoundWithID("network", id.String())
		}
		return nil, fmt.Errorf("failed to get network %s: %w", id, err)
	}

	return network, nil
}

// ListExclusions returns the enabled exclusions of one network, or the
// enabled global exclusions when networkID is nil, ordered by CIDR.
func (r *NetworkRepository) ListExclusions(
	ctx context.Context,
	networkID *uuid.UUID,
) ([]*NetworkExclusion, error) {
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

	var exclusions []*NetworkExclusion
	err := r.db.SelectContext(ctx, &exclusions, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query exclusions: %w", err)
	}

	if networkID != nil && len(exclusions) == 0 {
		if err := requireRow(ctx, r.db, networkExistsQuery, "network", *networkID); err != nil {
			return nil, err
		}
	}

	return exclusions, nil
}

// ApplicableExclusions returns the enabled exclusions that apply to a scan or
// discovery of targets: every global exclusion, and the exclusions of each
// registered network whose CIDR overlaps an IP or CIDR target. A hostname
// target may resolve into any network, so when there is one every enabled
// exclusion is returned; nmap's --exclude only skips the addresses it matches.
func (r *NetworkRepository) ApplicableExclusions(ctx context.Context, targets []string) (ExclusionList, error) {
	query := `
		SELECT DISTINCT e.excluded_cidr::text
		FROM network_exclusions e
		LEFT JOIN networks n ON n.id = e.network_id
		WHERE e.enabled = true
		  AND ($2 OR e.network_id IS NULL OR n.cidr && ANY($1::cidr[]))`

	cidrs, hasHostname := splitTargets(targets)
	var excluded []string
	if err := r.db.SelectContext(ctx, &excluded, query, pq.Array(cidrs), hasHostname); err != nil {
		return nil, fmt.Errorf("failed to query applicable exclusions: %w", err)
	}
	return ParseExclusionList(excluded), nil
}

// InsertExclusion stores an enabled exclusion for a network, or a global one
// when networkID is nil. cidr must already be normalized.
func (r *NetworkRepository) InsertExclusion(
	ctx context.Context,
	networkID *uuid.UUID,
	cidr, reason string,
) (*NetworkExclusion, error) {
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

	exclusion := &NetworkExclusion{}
	err := r.db.QueryRowContext(ctx, query, networkID, cidr, reason).Scan(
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
		return nil, sanitizeDBError("insert exclusion", err)
	}

	return exclusion, nil
}

// DeleteExclusion removes an exclusion. It returns a not-found error when no
// exclusion has that ID.
func (r *NetworkRepository) DeleteExclusion(ctx context.Context, exclusionID uuid.UUID) error {
	query := `
		DELETE FROM network_exclusions
		WHERE id = $1`

	result, err := r.db.ExecContext(ctx, query, exclusionID)
	if err != nil {
		return fmt.Errorf("failed to delete exclusion: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return apierrors.ErrNotFoundWithID("exclusion", exclusionID.String())
	}

	return nil
}

// Keep the network totals and both CIDR recounts on the same ownership rule.
const currentHostCountsSQL = `SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 'up')
	FROM hosts WHERE retired_at IS NULL`

// Stats returns the network, host and exclusion counts.
func (r *NetworkRepository) Stats(ctx context.Context) (*NetworkStats, error) {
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

	err := r.db.GetContext(ctx, &stats, statsQuery)
	if err != nil {
		return nil, fmt.Errorf("failed to get network stats: %w", err)
	}

	// One statement, so both counts come from the same snapshot and the
	// active count can never exceed the total while hosts are being written.
	var totalHosts, activeHosts int
	err = r.db.QueryRowContext(ctx, currentHostCountsSQL).Scan(&totalHosts, &activeHosts)
	if err != nil {
		return nil, fmt.Errorf("failed to get host counts: %w", err)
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

	err = r.db.GetContext(ctx, &exclusionStats, exclusionQuery)
	if err != nil {
		return nil, fmt.Errorf("failed to get exclusion stats: %w", err)
	}

	return &NetworkStats{
		TotalNetworks:       stats.TotalNetworks,
		ActiveNetworks:      stats.ActiveNetworks,
		ScanEnabledNetworks: stats.ScanEnabledNetworks,
		TotalHosts:          totalHosts,
		ActiveHosts:         activeHosts,
		TotalExclusions:     exclusionStats.TotalExclusions,
		GlobalExclusions:    exclusionStats.GlobalExclusions,
		NetworkExclusions:   exclusionStats.NetworkExclusions,
	}, nil
}

const networkReturningSQL = `
	RETURNING id, name, cidr, description, discovery_method,
		is_active, scan_enabled, last_discovery, last_scan,
		scan_interval_seconds, scan_ports, scan_type,
		host_count, active_host_count, created_at, updated_at, created_by`

// InsertNetwork stores a network and its initial host counts atomically.
func (r *NetworkRepository) InsertNetwork(
	ctx context.Context,
	name, cidr, description, method string,
	isActive, scanEnabled bool,
) (*Network, error) {
	const query = `
		INSERT INTO networks (
			name, cidr, description, discovery_method, is_active, scan_enabled,
			host_count, active_host_count
		)
		SELECT $1, $2::cidr, $3, $4, $5, $6, counts.total, counts.active
		FROM (` + currentHostCountsSQL + ` AND ip_address <<= $2::cidr) AS counts(total, active)` + networkReturningSQL

	return r.writeNetwork(ctx, nil, cidr, query, name, cidr, description, method, isActive, scanEnabled)
}

// UpdateNetwork replaces the network's fields and recounts its current hosts.
// The inputs must already be validated.
func (r *NetworkRepository) UpdateNetwork(
	ctx context.Context,
	id uuid.UUID,
	name, cidr, description, method string,
	active, scanEnabled bool,
) (*Network, error) {
	const query = `
		UPDATE networks
		SET
			name = $2,
			cidr = $3,
			description = $4,
			discovery_method = $5,
			is_active = $6,
			scan_enabled = $7,
			(host_count, active_host_count) = (` + currentHostCountsSQL + ` AND ip_address <<= $3::cidr),
			updated_at = NOW()
		WHERE id = $1` + networkReturningSQL

	return r.writeNetwork(ctx, &id, cidr, query, id, name, cidr, description, method, active, scanEnabled)
}

// Wait for competing host changes in a separate statement. At READ COMMITTED
// the subsequent recount then sees the changes that committed while it waited.
func (r *NetworkRepository) writeNetwork(
	ctx context.Context, id *uuid.UUID, cidr, query string, args ...any,
) (*Network, error) {
	tx, err := r.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, sanitizeDBError("begin network write", err)
	}
	defer rollbackTx(tx)
	if err := lockNetworkRecount(ctx, tx, id, cidr); err != nil {
		return nil, sanitizeDBError("lock network for recount", err)
	}

	network := &Network{}
	if err := tx.GetContext(ctx, network, query, args...); err != nil {
		if err == sql.ErrNoRows && id != nil {
			return nil, apierrors.ErrNotFoundWithID("network", id.String())
		}
		if pqErr := pq.As(err); pqErr != nil && pqErr.Code == pqerror.UniqueViolation {
			return nil, apierrors.ErrConflictWithReason("network", "name or cidr already in use")
		}
		if id == nil {
			return nil, sanitizeDBError("insert network", err)
		}
		return nil, sanitizeDBError("update network", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, sanitizeDBError("commit network write", err)
	}
	return network, nil
}

func lockNetworkRecount(ctx context.Context, tx *sqlx.Tx, id *uuid.UUID, cidr string) error {
	if id != nil {
		// For an unchanged range, host mutations lock this same network
		// row in update_network_host_counts before publishing their counts.
		const query = `SELECT 1 FROM networks WHERE id = $1 AND cidr = $2::cidr FOR NO KEY UPDATE`
		var matched int
		err := tx.QueryRowContext(ctx, query, *id, cidr).Scan(&matched)
		if err != sql.ErrNoRows {
			return err
		}
	}

	// A new or moved range is invisible to the host trigger until commit.
	// Pause host writes for the count and publication, including inserts
	// into a previously empty range. Reads can continue.
	_, err := tx.ExecContext(ctx, "LOCK TABLE hosts IN SHARE MODE")
	return err
}

// DeleteNetwork deletes a network and, by cascade, its exclusions. It returns
// a not-found error for an unknown ID.
func (r *NetworkRepository) DeleteNetwork(ctx context.Context, id uuid.UUID) error {
	query := `
		DELETE FROM networks
		WHERE id = $1`

	result, err := r.db.ExecContext(ctx, query, id)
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

// ListNetworks returns all networks ordered by name, or only the active ones.
func (r *NetworkRepository) ListNetworks(ctx context.Context, activeOnly bool) ([]*Network, error) {
	query := `
		SELECT
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			scan_interval_seconds, scan_ports, scan_type,
			host_count, active_host_count, created_at, updated_at, created_by
		FROM networks`

	if activeOnly {
		query += ` WHERE is_active = true`
	}

	query += ` ORDER BY name`

	var networks []*Network
	err := r.db.SelectContext(ctx, &networks, query)
	if err != nil {
		return nil, fmt.Errorf("failed to list networks: %w", err)
	}

	return networks, nil
}

// SearchNetworks returns up to limit networks whose name or CIDR contains
// query, ordered by name. The result is never nil.
func (r *NetworkRepository) SearchNetworks(ctx context.Context, query string, limit int) ([]*Network, error) {
	q := `
		SELECT
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			scan_interval_seconds, scan_ports, scan_type,
			host_count, active_host_count, created_at, updated_at, created_by
		FROM networks
		WHERE name ILIKE $1 OR cidr::text ILIKE $1
		ORDER BY name
		LIMIT $2`

	pattern := containsPattern(query)
	var networks []*Network
	if err := r.db.SelectContext(ctx, &networks, q, pattern, limit); err != nil {
		return nil, fmt.Errorf("search networks: %w", err)
	}
	if networks == nil {
		networks = []*Network{}
	}
	return networks, nil
}
