package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

func (db *DB) listDevices(
	ctx context.Context, params *sqlArgs, where string, filters *HostFilters) (deviceSQL, string, error) {
	if filters.AddressesOnly {
		return "", where, nil
	}
	// For the default page, only the address-to-device map is needed
	// before LIMIT. Keep the usual page query and resolver batch.
	_, column, _ := hostPageSort(filters.SortBy, "")
	if where == "" && column == filterColLastSeen {
		d, err := db.memberIDs(ctx, params)
		if d != "" {
			return d, d.representatives(), err
		}
		return d, where, err
	}
	if filters.SortBy == sortColOpenPorts || filters.SortBy == filterFieldScanCount {
		index, err := db.devicesFor(ctx)
		if err != nil {
			return "", where, err
		}
		var all []*Host
		for id, d := range index {
			if d.summary.ID == id {
				all = append(all, d.Members[0])
			}
		}
		if err := index.loadPage(ctx, db, all); err != nil {
			return "", where, err
		}
	}
	return db.deviceSelection(ctx, params, where)
}

func (d deviceSQL) representatives() string {
	return "WHERE NOT (" + string(d) + " ? h.id::text)"
}

// Load just the missing device summaries. Later pages in the same export
// extend this index while the complete membership map stays unchanged.
func (v *InventoryRead) pageDevices(ctx context.Context, hosts []*Host) error {
	if len(v.groups) == 0 {
		return nil
	}
	if v.devices == nil {
		v.devices = make(deviceIndex)
	}
	missing := make(deviceGroups)
	for _, h := range hosts {
		if v.devices[h.ID] != nil {
			continue
		}
		for _, id := range v.groups[h.ID] {
			missing[id] = v.groups[h.ID]
		}
	}
	if len(missing) > 0 {
		if err := v.devices.load(ctx, v.repo.database, missing); err != nil {
			return err
		}
	}
	return v.devices.loadPage(ctx, v.repo.database, hosts)
}

func (index deviceIndex) coverage(ids []uuid.UUID, rows []HostCoverageDetail) []HostCoverageDetail {
	totals := make(map[uuid.UUID]HostCoverageDetail)
	for _, row := range rows {
		id := row.HostID
		if d := index[id]; d != nil {
			id = d.summary.ID
		}
		total := totals[id]
		total.OpenPorts += row.OpenPorts
		total.IdentifiedPorts += row.IdentifiedPorts
		total.GuessedPorts += row.GuessedPorts
		total.Certificates += row.Certificates
		totals[id] = total
	}
	out := make([]HostCoverageDetail, 0, len(ids))
	for _, id := range ids {
		key := id
		if d := index[id]; d != nil {
			key = d.summary.ID
		}
		if row, ok := totals[key]; ok {
			row.HostID = id
			out = append(out, row)
			delete(totals, key)
		}
	}
	return out
}

func (h *Host) AddressRows() []*Host {
	if h.Device != nil {
		return h.Device.Members
	}
	return []*Host{h}
}

func (v *InventoryRead) SameDevice(a, b uuid.UUID) bool {
	return v != nil && v.devices[a] != nil && v.devices[a] == v.devices[b]
}

// MapDevices labels cells without changing their address state. Only the
// network and inventory totals collapse multiple cells for one device.
func (v *InventoryRead) MapDevices(ctx context.Context, hosts []AddressHost) (int, error) {
	if v == nil {
		return len(hosts), nil
	}
	groups, err := v.membership(ctx)
	if err != nil {
		return 0, err
	}
	first := make(map[uuid.UUID]time.Time)
	n := len(hosts)
	for i, h := range hosts {
		if group := groups[h.ID]; group != nil {
			id := group[0]
			hosts[i].DeviceID = id
			if id != h.ID {
				n--
			}
			if old, ok := first[id]; !ok || h.FirstSeen.Before(old) {
				first[id] = h.FirstSeen
			}
		}
	}
	for i, h := range hosts {
		hosts[i].DeviceFirst = first[h.DeviceID]
	}
	return n, nil
}

// PrepareDevice includes peers in the same resolver batch as the requested
// address. Never substitute a different host for an address URL.
func (v *InventoryRead) PrepareDevice(ctx context.Context) error {
	_, err := v.repo.database.devicesFor(ctx)
	return err
}

// DeviceDetail reads open services in one batch using the same port ownership
// and service rules as GetHost. A port always retains its own host ID.
func (v *InventoryRead) DeviceDetail(ctx context.Context, h *Host) error {
	d := v.devices[h.ID]
	if d == nil {
		return nil
	}
	if err := v.devices.loadPage(ctx, v.repo.database, []*Host{h}); err != nil {
		return err
	}
	v.devices.apply([]*Host{h})
	if err := v.applyScores(ctx, []*Host{h}, true); err != nil {
		return err
	}
	return v.AddressServices(ctx, []*Host{h}, false)
}

// AddressServices loads one page of endpoints. Detail and list keep the
// ports on the address that answered. Downloads also include singletons.
func (v *InventoryRead) AddressServices(ctx context.Context, hosts []*Host, singles bool) error {
	if v == nil {
		return nil
	}
	byID := make(map[uuid.UUID]*Host)
	var ids []uuid.UUID
	for _, h := range hosts {
		if !singles && h.Device == nil {
			continue
		}
		for _, m := range h.AddressRows() {
			ids = append(ids, m.ID)
			byID[m.ID] = m
			m.Ports = make([]PortInfo, 0)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	window := newEvidenceWindow(v.at, v.repo.Policy)
	rows, err := v.tx.QueryContext(ctx, `
 SELECT cps.host_id,cps.port,cps.protocol,COALESCE(`+displayServiceSQL("hosts", "cps")+`,''),cps.last_seen
 FROM `+selectedPortsSQL("SELECT unnest($1::uuid[])")+` cps JOIN hosts ON hosts.id=cps.host_id
 `+confirmedServiceJoin("cps", "SELECT unnest($1::uuid[])", "$2", "$3", true, "")+`
 WHERE cps.state='open' ORDER BY cps.host_id,cps.port,cps.protocol`, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("read device services", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var p PortInfo
		var seen sql.NullTime
		if err := rows.Scan(&id, &p.Port, &p.Protocol, &p.Service, &seen); err != nil {
			return fmt.Errorf("read address port: %w", err)
		}
		p.LastSeen, p.State = seen.Time, PortStateOpen
		byID[id].Ports = append(byID[id].Ports, p)
	}
	return rows.Err()
}
