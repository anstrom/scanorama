// Package db provides typed repository for networks and scan exclusions.
package db

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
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

// NetworkTx adds networks and exclusions that are stored together or not at
// all.
type NetworkTx struct {
	tx      queryExecer
	recount bool
}

// InTx runs fn in a transaction. Set recount if fn can create a network or
// change its CIDR, so the host inventory is locked before any network rows.
func (r *NetworkRepository) InTx(ctx context.Context, recount bool, fn func(*NetworkTx) error) error {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return sanitizeDBError("begin network transaction", err)
	}
	defer func() { _ = tx.Rollback() }()

	if recount {
		if err := lockHostInventoryForNetworkCounts(ctx, tx); err != nil {
			return err
		}
	}
	if err := fn(&NetworkTx{tx: tx, recount: recount}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return sanitizeDBError("commit network transaction", err)
	}
	return nil
}

// Network counters already include every occupied address. Replace only
// the grouped contribution, once per (device, network), even for overlapping
// prefixes. A peer on a different network can make the device online.
func (db *DB) networkCounts(ctx context.Context, networks []*Network) error {
	v := db.inventory(ctx)
	if v == nil || len(networks) == 0 {
		return nil
	}
	groups, err := v.membership(ctx)
	if err != nil || len(groups) == 0 {
		return err
	}
	var rows []struct {
		ID     uuid.UUID
		IP     IPAddr
		Online bool
	}
	err = db.SelectContext(ctx, &rows, `SELECT id,ip_address AS ip,status='up' AS online
 FROM hosts WHERE id=ANY($1::uuid[])`, pq.Array(slices.Collect(maps.Keys(groups))))
	if err != nil {
		return sanitizeDBError("read grouped addresses", err)
	}

	// Probe the registered prefix lengths only, never scan the host list
	// again for each network.
	prefixes := make(map[int]map[netip.Prefix]*Network)
	for _, n := range networks {
		bits, _ := n.CIDR.Mask.Size()
		ip, _ := netip.AddrFromSlice(n.CIDR.IP)
		if prefixes[bits] == nil {
			prefixes[bits] = make(map[netip.Prefix]*Network)
		}
		prefixes[bits][netip.PrefixFrom(ip.Unmap(), bits)] = n
	}
	type membership struct {
		network *Network
		device  uuid.UUID
	}
	seen := make(map[membership]bool)
	online := make(map[uuid.UUID]bool)
	for _, row := range rows {
		id := groups[row.ID][0]
		online[id] = online[id] || row.Online
		ip, _ := netip.AddrFromSlice(row.IP.IP)
		for bits, nets := range prefixes {
			prefix, _ := ip.Unmap().Prefix(bits)
			if n := nets[prefix]; n != nil {
				n.HostCount--
				if row.Online {
					n.ActiveHostCount--
				}
				seen[membership{n, id}] = true
			}
		}
	}
	for m := range seen {
		m.network.HostCount++
		if online[m.device] {
			m.network.ActiveHostCount++
		}
	}
	return nil
}

// GetNetwork returns the network with the given ID, or a not-found error.
func (r *NetworkRepository) GetNetwork(ctx context.Context, id uuid.UUID) (*Network, error) {
	query := `
		SELECT
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			scan_interval_seconds, scan_ports, scan_type, gateway_ip,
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

	return network, r.db.networkCounts(ctx, []*Network{network})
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

// RunningDiscoveries returns the start time of the running discovery of each
// network that has one, by network ID. A job still waiting for a worker has no
// started_at, so created_at stands in.
func (r *NetworkRepository) RunningDiscoveries(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT network_id, COALESCE(started_at, created_at)
		FROM discovery_jobs
		WHERE status = 'running' AND network_id IS NOT NULL
		  AND COALESCE(started_at, created_at) IS NOT NULL`)
	if err != nil {
		return nil, sanitizeDBError("list running discoveries", err)
	}
	defer func() { _ = rows.Close() }()

	running := make(map[uuid.UUID]time.Time)
	for rows.Next() {
		var id uuid.UUID
		var startedAt time.Time
		if err := rows.Scan(&id, &startedAt); err != nil {
			return nil, sanitizeDBError("scan running discovery", err)
		}
		running[id] = startedAt
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list running discoveries", err)
	}
	return running, nil
}

