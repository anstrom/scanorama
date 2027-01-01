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

	"github.com/anstrom/scanorama/internal/capability"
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
	facts := o.Facts
	if o.Declined {
		// An empty collected exchange records an unusable reply without changing the
		// listener's open/closed history or replacing a previous answer.
		facts = []capability.StoredFact{}
	}
	data, err := json.Marshal(facts)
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
	// nmap, not proof that the reply came from that device. The lock
	// and pre-exchange snapshot also reject A -> B -> A during collection.
	owner, origin, held, err := lockEvidenceOwner(ctx, tx, o.HostID, addr,
		EvidenceRead{Snapshot: o.Snapshot, ObservedAt: o.ObservedAt})
	if err != nil || !held {
		return false, err
	}
	transport := o.Target.Protocol
	var observation uuid.UUID
	err = tx.QueryRowContext(ctx, `INSERT INTO identity_observations
		(host_id,address,observed_at,port,transport,state,source,evidence,network_scope,observed_mac,probe_state,period)
		SELECT id,origin.address,origin.observed_at,$3,$4,'collected',$5,$6,NULLIF($7::uuid,$8::uuid),
			NULLIF($9,'')::macaddr,$10,origin.period
		FROM hosts, (SELECT ($2::evidence_origin).*) origin
		WHERE id=$1 AND (is_vip OR mac_address IS NULL OR mac_address=NULLIF($9,'')::macaddr)
		AND NOT EXISTS (SELECT 1 FROM identity_observations old
			WHERE old.host_id=$1 AND old.address=origin.address AND old.state='collected' AND old.period=origin.period
			AND old.observed_at=origin.observed_at AND old.port=$3 AND old.transport=$4 AND old.source=$5
			AND old.network_scope IS NOT DISTINCT FROM NULLIF($7::uuid,$8::uuid))
		RETURNING id`, owner, origin, o.Target.Endpoint.Port(), transport, o.Source, string(data),
		o.NetworkID, uuid.Nil, o.Target.MAC, o.Target.State).Scan(&observation)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("save plugin observation", err)
	}
	var changed bool
	window := newEvidenceWindow(time.Now(), r.Policy)
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (`+currentPluginSQL+`) current WHERE id=$4)`,
		pq.Array([]uuid.UUID{owner}), window.since, window.until, observation).Scan(&changed)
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
// port, and one lookup can return two models. Keep all claims from the latest
// batch together, including conflicts.
func currentPluginQuery(scope string) string {
	return `
SELECT latest.* FROM (
	SELECT rank() OVER (
		PARTITION BY o.host_id,o.address,o.source,o.transport,o.port,o.virtual_host
		ORDER BY o.period DESC NULLS LAST, o.observed_at DESC,
			CASE WHEN o.source NOT IN ('mdns.service','mdns.device') THEN o.id END DESC
	) AS freshness,
		o.id,o.host_id,o.address,o.source,o.network_scope,o.transport,o.port,o.observed_at,
		o.evidence,o.observed_mac,o.probe_state,o.period,
		CASE WHEN o.source='mdns.service' THEN right(split_part(o.virtual_host,':',1),3)
			WHEN o.source='mdns.device' THEN 'tcp'
			ELSE o.transport END AS evidence_transport,
		CASE WHEN o.source='mdns.service' THEN substring(o.virtual_host FROM ':([0-9]{1,5})$')::int
			WHEN o.source='mdns.device' THEN substring(jsonb_path_query_first(o.evidence,
				'$[*] ? (@.Source == "mdns.device.port")')->>'Value' FROM '^[0-9]{1,5}$')::int
			ELSE o.port END AS evidence_port
	FROM identity_observations o
	WHERE ` + scope + ` AND o.observed_at > $2 AND o.observed_at <= $3
		AND ((o.state='collected' AND (o.port=0 OR o.evidence <> '[]'::jsonb))
			OR (o.state='listed' AND o.source='mdns.types'))
) latest JOIN hosts ON hosts.id=latest.host_id
JOIN address_periods held ON held.ip_address=hosts.ip_address
WHERE latest.freshness=1 AND ` + latestObservation("latest.evidence_transport", "latest.evidence_port").
		inPeriod("held.period").eligible()
}

var currentPluginSQL = currentPluginQuery("o.host_id=ANY($1::uuid[])")

// CurrentPluginObservations reads a consistent batch for lists and details.
// Neither this read nor offline recognition can renew an observation.
func (r *IdentityRepository) CurrentPluginObservations(ctx context.Context, ids []uuid.UUID) (
	map[uuid.UUID][]probe.Observation, error,
) {
	return currentPluginObservations(ctx, r.database, ids, newEvidenceWindow(time.Now(), r.Policy))
}

// Share the page transaction and cutoff with inventory decisions.
func currentPluginObservations(ctx context.Context, q rowsQueryer,
	ids []uuid.UUID, window evidenceWindow,
) (map[uuid.UUID][]probe.Observation, error) {
	if len(ids) == 0 {
		return make(map[uuid.UUID][]probe.Observation), nil
	}
	return readObservations(ctx, q, pq.Array(ids), window, currentPluginSQL, nil)
}

// Only the host display consumes the DNS-SD listing. Read it in the same
// snapshot, subject to the same ownership and age checks as other replies.
func readObservations(ctx context.Context, q rowsQueryer, ids any, window evidenceWindow, query string,
	display map[uuid.UUID]HostPlatform,
) (map[uuid.UUID][]probe.Observation, error) {
	out := make(map[uuid.UUID][]probe.Observation)
	rows, err := q.QueryContext(ctx, `SELECT host_id,host(address),port,transport,source,network_scope,
		observed_at,evidence,coalesce(observed_mac::text,''),probe_state FROM (`+query+`) current
		ORDER BY host_id,source,network_scope,transport,port`,
		ids, window.since, window.until)
	if err != nil {
		return nil, sanitizeDBError("read plugin observations", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var o probe.Observation
		var addr string
		var port uint16
		var data []byte
		if err = rows.Scan(&o.HostID, &addr, &port, &o.Target.Protocol, &o.Source, &o.NetworkID, &o.ObservedAt,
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
		if o.Source == mdnsTypesSource {
			if display != nil {
				item := display[o.HostID]
				item.UnrecognizedMDNSTypes = listedTypes(o.Facts)
				display[o.HostID] = item
			}
			continue
		}
		// A parser revision removed from the registry remains audit data only, and a
		// device's mDNS name (mdnsNameSource) is read by currentMDNSName.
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
