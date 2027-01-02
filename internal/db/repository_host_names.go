// Package db — the names other tables hold for a page of hosts.
package db

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/hostname"
	"github.com/anstrom/scanorama/internal/structured"
)

// attachNames loads the names other tables hold for the hosts, one query per
// table, so that lists resolve the same display name as the host detail.
func attachNames(ctx context.Context, q rowsQueryer, hosts []*Host, window evidenceWindow) error {
	if len(hosts) == 0 {
		return nil
	}
	index := indexHosts(hosts)
	for _, attach := range []func(context.Context, rowsQueryer, hostIndex) error{
		attachDNSZoneNames, attachSNMPNames, attachCertDNSNames, attachPTRNames,
	} {
		if err := attach(ctx, q, index); err != nil {
			return err
		}
	}
	return attachDeviceReportedNames(ctx, q, index, window)
}

// DeviceReportedName is an eligible name and the source and time of its reply.
type DeviceReportedName struct {
	Name, Source string
	ObservedAt   time.Time
}

// DuplicatesMDNS reports whether mDNS already supplies this device name.
func (n DeviceReportedName) DuplicatesMDNS(mdns *string) bool {
	if mdns == nil || !strings.HasSuffix(strings.ToLower(strings.TrimSpace(*mdns)), ".local") {
		return false
	}
	key := func(name string) string {
		return strings.TrimSuffix(hostname.StripMDNSSuffix(strings.TrimSpace(name)), ".")
	}
	return strings.EqualFold(key(*mdns), key(n.Name))
}

var currentDeviceNameSQL = currentPluginQuery(
	"($1::uuid[] IS NULL OR o.host_id=ANY($1::uuid[])) AND o.source IN ('"+
		capability.CastInfo+"','"+capability.AirPlayInfo+"')",
) + " AND NOT hosts.is_vip AND (hosts.kubernetes_role IN ('" +
	clusterAddress + "','" + serviceAddress + "')) IS NOT TRUE"

func attachDeviceReportedNames(ctx context.Context, q rowsQueryer, hosts hostIndex, window evidenceWindow) error {
	replies, err := readObservations(ctx, q, hosts.ids, window, currentDeviceNameSQL, nil)
	if err != nil {
		return err
	}
	for id, batch := range replies {
		if h := hosts.byID[id]; h != nil && !h.IsVIP {
			h.DeviceReportedName = deviceReportedName(batch)
		}
	}
	return nil
}

func deviceReportedName(batch []probe.Observation) DeviceReportedName {
	var name DeviceReportedName
	for i := range batch {
		o := &batch[i]
		if !capability.ReportsDeviceInformation(o.Source) {
			continue
		}
		reply, ok := structured.FromFacts(o.Source, o.Facts)
		if !ok || reply.Fields["name"] == "" {
			continue
		}
		text := strings.TrimSpace(reply.Fields["name"])
		if name.Name != "" && !strings.EqualFold(name.Name, text) {
			return DeviceReportedName{}
		}
		if o.ObservedAt.After(name.ObservedAt) {
			name = DeviceReportedName{Name: text, Source: o.Source, ObservedAt: o.ObservedAt}
		}
	}
	return name
}

// attachPTRNames loads, in one query, the names in each host's stored PTR
// records and sets them on the hosts, in the order of ListDNSRecords.
func attachPTRNames(ctx context.Context, q rowsQueryer, hosts hostIndex) error {
	rows, err := q.QueryContext(ctx, `
		SELECT host_id, value
		FROM host_dns_records
		WHERE host_id = ANY($1::uuid[]) AND record_type = 'PTR' AND value <> ''
		ORDER BY host_id, value`, hosts.ids)
	if err != nil {
		return sanitizeDBError("host ptr names lookup", err)
	}
	defer rows.Close() //nolint:errcheck

	for rows.Next() {
		var hostID uuid.UUID
		var name string
		if err := rows.Scan(&hostID, &name); err != nil {
			return sanitizeDBError("scan host ptr name", err)
		}
		if h, ok := hosts.byID[hostID]; ok {
			h.PTRNames = append(h.PTRNames, name)
		}
	}
	if err := rows.Err(); err != nil {
		return sanitizeDBError("iterate host ptr names", err)
	}
	return nil
}
