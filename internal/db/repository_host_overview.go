// Package db — host queries behind the landing page: the address map and the
// list of recent changes.
package db

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Kinds of host change returned by ListHostChanges.
const (
	HostChangeNew      = "new"
	HostChangeGone     = "gone"
	HostChangeReturned = "returned"
)

// AddressHost is the part of a host the address map needs to place it.
type AddressHost struct {
	ID        uuid.UUID
	IPAddress string
	Status    string
	FirstSeen time.Time
	// Vacated is true when another host has taken over the address.
	Vacated bool
}

// HostChange is one host that was found, went away or came back.
type HostChange struct {
	Kind   string
	At     time.Time
	HostID uuid.UUID
	// AwaySince is when a returned host had been marked gone; nil otherwise,
	// and nil when that was never recorded.
	AwaySince *time.Time
}

// HostChanges is a page of the most recent changes with the full counts.
type HostChanges struct {
	Changes       []HostChange
	NewCount      int
	GoneCount     int
	ReturnedCount int
}

// ListAddressHosts returns the address and state of every host.
func (r *HostRepository) ListAddressHosts(ctx context.Context) ([]AddressHost, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, host(ip_address), COALESCE(status, 'unknown'),
		       COALESCE(first_seen, 'epoch'::timestamptz), ip_vacated
		FROM hosts
		ORDER BY ip_address, id`)
	if err != nil {
		return nil, sanitizeDBError("list host addresses", err)
	}
	defer func() { _ = rows.Close() }()

	hosts := make([]AddressHost, 0)
	for rows.Next() {
		var h AddressHost
		if err := rows.Scan(&h.ID, &h.IPAddress, &h.Status, &h.FirstSeen, &h.Vacated); err != nil {
			return nil, sanitizeDBError("scan host address", err)
		}
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list host addresses", err)
	}
	return hosts, nil
}

// ListHostIdentities returns the hosts with the given IDs in no particular
// order, with only what names and describes them set: address, custom, mDNS,
// SNMP and DNS names, vendor and device type.
func (r *HostRepository) ListHostIdentities(ctx context.Context, ids []uuid.UUID) ([]*Host, error) {
	hosts := make([]*Host, 0, len(ids))
	if len(ids) == 0 {
		return hosts, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, ip_address, hostname, custom_name, mdns_name, vendor, device_type, last_seen
		FROM hosts
		WHERE id = ANY($1::uuid[])`, pq.Array(ids))
	if err != nil {
		return nil, sanitizeDBError("list host identities", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		h := &Host{}
		if err := rows.Scan(&h.ID, &h.IPAddress, &h.Hostname, &h.CustomName, &h.MDNSName,
			&h.Vendor, &h.DeviceType, &h.LastSeen); err != nil {
			return nil, sanitizeDBError("scan host identity", err)
		}
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list host identities", err)
	}

	for _, attach := range []func(context.Context, []*Host) error{
		r.attachDNSZoneNames, r.attachSNMPNames, r.attachCertDNSNames,
	} {
		if err := attach(ctx, hosts); err != nil {
			return nil, err
		}
	}
	return hosts, nil
}

// listHostChangesQuery finds each host's change after $1. A host counts once,
// by the state it is in now: one that was found and then lost is gone, not
// new. status_changed_at is kept by the track_host_status_change trigger.
// The window counts are taken before LIMIT, so they cover every change.
const listHostChangesQuery = `
	WITH changes AS (
		SELECT h.id, 'new' AS kind, h.first_seen AS at, NULL::timestamptz AS away_since
		FROM hosts h
		WHERE h.first_seen > $1 AND h.status <> 'gone'
		UNION ALL
		SELECT h.id, 'gone', h.status_changed_at, NULL
		FROM hosts h
		WHERE h.status = 'gone' AND h.status_changed_at > $1
		UNION ALL
		SELECT h.id, 'returned', back.changed_at, away.changed_at
		FROM hosts h
		JOIN LATERAL (
			SELECT changed_at FROM host_status_events
			WHERE host_id = h.id AND from_status = 'gone' AND changed_at > $1
			ORDER BY changed_at DESC LIMIT 1
		) back ON true
		LEFT JOIN LATERAL (
			SELECT changed_at FROM host_status_events
			WHERE host_id = h.id AND to_status = 'gone' AND changed_at < back.changed_at
			ORDER BY changed_at DESC LIMIT 1
		) away ON true
		WHERE h.status = 'up' AND h.first_seen <= $1
	)
	SELECT id, kind, at, away_since,
	       COUNT(*) FILTER (WHERE kind = 'new') OVER (),
	       COUNT(*) FILTER (WHERE kind = 'gone') OVER (),
	       COUNT(*) FILTER (WHERE kind = 'returned') OVER ()
	FROM changes
	ORDER BY at DESC, id
	LIMIT $2`

// ListHostChanges returns up to limit of the hosts found, lost or back after
// since, newest first, and how many there are of each. limit must be positive.
func (r *HostRepository) ListHostChanges(ctx context.Context, since time.Time, limit int) (*HostChanges, error) {
	rows, err := r.db.QueryContext(ctx, listHostChangesQuery, since, limit)
	if err != nil {
		return nil, sanitizeDBError("list host changes", err)
	}
	defer func() { _ = rows.Close() }()

	out := &HostChanges{Changes: make([]HostChange, 0)}
	for rows.Next() {
		var c HostChange
		var away sql.NullTime
		if err := rows.Scan(&c.HostID, &c.Kind, &c.At, &away,
			&out.NewCount, &out.GoneCount, &out.ReturnedCount); err != nil {
			return nil, sanitizeDBError("scan host change", err)
		}
		if away.Valid {
			c.AwaySince = &away.Time
		}
		out.Changes = append(out.Changes, c)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list host changes", err)
	}
	return out, nil
}
