package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

type hostTextMatches struct {
	search, vendor []uuid.UUID
}

func appendTextMatches(condition string, args []any, ids []uuid.UUID) (where string, values []any) {
	if len(ids) == 0 {
		return condition, args
	}
	args = append(args, pq.Array(ids))
	return fmt.Sprintf("(%s OR h.id = ANY($%d::uuid[]))", condition, len(args)), args
}

type hostTextSearch struct {
	search, vendor string
	addressesOnly  bool
}

func (q hostTextSearch) reportedNames(ctx context.Context, v *InventoryRead) ([]uuid.UUID, error) {
	if q.search == "" {
		return nil, nil
	}
	window := v.repo.database.evidenceWindow(v.at)
	replies, err := readObservations(ctx, v.tx, nil, window, currentDeviceNameSQL, nil)
	if err != nil {
		return nil, err
	}
	names := make(map[uuid.UUID]DeviceReportedName)
	var ids []uuid.UUID
	for id, batch := range replies {
		name := deviceReportedName(batch)
		if strings.Contains(strings.ToLower(name.Name), q.search) {
			names[id] = name
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var hosts []struct {
		ID       uuid.UUID
		MDNSName *string `db:"mdns_name"`
	}
	err = v.tx.SelectContext(ctx, &hosts, "SELECT id, mdns_name FROM hosts WHERE id = ANY($1::uuid[])", pq.Array(ids))
	if err != nil {
		return nil, sanitizeDBError("read mDNS names of reporting hosts", err)
	}
	ids = ids[:0]
	for _, host := range hosts {
		if !names[host.ID].DuplicatesMDNS(host.MDNSName) {
			ids = append(ids, host.ID)
		}
	}
	return ids, nil
}

// Add matches for the display facts resolved in Go to the SQL filters before
// counting or paging. Search, vendor filtering and bulk selection share them.
func (r *HostRepository) searchTextMatches(ctx context.Context, f *HostFilters) (hostTextMatches, error) {
	if f.Search == "" && f.Vendor == "" {
		return hostTextMatches{}, nil
	}
	v := r.db.inventory(ctx)
	q := hostTextSearch{strings.ToLower(f.Search), strings.ToLower(f.Vendor), f.AddressesOnly}
	if matches, ok := v.textMatches[q]; ok {
		return matches, nil
	}
	names, err := q.reportedNames(ctx, v)
	if err != nil {
		return hostTextMatches{}, err
	}
	if !f.AddressesOnly {
		if _, err := r.db.devicesFor(ctx); err != nil {
			return hostTextMatches{}, err
		}
	}
	matches, err := q.hardwareMatches(ctx, v, names)
	if err != nil {
		return hostTextMatches{}, err
	}
	if v.textMatches == nil {
		v.textMatches = make(map[hostTextSearch]hostTextMatches)
	}
	v.textMatches[q] = matches
	return matches, nil
}

func (q hostTextSearch) hardwareMatches(
	ctx context.Context, v *InventoryRead, names []uuid.UUID,
) (hostTextMatches, error) {
	// Reuse the Product filter's inventory resolver. Membership can include
	// other products on this device; search reads the shown hardware instead.
	ids, err := v.resolveHardwareSearch(ctx, q.addressesOnly)
	if err != nil {
		return hostTextMatches{}, fmt.Errorf("read products for host search: %w", err)
	}
	matches := hostTextMatches{search: names}
	for _, id := range ids {
		shown := v.hosts[id].Identity.Hardware.Shown
		if d := v.devices[id]; !q.addressesOnly && d != nil {
			if d.summary.ID != id {
				continue
			}
			choice := v.deviceChoice(d)
			shown = d.choices[choice.Hardware].Result.Identity.Hardware.Shown
		}
		if shown == nil {
			continue
		}
		maker := ""
		if product := shown.CatalogProductID(); product != "" {
			p, ok := v.catalog.Products(product)
			if ok && p.Kind == productcatalog.Hardware {
				maker = strings.ToLower(p.Vendor)
			}
		}
		label := strings.ToLower(shown.Label)
		if q.search != "" && (strings.Contains(label, q.search) || strings.Contains(maker, q.search)) {
			matches.search = append(matches.search, id)
		}
		if q.vendor != "" && strings.Contains(maker, q.vendor) {
			matches.vendor = append(matches.vendor, id)
		}
	}
	return matches, nil
}

// A host without a saved vendor, decision or any resolver evidence has no
// hardware label or maker to search. Keep this prefilter broad: presence here
// does not establish ownership, freshness or what the resolver will show.
const hardwareSearchCandidates = `
	SELECT h.id FROM hosts h
	WHERE NULLIF(h.vendor, '') IS NOT NULL
	   OR EXISTS (SELECT FROM identity_decisions d WHERE d.host_id=h.id AND d.kind='hardware')
	   OR EXISTS (SELECT FROM identity_observations o WHERE o.host_id=h.id)
	   OR EXISTS (SELECT FROM reverse_name_observations n WHERE n.ip_address=h.ip_address)
	   OR EXISTS (SELECT FROM adapter_sightings a WHERE a.host_id=h.id)
	   OR EXISTS (SELECT FROM host_snmp_data s WHERE s.host_id=h.id)
	   OR EXISTS (SELECT FROM certificates c WHERE c.host_id=h.id)
	   OR EXISTS (SELECT FROM port_banners b WHERE b.host_id=h.id)
	   OR EXISTS (SELECT FROM address_ports p WHERE p.ip_address=h.ip_address)
	   OR EXISTS (SELECT FROM port_scans p WHERE p.host_id=h.id)
	   OR EXISTS (SELECT FROM retained_service_scans p WHERE p.host_id=h.id)
`

func (v *InventoryRead) resolveHardwareSearch(ctx context.Context, addressesOnly bool) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	if err := v.tx.SelectContext(ctx, &ids, hardwareSearchCandidates); err != nil {
		return nil, sanitizeDBError("list hosts with hardware evidence", err)
	}
	if !addressesOnly {
		// An address with no evidence can still represent a device with a
		// shown product. Resolve its peers before asking for the device label.
		ids = v.groups.expand(ids)
	}
	if err := v.resolve(ctx, ids); err != nil {
		return nil, err
	}
	return ids, nil
}