const applicableExclusionsSQL = `
	SELECT DISTINCT e.excluded_cidr::text
	FROM network_exclusions e
	LEFT JOIN networks n ON n.id = e.network_id
	WHERE e.enabled = true
	  AND ($2 OR e.network_id IS NULL OR n.cidr && ANY($1::cidr[]))`

// Compare the endpoints as /32s: network and broadcast retain n.cidr's mask.
// An explicit address or /32 wins over a range target covering that address.
const scanEdgeExclusionsSQL = `
	UNION
	SELECT edge::cidr::text
	FROM networks n
	CROSS JOIN LATERAL (VALUES
	    (set_masklen(network(n.cidr)::inet, 32)),
	    (set_masklen(broadcast(n.cidr), 32))
	) AS endpoint(edge)
	WHERE family(n.cidr) = 4 AND masklen(n.cidr) < 31
	  AND (cardinality($3::text[]) > 0 OR n.cidr && ANY($1::cidr[]))
	  AND NOT edge = ANY($1::cidr[])
	  AND (
	    EXISTS (SELECT 1 FROM unnest($1::cidr[]) AS target WHERE edge << target)
	    OR EXISTS (
	      SELECT 1 FROM unnest($3::text[]) AS octet_range
	      CROSS JOIN LATERAL regexp_match(octet_range,
	        '^([0-9]{1,3}(?:-[0-9]{1,3})?)\.([0-9]{1,3}(?:-[0-9]{1,3})?)\.'
	        '([0-9]{1,3}(?:-[0-9]{1,3})?)\.([0-9]{1,3}(?:-[0-9]{1,3})?)$'
	      ) AS matches(parts)
	      WHERE NOT EXISTS (
	        SELECT 1 FROM unnest(parts) WITH ORDINALITY AS octet(span, pos)
	        WHERE split_part(host(edge), '.', pos::int)::int NOT BETWEEN split_part(span, '-', 1)::int
	          AND COALESCE(NULLIF(split_part(span, '-', 2), ''), span)::int
	      )
	    )
	  )`

// ApplicableExclusions returns the addresses a port scan must skip, including
// the network and broadcast addresses of registered IPv4 networks in its ranges.
func (r *NetworkRepository) ApplicableExclusions(ctx context.Context, targets []string) (ExclusionList, error) {
	cidrs, hasHostname := splitTargets(targets)
	var octetRanges []string
	for _, target := range targets {
		if strings.Count(target, ".") == 3 && strings.Contains(target, "-") {
			octetRanges = append(octetRanges, target)
		}
	}
	query := applicableExclusionsSQL
	args := []any{pq.Array(cidrs), hasHostname}
	if len(octetRanges) > 0 || slices.ContainsFunc(cidrs, isIPv4Range) {
		query += scanEdgeExclusionsSQL
		args = append(args, pq.Array(octetRanges))
	}
	return r.selectExclusions(ctx, query, args...)
}

func isIPv4Range(cidr string) bool {
	return !strings.Contains(cidr, ":") && !strings.HasSuffix(cidr, "/32")
}

// ApplicableUserExclusions returns the enabled global exclusions and those of
// registered networks overlapping a target. A hostname may resolve into any
// network, so when there is one every enabled exclusion is returned.
func (r *NetworkRepository) ApplicableUserExclusions(ctx context.Context, targets []string) (ExclusionList, error) {
	cidrs, hasHostname := splitTargets(targets)
	return r.selectExclusions(ctx, applicableExclusionsSQL, pq.Array(cidrs), hasHostname)
}

func (r *NetworkRepository) selectExclusions(ctx context.Context, query string, args ...any) (ExclusionList, error) {
	var excluded []string
	if err := r.db.SelectContext(ctx, &excluded, query, args...); err != nil {
		return nil, sanitizeDBError("query applicable exclusions", err)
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
		if pq.As(err, pqerror.UniqueViolation) != nil {
			return nil, apierrors.NewScanError(apierrors.CodeConflict, fmt.Sprintf("%s is already excluded", cidr))
		}
		return nil, sanitizeDBError("insert exclusion", err)
	}

	return exclusion, nil
}

