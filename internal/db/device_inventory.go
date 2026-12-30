package db

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/identity"
)

// Device holds the unmodified address rows in stable order. Its summary
// lives outside the per-host resolver cache, including for the first row.
type Device struct {
	Members []*Host
	choices []identity.DeviceMember
	summary deviceSummary
	role    int
	choice  *identity.DeviceView
	loaded  bool
}

func (d *Device) Addresses() []string {
	out := make([]string, len(d.Members))
	for i, h := range d.Members {
		out[i] = h.IPAddress.String()
	}
	return out
}

type deviceSummary struct {
	ID                           uuid.UUID
	Status                       string
	Type                         string
	Source                       string
	Confidence                   *int
	First, Last                  time.Time
	LastScan                     *time.Time
	Open, Observed, Scans, Score int
	HasMAC                       bool
	Size                         int
}

type deviceIndex map[uuid.UUID]*Device

func (v *InventoryRead) membership(ctx context.Context) (deviceGroups, error) {
	if v.groups == nil {
		groups, err := readDeviceGroups(ctx, v.tx, newEvidenceWindow(v.at, v.repo.Policy))
		if err != nil {
			return nil, err
		}
		v.groups = groups
	}
	return v.groups, nil
}

// Only grouped addresses need additional rows. Resolve them with the page
// that needs them, or with the full inventory for a catalog or OS filter.
func (db *DB) devicesFor(ctx context.Context) (deviceIndex, error) {
	v := db.inventory(ctx)
	if v == nil {
		return nil, nil
	}
	if v.devices != nil && len(v.devices) == len(v.groups) {
		return v.devices, nil
	}
	groups, err := v.membership(ctx)
	if err != nil {
		return nil, err
	}
	index := make(deviceIndex, len(groups))
	if len(groups) > 0 {
		if err := index.load(ctx, db, groups); err != nil {
			return nil, err
		}
	}
	v.devices = index
	if v.systems != nil && len(index) > 0 {
		maps.Copy(v.systems, v.projection(slices.Collect(maps.Keys(index))))
	}
	return index, nil
}

func (index deviceIndex) load(ctx context.Context, db *DB, groups deviceGroups) error {
	ids := slices.Collect(maps.Keys(groups))
	// Only compact sort and filter columns are needed before pagination.
	var rows []struct {
		Host
		Name, Role *time.Time
	}
	if err := db.SelectContext(ctx, &rows, `SELECT id,ip_address,status,device_type,device_type_source,
 device_type_confidence,first_seen,last_seen,last_port_scan_at,knowledge_score,mac_address,
 name_decided_at AS name,type_decided_at AS role FROM hosts WHERE id=ANY($1::uuid[])`, pq.Array(ids)); err != nil {
		return sanitizeDBError("read device fields", err)
	}
	byID := make(map[uuid.UUID]*Host, len(ids))
	roles := make(map[uuid.UUID]time.Time, len(ids))
	for i := range rows {
		row := &rows[i]
		byID[row.ID] = &row.Host
		if row.Name != nil {
			row.NameDecidedAt = *row.Name
		}
		if row.Role != nil {
			roles[row.ID] = *row.Role
		}
	}
	for id, members := range groups {
		if members[0] != id {
			continue
		}
		d := &Device{summary: deviceSummary{ID: id, Size: len(members)}}
		for _, member := range members {
			d.add(byID[member], roles[member])
			index[member] = d
		}
		role := new(identity.Resolver).Device(d.choices).Role
		d.role = role
		d.summary.Type = d.choices[role].Type
		d.summary.Source = d.choices[role].Source
		if d.summary.Type == "" {
			d.summary.Type = "unknown"
		}
		d.summary.Confidence = d.Members[role].DeviceTypeConfidence
	}
	return nil
}

