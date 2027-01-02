package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// SortHostsByDisplayName is the HostFilters.SortBy value that orders hosts by
// the name they are shown by. The name is resolved in Go from several tables,
// so HostService orders the hosts: ListHosts here has no such column.
const SortHostsByDisplayName = "display_name"

// hostIdentitySelect selects what names and describes a host; hosts must have
// the alias h.
const hostIdentitySelect = `
	SELECT h.id, h.ip_address, h.hostname, h.hostname_source, h.custom_name, h.mdns_name,
	       h.vendor, h.device_type, h.last_seen, h.is_vip
	FROM hosts h
	`

// queryHostIdentities runs hostIdentitySelect with the WHERE clause given, if any, and
// adds the names other tables hold.
func queryHostIdentities(
	ctx context.Context, q rowsQueryer, window evidenceWindow, where string, args ...any,
) ([]*Host, error) {
	rows, err := q.QueryContext(ctx, hostIdentitySelect+where, args...)
	if err != nil {
		return nil, sanitizeDBError("list host identities", err)
	}
	defer func() { _ = rows.Close() }()

	hosts, err := scanHostIdentities(rows)
	if err != nil {
		return nil, err
	}
	if err := attachNames(ctx, q, hosts, window); err != nil {
		return nil, err
	}
	return hosts, nil
}

func scanHostIdentities(rows *sql.Rows) ([]*Host, error) {
	hosts := make([]*Host, 0)
	for rows.Next() {
		h := &Host{}
		if err := rows.Scan(&h.ID, &h.IPAddress, &h.Hostname, &h.HostnameSource, &h.CustomName,
			&h.MDNSName, &h.Vendor, &h.DeviceType, &h.LastSeen, &h.IsVIP); err != nil {
			return nil, sanitizeDBError("scan host identity", err)
		}
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list host identities", err)
	}
	return hosts, nil
}

// ListHostNames returns every host that ListHosts would list for filters, in
// no particular order and with only what ListHostIdentities sets. It takes the
// same number of queries for any number of hosts.
func (r *HostRepository) ListHostNames(ctx context.Context, filters *HostFilters) ([]*Host, error) {
	ctx, release, err := r.db.knowledgeInventory(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	if _, err := r.db.devicesFor(ctx); err != nil {
		return nil, err
	}
	where, args, none, err := r.hostListWhere(ctx, filters)
	if err != nil {
		return nil, err
	}
	if none {
		return make([]*Host, 0), nil
	}
	params := &sqlArgs{values: args}
	_, where, err = r.db.deviceSelection(ctx, params, where)
	if err != nil {
		return nil, err
	}
	where, err = r.db.bindScore(ctx, where, params, true)
	if err != nil {
		return nil, err
	}
	rows, err := queryHostIdentities(ctx, r.db, r.db.evidenceWindow(InventoryTime(ctx)), where, params.values...)
	if v := r.db.inventory(ctx); v != nil {
		if err := v.devices.loadPage(ctx, r.db, rows); err != nil {
			return nil, err
		}
		v.devices.apply(rows)
		v.extraAddresses = 0
		for _, h := range rows {
			if h.Device != nil {
				v.extraAddresses += int64(len(h.Device.Members) - 1)
			}
		}
	}
	return rows, err
}

// ListHostsByID returns the hosts with the given IDs as ListHosts does, in the
// order of ids. IDs without a host are left out.
func (r *HostRepository) ListHostsByID(ctx context.Context, ids []uuid.UUID) ([]*Host, error) {
	ctx, release, err := r.db.knowledgeInventory(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	hosts, err := r.listAddressRows(ctx, ids)
	if err != nil {
		return nil, err
	}
	if err := r.db.projectPage(ctx, hosts, r.db.evidenceWindow(InventoryTime(ctx)), nil); err != nil {
		return nil, err
	}
	if v := r.db.inventory(ctx); v != nil {
		if err := v.devices.loadPage(ctx, r.db, hosts); err != nil {
			return nil, err
		}
		v.devices.apply(hosts)
		if err := v.applyScores(ctx, hosts, true); err != nil {
			return nil, err
		}
	}
	return hosts, nil
}

var listHostsByIDQuery = func() string {
	enrichCTEs, enrichJoins := hostPageEnrichment("$2", "$3", true, true)
	return `WITH host_page AS MATERIALIZED (
		SELECT id FROM hosts WHERE id = ANY($1::uuid[])
	),
	` + enrichCTEs + listHostsSelect(hostListAggSQL{
		openPorts:        "pp.open_ports",
		totalPorts:       "COALESCE(pp.total_ports_scanned, 0)",
		scanCount:        "psc.scan_count",
		openPortKeys:     "pk.open_port_keys",
		pendingConflicts: "COALESCE(pc.pending_mac_conflicts, 0)",
	}) + `
	FROM host_page page JOIN hosts h ON h.id = page.id` + enrichJoins + `
	LEFT JOIN LATERAL (
		SELECT duration_ms, port_count, slow FROM latest_host_scan_timing WHERE host_id = page.id LIMIT 1
	) timing ON true`
}()

func (r *HostRepository) listAddressRows(ctx context.Context, ids []uuid.UUID) ([]*Host, error) {
	ordered := make([]*Host, 0, len(ids))
	if len(ids) == 0 {
		return ordered, nil
	}
	window := r.db.evidenceWindow(InventoryTime(ctx))
	rows, err := r.db.QueryContext(ctx,
		listHostsByIDQuery,
		pq.Array(ids), window.since, window.until)
	if err != nil {
		return nil, sanitizeDBError("list hosts by ID", err)
	}
	defer func() { _ = rows.Close() }()

	hosts, err := r.scanHostRows(rows)
	if err != nil {
		return nil, err
	}

	if err := attachNames(ctx, r.db, hosts, r.db.evidenceWindow(InventoryTime(ctx))); err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]*Host, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h
	}
	for _, id := range ids {
		if h := byID[id]; h != nil {
			ordered = append(ordered, h)
		}
	}
	return ordered, nil
}