// EnsureExclusion stores an enabled exclusion unless the network, or the global
// list when networkID is nil, already has one for cidr. It reports whether it
// stored one. cidr must already be normalized.
func (t *NetworkTx) EnsureExclusion(
	ctx context.Context,
	networkID *uuid.UUID,
	cidr, reason string,
) (bool, error) {
	query := `
		INSERT INTO network_exclusions (network_id, excluded_cidr, reason, enabled)
		VALUES ($1, $2, $3, true)
		ON CONFLICT DO NOTHING`

	result, err := t.tx.ExecContext(ctx, query, networkID, cidr, reason)
	if err != nil {
		return false, sanitizeDBError("ensure exclusion", err)
	}
	added, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to get rows affected: %w", err)
	}
	return added > 0, nil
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
	params := &sqlArgs{}
	d, err := r.db.memberIDs(ctx, params)
	if err != nil {
		return nil, err
	}
	query := "SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 'up') FROM hosts"
	if d != "" {
		query = `SELECT COUNT(*), COUNT(*) FILTER (WHERE online) FROM (
 SELECT bool_or(status='up') AS online FROM hosts
 GROUP BY COALESCE(($1::jsonb -> id::text ->> 'ID')::uuid,id)
 ) devices`
	}
	err = r.db.QueryRowContext(ctx, query, params.values...).Scan(&totalHosts, &activeHosts)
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

// InsertNetwork stores a new network and backfills its host counts from the
// hosts already inside its CIDR. gatewayIP is the network's gateway, or empty
// for none. It returns a conflict error when the name or CIDR is already in
// use. The inputs must already be validated.
func (r *NetworkRepository) InsertNetwork(
	ctx context.Context,
	name, cidr, description, method string,
	isActive, scanEnabled bool,
	gatewayIP string,
) (*Network, error) {
	var network *Network
	err := r.InTx(ctx, true, func(tx *NetworkTx) error {
		var err error
		network, err = tx.InsertNetwork(ctx, name, cidr, description, method, isActive, scanEnabled, gatewayIP)
		return err
	})
	if err != nil {
		return nil, err
	}
	return network, nil
}

// InsertNetwork is NetworkRepository.InsertNetwork as part of the transaction.
func (t *NetworkTx) InsertNetwork(
	ctx context.Context,
	name, cidr, description, method string,
	isActive, scanEnabled bool,
	gatewayIP string,
) (*Network, error) {
	if !t.recount {
		return nil, fmt.Errorf("inserting a network requires a host-count transaction")
	}
	return insertNetwork(ctx, t.tx, name, cidr, description, method, isActive, scanEnabled, gatewayIP)
}

func insertNetwork(
	ctx context.Context,
	q queryExecer,
	name, cidr, description, method string,
	isActive, scanEnabled bool,
	gatewayIP string,
) (*Network, error) {
	query := `
		INSERT INTO networks (
			name,
			cidr,
			description,
			discovery_method,
			is_active,
			scan_enabled,
			gateway_ip
		) VALUES (
			$1, $2, $3, $4, $5, $6, NULLIF($7, '')::inet
		)
		RETURNING
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			scan_interval_seconds, scan_ports, scan_type, gateway_ip,
			host_count, active_host_count, created_at, updated_at, created_by`

	network := &Network{}
	err := q.QueryRowContext(ctx, query,
		name, cidr, description, method, isActive, scanEnabled, gatewayIP,
	).Scan(
		&network.ID,
		&network.Name,
		&network.CIDR,
		&network.Description,
		&network.DiscoveryMethod,
		&network.IsActive,
		&network.ScanEnabled,
		&network.LastDiscovery,
		&network.LastScan,
		&network.ScanIntervalSeconds,
		&network.ScanPorts,
		&network.ScanType,
		&network.GatewayIP,
		&network.HostCount,
		&network.ActiveHostCount,
		&network.CreatedAt,
		&network.UpdatedAt,
		&network.CreatedBy,
	)

	if err != nil {
		if pqErr := pq.As(err); pqErr != nil && pqErr.Code == pqerror.UniqueViolation {
			return nil, apierrors.ErrConflictWithReason("network", "name or cidr already in use")
		}
		return nil, sanitizeDBError("insert network", err)
	}

	// Backfill host counts from any pre-existing hosts that fall inside
	// the newly registered CIDR. The update_network_host_counts trigger
	// only fires on hosts INSERT/UPDATE/DELETE, so without this step
	// host_count stays at zero until something touches the hosts table.
	const backfillQuery = `
		UPDATE networks
		SET
			host_count = (
				SELECT COUNT(*) FROM hosts WHERE NOT ip_vacated AND ip_address <<= $1
			),
			active_host_count = (
				SELECT COUNT(*) FROM hosts
				WHERE NOT ip_vacated AND ip_address <<= $1 AND status = 'up'
			),
			updated_at = NOW()
		WHERE id = $2
		RETURNING host_count, active_host_count, updated_at`
	if err := q.QueryRowContext(
		ctx, backfillQuery, cidr, network.ID,
	).Scan(&network.HostCount, &network.ActiveHostCount, &network.UpdatedAt); err != nil {
		return nil, fmt.Errorf("failed to backfill host counts: %w", err)
	}

	return network, nil
}

