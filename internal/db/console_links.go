package db

import (
	"context"

	"github.com/google/uuid"
)

// LinkedHost is a separate inventory row with its own identity and name.
type LinkedHost struct {
	ID        uuid.UUID
	IPAddress string
}

// Rank whole console replies before looking for pairs. A newer reply that
// omits an interface must retire that link. Check both networks again since
// either can have been removed after the observation was stored.
var interfacePairsSQL = `
WITH replies AS (` + currentPluginQuery("o.source='ubiquiti.discovery' AND o.state='collected'") + `)
	SELECT DISTINCT reporter.id AS reporter_id, peer.id AS peer_id, r.observed_at
	FROM replies r
	JOIN hosts reporter ON reporter.id=r.host_id
	CROSS JOIN LATERAL jsonb_array_elements(r.evidence) fact
	CROSS JOIN LATERAL jsonb_each_text(fact->'Interfaces') pair
	JOIN hosts peer ON peer.ip_address=pair.key::inet AND peer.mac_address::text=pair.value
	JOIN address_periods held ON held.ip_address=peer.ip_address AND held.changed_at<=r.observed_at
	WHERE ($1::uuid IS NULL OR reporter.id=$1 OR peer.id=$1) AND reporter.id<>peer.id
		AND fact->>'Source'='ubiquiti.discovery.mac' AND fact->>'ParserRef'='ubiquiti.discovery.v1'
		AND (reporter.mac_address IS NULL OR reporter.mac_address::text=fact->>'Value')
		AND NOT EXISTS (SELECT 1 FROM hosts h WHERE h.id IN (reporter.id,peer.id) AND NOT (` + deviceEligible + `))
		AND NOT EXISTS (SELECT 1 FROM host_mac_conflicts c WHERE c.host_id=peer.id)
		AND EXISTS (SELECT 1 FROM networks WHERE reporter.ip_address <<= cidr)
		AND EXISTS (SELECT 1 FROM networks WHERE peer.ip_address <<= cidr)`

var consoleLinksSQL = `
WITH pairs AS (` + interfacePairsSQL + `),
links AS (
 SELECT DISTINCT CASE WHEN reporter_id=$1 THEN peer_id ELSE reporter_id END AS id
 FROM pairs
)
SELECT hosts.id,host(hosts.ip_address) FROM links JOIN hosts USING (id) ORDER BY hosts.ip_address`

// LinkedHosts returns direct links in either direction. A reported address
// alone cannot establish a link. Its current owner must corroborate the MAC.
func (r *IdentityRepository) LinkedHosts(ctx context.Context, id uuid.UUID) ([]LinkedHost, error) {
	window := newEvidenceWindow(InventoryTime(ctx), r.Policy)
	rows, err := r.database.QueryContext(ctx, consoleLinksSQL, id, window.since, window.until)
	if err != nil {
		return nil, sanitizeDBError("read linked hosts", err)
	}
	defer closeRows(rows)
	var links []LinkedHost
	for rows.Next() {
		var link LinkedHost
		if err := rows.Scan(&link.ID, &link.IPAddress); err != nil {
			return nil, sanitizeDBError("scan linked host", err)
		}
		links = append(links, link)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("iterate linked hosts", err)
	}
	return links, nil
}