// Load the full member rows only for devices on the requested page.
func (index deviceIndex) loadPage(ctx context.Context, db *DB, hosts []*Host) error {
	var ids []uuid.UUID
	pending := make(map[*Device]bool)
	for _, h := range hosts {
		if d := index[h.ID]; d != nil && !d.loaded && !pending[d] {
			pending[d] = true
			for _, m := range d.Members {
				ids = append(ids, m.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := NewHostRepository(db).listAddressRows(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[uuid.UUID]*Host, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	for d := range pending {
		for i, m := range d.Members {
			row := byID[m.ID]
			row.NameDecidedAt = m.NameDecidedAt
			d.Members[i] = row
			d.summary.Open += row.OpenPorts
			d.summary.Observed += row.ObservedPorts
			d.summary.Scans += row.ScanCount
		}
		d.loaded = true
	}
	return nil
}

func (d *Device) add(h *Host, at time.Time) {
	d.Members = append(d.Members, h)
	m := identity.DeviceMember{ID: h.ID.String(), TypeAt: at}
	if h.DeviceType != nil {
		m.Type = *h.DeviceType
	}
	if h.DeviceTypeSource != nil {
		m.Source = *h.DeviceTypeSource
	}
	if h.DeviceTypeConfidence != nil {
		m.Confidence = *h.DeviceTypeConfidence
	}
	d.choices = append(d.choices, m)
	s := &d.summary
	if s.First.IsZero() || h.FirstSeen.Before(s.First) {
		s.First = h.FirstSeen
	}
	if h.LastSeen.After(s.Last) {
		s.Last = h.LastSeen
	}
	if h.LastPortScanAt != nil && (s.LastScan == nil || s.LastScan.Before(*h.LastPortScanAt)) {
		s.LastScan = h.LastPortScanAt
	}
	if statusPriority(h.Status) > statusPriority(s.Status) {
		s.Status = h.Status
	}
	s.Score = max(s.Score, h.KnowledgeScore)
	s.HasMAC = s.HasMAC || h.MACAddress != nil
}

func statusPriority(status string) int {
	return slices.Index([]string{"", HostStatusGone, HostStatusUnknown, HostStatusDown, HostStatusUp}, status)
}

func (index deviceIndex) apply(hosts []*Host) {
	for _, h := range hosts {
		d := index[h.ID]
		if d == nil {
			continue
		}
		h.Device = d
		s := d.summary
		h.Status, h.FirstSeen, h.LastSeen = s.Status, s.First, s.Last
		h.OpenPorts, h.ObservedPorts, h.ScanCount = s.Open, s.Observed, s.Scans
		h.LastPortScanAt, h.KnowledgeScore = s.LastScan, s.Score
		role := d.Members[d.role]
		h.DeviceType, h.DeviceTypeSource = role.DeviceType, role.DeviceTypeSource
		h.DeviceTypeConfidence = role.DeviceTypeConfidence
		if h.ID != role.ID {
			h.DeviceTypeEvidence = nil
		}
	}
}

// Bind only the grouped subset. SQL can then map matching addresses to
// representative IDs before both COUNT and LIMIT, without a host-sized
// parameter or changing the ordinary ungrouped page plan.
type deviceSQL string

func (index deviceIndex) bind(params *sqlArgs) (deviceSQL, error) {
	if len(index) == 0 {
		return "", nil
	}
	rows := make(map[uuid.UUID]deviceSummary, len(index))
	for id, d := range index {
		rows[id] = d.summary
	}
	encoded, err := json.Marshal(rows)
	if err != nil {
		return "", fmt.Errorf("encode devices: %w", err)
	}
	return deviceSQL(params.add(string(encoded)) + "::jsonb"), nil
}

// Membership-only queries do not need names, services or classification.
func (db *DB) memberIDs(ctx context.Context, params *sqlArgs) (deviceSQL, error) {
	v := db.inventory(ctx)
	if v == nil {
		return "", nil
	}
	groups, err := v.membership(ctx)
	if err != nil || len(groups) == 0 {
		return "", err
	}
	rows := make(map[uuid.UUID]struct{ ID uuid.UUID }, len(groups))
	for id, members := range groups {
		if id != members[0] {
			rows[id] = struct{ ID uuid.UUID }{members[0]}
		}
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return "", fmt.Errorf("encode membership: %w", err)
	}
	return deviceSQL(params.add(string(data)) + "::jsonb"), nil
}

func (d deviceSQL) field(id, key, cast, fallback string) string {
	if d == "" {
		return fallback
	}
	return "COALESCE((" + string(d) + " -> " + id + "::text ->> '" + key + "')::" + cast + ", " + fallback + ")"
}

func (d deviceSQL) id(id string) string { return d.field(id, "ID", "uuid", id) }

func (d deviceSQL) selectRows(where string) string {
	if d == "" {
		return where
	}
	// State and missing information describe the device. Address-specific
	// predicates (network, search, tags, ports, etc.) still match any member.
	where = strings.NewReplacer("h.device_id", d.id("h.id"),
		filterColStatus, d.field("h.id", "Status", "text", filterColStatus),
		filterColDeviceType, d.sort(filterColDeviceType),
		filterColFirstSeen, d.sort(filterColFirstSeen),
		filterColLastSeen, d.sort(filterColLastSeen),
		filterColKnowledgeScore, d.sort("h.knowledge_score"),
		"h.device_type_source", "NULLIF("+d.field("h.id", "Source", "text", "h.device_type_source")+",'')",
		"h.device_type_confidence", d.sort("h.device_type_confidence"),
		missingMACSQL, "NOT "+d.field("h.id", "HasMAC", "boolean", "h.mac_address IS NOT NULL"),
		"h.last_port_scan_at", d.field("h.id", "LastScan", "timestamptz", "h.last_port_scan_at")).Replace(where)
	return appendWhere(where, "h.id = "+d.id("h.id"))
}

func (d deviceSQL) sort(column string) string {
	if d == "" {
		return column
	}
	switch column {
	case filterColStatus:
		return d.field("h.id", "Status", "text", column)
	case filterColDeviceType:
		return d.field("h.id", "Type", "text", column)
	case "h.device_type_confidence":
		return d.field("h.id", "Confidence", "int", column)
	case filterColFirstSeen:
		return d.field("h.id", "First", "timestamptz", column)
	case filterColLastSeen:
		return d.field("h.id", "Last", "timestamptz", column)
	case "h.last_port_scan_at":
		return d.field("h.id", "LastScan", "timestamptz", column)
	case "h.knowledge_score":
		return d.field("h.id", "Score", "int", column)
	case listHostOpenPortsSQL:
		return d.field("h.id", "Open", "bigint", column)
	case listHostScanCountSQL:
		return d.field("h.id", "Scans", "bigint", column)
	}
	return column
}

func (db *DB) deviceSelection(ctx context.Context, params *sqlArgs, where string) (deviceSQL, string, error) {
	index, err := db.devicesFor(ctx)
	if err != nil {
		return "", where, err
	}
	d, err := index.bind(params)
	return d, d.selectRows(where), err
}

// ListAddressCount includes every address selected by ListHosts or
// ListHostNames, including members outside the matching network.
func (v *InventoryRead) ListAddressCount(total int64) int64 {
	if v == nil || total == 0 {
		return total
	}
	return total + v.extraAddresses
}

func (v *InventoryRead) deviceChoice(d *Device) identity.DeviceView {
	if d.choice != nil {
		return *d.choice
	}
	for i, h := range d.Members {
		d.choices[i].Result = v.hosts[h.ID]
	}
	choice := (&identity.Resolver{Products: v.catalog.Products}).Device(d.choices)
	d.choice = &choice
	return choice
}

// AddressIdentity is the original resolution. In particular its decision
// IDs are the only ones an edit to this address can supersede.
func (v *InventoryRead) AddressIdentity(id uuid.UUID) identity.HostIdentity {
	return v.hosts[id].Identity
}

// DeviceIdentity substitutes only display answers. Address-scoped software,
// edits, and the planner continue to use the selected host. Only whether an
// OS scan makes sense depends on the joined addresses too (noOSScan).
func (v *InventoryRead) DeviceIdentity(h *Host, local identity.HostIdentity) identity.HostIdentity {
	if v == nil || h.Device == nil {
		return local
	}
	d := h.Device
	return v.deviceChoice(d).Display(d.choices, local)
}