// UpdateNetwork replaces a network's fields and recounts the hosts inside its
// CIDR. gatewayIP replaces the gateway when not nil, an empty value clearing
// it; nil keeps the stored one. It returns a not-found error for an unknown ID
// and a conflict error when the name or CIDR is already in use. The inputs
// must already be validated.
func (r *NetworkRepository) UpdateNetwork(
	ctx context.Context,
	id uuid.UUID,
	name, cidr, description, method string,
	active, scanEnabled bool,
	gatewayIP *string,
) (*Network, error) {
	before, err := readNetworkCIDR(ctx, r.db, id, false)
	if err != nil {
		return nil, err
	}

	var network *Network
	err = r.InTx(ctx, before != cidr, func(tx *NetworkTx) error {
		current, err := readNetworkCIDR(ctx, tx.tx, id, true)
		if err != nil {
			return err
		}
		if current != before {
			return apierrors.ErrConflictWithReason("network", "Network range changed. Reload it and retry.")
		}
		network, err = updateNetwork(ctx, tx.tx, id, name, cidr, description, method, active, scanEnabled, gatewayIP)
		return err
	})
	if err != nil {
		return nil, err
	}
	return network, nil
}

func readNetworkCIDR(ctx context.Context, tx queryExecer, id uuid.UUID, lock bool) (string, error) {
	query := `SELECT cidr::text FROM networks WHERE id = $1`
	if lock {
		query += ` FOR NO KEY UPDATE`
	}
	var cidr string
	err := tx.QueryRowContext(ctx, query, id).Scan(&cidr)
	if err == sql.ErrNoRows {
		return "", apierrors.ErrNotFoundWithID("network", id.String())
	}
	return cidr, sanitizeDBError("read network range", err)
}

// ErrNetworkHostCountBusy tells the caller to try again after a host writer finishes.
var ErrNetworkHostCountBusy = apierrors.ErrConflictWithReason(
	"network", "Host inventory is busy. Retry the network change.",
)

// Lock before taking any network row, and recount from the next statement's
// snapshot. A row lock cannot wait for a host insert that is still invisible.
// EXCLUSIVE also waits for writers that lock host rows before their first DML.
func lockHostInventoryForNetworkCounts(ctx context.Context, tx execer) error {
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '500ms'`); err != nil {
		return sanitizeDBError("set host inventory lock timeout", err)
	}
	if _, err := tx.ExecContext(ctx, `LOCK TABLE hosts IN EXCLUSIVE MODE`); err != nil {
		if pg := pq.As(err); pg != nil && pg.Code == pqerror.LockNotAvailable {
			return ErrNetworkHostCountBusy
		}
		return sanitizeDBError("lock host inventory for network counts", err)
	}
	_, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = DEFAULT`)
	return sanitizeDBError("restore lock timeout", err)
}