// hostListWhere returns the WHERE clause that selects the hosts of a list.
// none is true when no host can match, so there is nothing to query.
func (r *HostRepository) hostListWhere(
	ctx context.Context, filters *HostFilters,
) (where string, args []any, none bool, err error) {
	where, args, none, err = r.hostConditions(ctx, filters)
	if err != nil || none {
		return where, args, none, err
	}
	params := &sqlArgs{values: args}
	where, err = r.db.bindOSFamily(ctx, where, params)
	return where, params.values, false, err
}

func (r *HostRepository) hostConditions(
	ctx context.Context, filters *HostFilters,
) (where string, args []any, none bool, err error) {
	if err := r.requireFilterGroups(ctx, filters.Expr); err != nil {
		return "", nil, false, err
	}
	current := *filters
	current.Expr = filters.Expr.within(r.db.evidenceWindow(InventoryTime(ctx)))
	var devices filterScope
	network := filters.Network
	if v := r.db.inventory(ctx); v != nil && !filters.AddressesOnly {
		groups, err := v.membership(ctx)
		if err != nil {
			return "", nil, false, err
		}
		if len(groups) > 0 {
			devices = true
			network = ""
		}
	}
	if err := r.db.bindGaps(ctx, current.Expr, network); err != nil {
		return "", nil, false, err
	}
	matches, err := r.searchTextMatches(ctx, &current)
	if err != nil {
		return "", nil, false, err
	}
	where, args, err = devices.build(&current, matches)
	if err != nil {
		return "", nil, false, err
	}
	if filters.Product != "" {
		ids, err := r.hostsForProduct(ctx, filters.Product)
		if err != nil {
			return "", nil, false, err
		}
		if len(ids) == 0 {
			return "", nil, true, nil
		}
		args = append(args, pq.Array(ids))
		where = appendWhere(where, fmt.Sprintf("h.id = ANY($%d::uuid[])", len(args)))
	}
	if len(filters.SlowTargets) == 0 && filters.SlowScanID == nil {
		return where, args, false, nil
	}
	ips, err := r.slowTargetsForFilter(ctx, filters)
	if err != nil {
		return "", nil, false, err
	}
	args = append(args, pq.Array(ips))
	where = appendWhere(where, devices.member(fmt.Sprintf("h.ip_address = ANY($%d::inet[])", len(args))))
	return where, args, len(ips) == 0, nil
}
