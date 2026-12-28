package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/structured"
)

var _ probe.Writer = (*IdentityRepository)(nil)

// WriteObservation appends a whole reply, never a service banner or a
// recognition decision. A stale delivery can remain in history without
// changing the current projection.
func (r *IdentityRepository) WriteObservation(ctx context.Context, o probe.Observation) (bool, error) {
	if !o.Valid() || o.Snapshot == "" || o.ObservedAt.After(time.Now()) {
		return false, ErrInvalidIdentity
	}
	data, err := json.Marshal(o.Facts)
	if err != nil {
		return false, ErrInvalidIdentity
	}
	tx, err := r.database.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, sanitizeDBError("begin plugin observation", err)
	}
	defer func() { _ = tx.Rollback() }()
	addr := o.Target.Endpoint.Addr().String()
	// Pass NULL as the seen MAC. The target's MAC is from inventory or
	// nmap, not proof that the UDP reply came from that device. The lock
	// and pre-exchange snapshot also reject A -> B -> A during collection.
	var owner uuid.UUID
	err = tx.QueryRowContext(ctx, `SELECT owner FROM scan_write_owner($1,$2,$3,NULL)`,
		addr, o.Snapshot, o.HostID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("lock plugin observation owner", err)
	}
	transport := ""
	if o.Target.Endpoint.Port() != 0 {
		transport = "udp"
	}
	var observation uuid.UUID
	err = tx.QueryRowContext(ctx, `INSERT INTO identity_observations
		(host_id,address,observed_at,port,transport,state,source,evidence,network_scope,observed_mac,probe_state)
		SELECT id,ip_address,$3,$4,$5,'collected',$6,$7,NULLIF($8::uuid,$9::uuid),NULLIF($10,'')::macaddr,$11
		FROM hosts WHERE id=$1 AND ip_address=$2 AND NOT ip_vacated
		AND (is_vip OR mac_address IS NULL OR mac_address=NULLIF($10,'')::macaddr)
		AND NOT EXISTS (SELECT 1 FROM identity_observations old
			WHERE old.host_id=$1 AND old.address=$2 AND old.state='collected'
			AND old.observed_at=$3 AND old.port=$4 AND old.transport=$5 AND old.source=$6
			AND old.network_scope IS NOT DISTINCT FROM NULLIF($8::uuid,$9::uuid))
		RETURNING id`, owner, addr, o.ObservedAt.UTC().Truncate(time.Microsecond), o.Target.Endpoint.Port(),
		transport, o.Source, string(data), o.NetworkID, uuid.Nil, o.Target.MAC, o.Target.State).Scan(&observation)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("save plugin observation", err)
	}
	now := time.Now()
	var changed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (`+currentPluginSQL+`) current WHERE id=$4)`,
		pq.Array([]uuid.UUID{owner}), now.Add(-r.Policy.ObservationWindow()), now, observation).Scan(&changed)
	if err != nil {
		return false, sanitizeDBError("project plugin observation", err)
	}
	if err = tx.Commit(); err != nil {
		return false, sanitizeDBError("commit plugin observation", err)
	}
	return changed, nil
}

// Rank whole replies per source and endpoint before checking ownership. A
// mismatched replacement must never make an older reply current again.
// DNS-SD can advertise multiple instances of the same service on the same
// port. Keep all claims from the latest batch together, including conflicts.
const currentPluginSQL = `
SELECT latest.* FROM (
	SELECT rank() OVER (
		PARTITION BY o.host_id,o.address,o.source,o.transport,o.port,o.virtual_host
		ORDER BY o.observed_at DESC, CASE WHEN o.source <> 'mdns.service' THEN o.id END DESC
	) AS freshness,
		o.id,o.host_id,o.address,o.source,o.network_scope,o.transport,o.port,o.observed_at,
		o.evidence,o.observed_mac,o.probe_state
	FROM identity_observations o
	WHERE o.host_id=ANY($1::uuid[]) AND o.state='collected' AND o.observed_at > $2 AND o.observed_at <= $3
) latest JOIN hosts ON hosts.id=latest.host_id AND hosts.ip_address=latest.address
WHERE latest.freshness=1 AND NOT hosts.ip_vacated AND (` + noMACConflictSQL + `)
AND (hosts.is_vip OR latest.observed_mac IS NULL OR hosts.mac_address IS NULL
	OR latest.observed_mac=hosts.mac_address)
AND NOT EXISTS (SELECT 1 FROM identity_observations retired
	WHERE retired.host_id=latest.host_id AND retired.address=latest.address
	AND retired.observed_at>=latest.observed_at
	AND (retired.state='retired' OR (retired.state='closed' AND retired.virtual_host=''
		AND retired.port=latest.port AND retired.transport=latest.transport)))
AND NOT EXISTS (SELECT 1 FROM identity_port_closures c
	WHERE c.host_id=latest.host_id AND c.address=latest.address AND c.port=latest.port
	AND c.transport=latest.transport AND c.observed_at>=latest.observed_at)`

// CurrentPluginObservations reads a consistent batch for lists and details.
// Neither this read nor offline recognition can renew an observation.
func (r *IdentityRepository) CurrentPluginObservations(ctx context.Context, ids []uuid.UUID) (
	map[uuid.UUID][]probe.Observation, error,
) {
	return r.currentPluginObservations(ctx, r.database, ids, time.Now())
}

// Share the page transaction and cutoff with inventory decisions.
func (r *IdentityRepository) currentPluginObservations(ctx context.Context, q rowsQueryer,
	ids []uuid.UUID, now time.Time,
) (map[uuid.UUID][]probe.Observation, error) {
	out := make(map[uuid.UUID][]probe.Observation)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT host_id,host(address),port,source,network_scope,
		observed_at,evidence,coalesce(observed_mac::text,''),probe_state FROM (`+currentPluginSQL+`) current
		ORDER BY host_id,source,network_scope,transport,port`,
		pq.Array(ids), now.Add(-r.Policy.ObservationWindow()), now)
	if err != nil {
		return nil, sanitizeDBError("read plugin observations", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var o probe.Observation
		var addr string
		var port uint16
		var data []byte
		if err = rows.Scan(&o.HostID, &addr, &port, &o.Source, &o.NetworkID, &o.ObservedAt,
			&data, &o.Target.MAC, &o.Target.State); err != nil {
			return nil, sanitizeDBError("scan plugin observation", err)
		}
		ip, err := netip.ParseAddr(addr)
		if err != nil {
			return nil, ErrInvalidIdentity
		}
		o.Target.Endpoint = netip.AddrPortFrom(ip, port)
		o.ObservedAt = o.ObservedAt.UTC()
		if err = json.Unmarshal(data, &o.Facts); err != nil {
			return nil, ErrInvalidIdentity
		}
		// A parser revision removed from the registry remains audit data only.
		if o.Valid() {
			out[o.HostID] = append(out[o.HostID], o)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, sanitizeDBError("iterate plugin observations", err)
	}
	return out, nil
}

// Keep each reply intact. A missing field cannot come from another endpoint.
func structuredReplies(observations []probe.Observation) []structured.Reply {
	var replies []structured.Reply
	for i := range observations {
		o := &observations[i]
		if reply, ok := structured.FromFacts(o.Source, o.Facts); ok {
			replies = append(replies, reply)
		}
	}
	return projectMDNS(replies)
}