func updateNetwork(
	ctx context.Context, tx queryExecer, id uuid.UUID, name, cidr, description, method string,
	active, scanEnabled bool, gatewayIP *string,
) (*Network, error) {
	// A CIDR edit recounts under the host inventory lock. Metadata-only
	// changes preserve the counts maintained by the host write triggers.
	query := `
		UPDATE networks
		SET
			name = $2,
			cidr = $3,
			description = $4,
			discovery_method = $5,
			is_active = $6,
			scan_enabled = $7,
			gateway_ip = CASE WHEN $8 THEN NULLIF($9, '')::inet ELSE gateway_ip END,
			host_count = CASE WHEN cidr = $3::cidr THEN host_count ELSE (
				SELECT COUNT(*) FROM hosts WHERE NOT ip_vacated AND ip_address <<= $3::cidr
			) END,
			active_host_count = CASE WHEN cidr = $3::cidr THEN active_host_count ELSE (
				SELECT COUNT(*) FROM hosts
				WHERE NOT ip_vacated AND ip_address <<= $3::cidr AND status = 'up'
			) END,
			updated_at = NOW()
		WHERE id = $1
		RETURNING
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			scan_interval_seconds, scan_ports, scan_type, gateway_ip,
			host_count, active_host_count, created_at, updated_at, created_by`

	network := &Network{}
	setGateway, gateway := gatewayIP != nil, ""
	if gatewayIP != nil {
		gateway = *gatewayIP
	}
	err := tx.QueryRowContext(ctx, query,
		id, name, cidr, description, method, active, scanEnabled, setGateway, gateway,
	).Scan(
		&network.ID,
		&network.Name,
		&network.CIDR,
		&network.Description,
		&network.DiscoveryMethod,
		&network.IsActive,
		&network.ScanEnabled,
		&network.LastDiscovery,
		&network.LastScan,
		&network.ScanIntervalSeconds,
		&network.ScanPorts,
		&network.ScanType,
		&network.GatewayIP,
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
		return nil, sanitizeDBError("update network", err)
	}

	return network, nil
}

// DeleteNetwork deletes a network and its exclusions. The database cancels
// pending scans, disables its schedules, and preserves its scan history.
// It returns a not-found error for an unknown ID.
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

// colHostCount is the column with the number of hosts in a network.
const colHostCount = "host_count"

// NetworkSortColumns lists the valid sort_by values of the network list, which
// are also the columns they sort by.
var NetworkSortColumns = []string{colName, "cidr", colHostCount}

// NetworkFilters selects and orders the networks ListNetworks returns.
type NetworkFilters struct {
	ActiveOnly bool
	SortBy     string // one of NetworkSortColumns; anything else sorts by name
	SortOrder  string // asc (default) or desc
}

// ListNetworks returns the networks that match filters, in the order they ask for.
func (r *NetworkRepository) ListNetworks(ctx context.Context, filters NetworkFilters) ([]*Network, error) {
	query := `
		SELECT
			id, name, cidr, description, discovery_method,
			is_active, scan_enabled, last_discovery, last_scan,
			scan_interval_seconds, scan_ports, scan_type, gateway_ip,
			host_count, active_host_count, created_at, updated_at, created_by
		FROM networks`

	if filters.ActiveOnly {
		query += ` WHERE is_active = true`
	}

	orderCol := colName
	if slices.Contains(NetworkSortColumns, filters.SortBy) {
		orderCol = filters.SortBy
	}
	orderDir := sortOrderASC
	if strings.EqualFold(filters.SortOrder, sortOrderDESC) {
		orderDir = sortOrderDESC
	}
	// The unique name breaks ties, so a page boundary never repeats or skips a network.
	sortDevices := orderCol == colHostCount && r.db.inventory(ctx) != nil
	if sortDevices {
		query += " ORDER BY name"
	} else {
		query += " ORDER BY " + orderCol + " " + orderDir + " NULLS LAST, name"
	}

	var networks []*Network
	err := r.db.SelectContext(ctx, &networks, query)
	if err != nil {
		return nil, fmt.Errorf("failed to list networks: %w", err)
	}

	if err := r.db.networkCounts(ctx, networks); err != nil {
		return nil, err
	}
	if sortDevices {
		slices.SortStableFunc(networks, func(a, b *Network) int {
			order := cmp.Compare(a.HostCount, b.HostCount)
			if orderDir == sortOrderDESC {
				order = -order
			}
			return order
		})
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
			scan_interval_seconds, scan_ports, scan_type, gateway_ip,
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
	return networks, r.db.networkCounts(ctx, networks)
}
