package db

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/capability"
)

// MDNSInfo holds the non-empty observations from one mDNS lookup.
type MDNSInfo struct {
	Name, Model, OSXVersion, OSVersion string
	ServicePort                        uint16
	// Conflict holds all distinct model claims when the host gave more
	// than one. Model is empty until the resolver compares their products.
	Conflict []string
	// Snapshot is the ownership boundary before this batch of lookups, and
	// ObservedAt when the lookup began. Without both neither the name nor the model
	// is evidence.
	Snapshot   string
	ObservedAt time.Time
}

// mdnsNameSource is the source of the observations of a host's mDNS name. It is no
// registered capability: a name is read by currentMDNSName.
const mdnsNameSource = "mdns.name"

// currentMDNSName is a lateral join for a query of hosts with the arguments of
// evidenceAt.eligible. mdns.name is the latest name the host gave at its address, read
// at mdns.observed_at. Both are NULL when it is not eligible. hosts.mdns_name is only for
// display. UpdateMDNSInfo writes mdns.name without a port, so no port closure is checked.
var currentMDNSName = currentMDNSNameInPeriod("")

func currentMDNSNameInPeriod(heldPeriod string) string {
	elig := latestObservation("", "")
	if heldPeriod != "" {
		elig = elig.inPeriod(heldPeriod)
	}
	return `LEFT JOIN LATERAL (
		SELECT latest.name, latest.observed_at FROM (
			SELECT o.evidence->0->>'Value' AS name, o.address, o.observed_mac, o.observed_at, o.period
			FROM identity_observations o
			WHERE o.host_id = hosts.id AND o.address = hosts.ip_address AND o.state = 'collected'
			  AND o.source = '` + mdnsNameSource + `' AND o.observed_at <= $3
			ORDER BY o.period DESC NULLS LAST, o.observed_at DESC, o.id DESC LIMIT 1
		) latest
		WHERE ` + elig.eligible() + `
	) mdns ON true`
}

// laterMDNSReply holds in UpdateMDNSInfo when a reply of the source that was read
// after this one is stored for the same period of the address, or this one's time is
// unknown and any is.
func laterMDNSReply(source string) string {
	return `EXISTS (SELECT 1 FROM held JOIN identity_observations o ON o.host_id = held.id
			JOIN hosts h ON h.id = held.id
			WHERE o.state = 'collected' AND o.source = '` + source + `' AND o.address = h.ip_address
			  AND o.period = address_period(h.ip_address)
			  AND (o.observed_at <= (held.origin).observed_at) IS NOT TRUE)`
}

// Empty reports whether the lookup returned no observations.
func (i *MDNSInfo) Empty() bool {
	return i.Name == "" && i.Model == "" && i.OSXVersion == "" && len(i.Conflict) == 0
}

// models returns the claims of the lookup about the host's model.
func (i *MDNSInfo) models() []string {
	if len(i.Conflict) > 0 {
		return i.Conflict
	}
	if i.Model != "" {
		return []string{i.Model}
	}
	return []string{}
}

// MDNSSnapshot guards against moves away and back while the lookup is in flight.
func (r *HostRepository) MDNSSnapshot(ctx context.Context) (string, error) {
	return r.ScanSnapshot(ctx)
}

// UpdateMDNSInfo saves the answer of an mDNS lookup of ip. A partial one keeps
// the fields observed before. Models that contradict each other are all stored as
// evidence, which leaves the host without a model (see projectMDNS). The name is
// evidence of its own (see currentMDNSName). A lookup that is stored late does not
// replace what a later one of the same period said.
//
// It returns false, and writes nothing, when the answer may not be the host's: it
// left ip, another device was there since the lookup began, or a MAC conflict is pending.
func (r *HostRepository) UpdateMDNSInfo(
	ctx context.Context, hostID uuid.UUID, ip IPAddr, info MDNSInfo,
) (bool, error) {
	// Record only the models in this reply. In particular, a name-only lookup
	// keeps the display cache but must not renew its old model as evidence.
	claims := make([][]capability.StoredFact, 0, len(info.Conflict))
	for _, model := range info.models() {
		claim := []capability.StoredFact{mdnsFact(mdnsDeviceSource+".model", model)}
		if len(info.Conflict) == 0 {
			if info.ServicePort != 0 {
				claim = append(claim, mdnsFact(mdnsDeviceSource+".port", strconv.Itoa(int(info.ServicePort))))
			}
			if key := capability.MDNSVersionKey("_airplay._tcp", info.OSVersion); key != "" {
				claim = append(claim, mdnsFact(mdnsDeviceSource+"."+key, info.OSVersion))
			}
			if key := capability.MDNSVersionKey("_device-info._tcp", info.OSXVersion); key != "" {
				claim = append(claim, mdnsFact(mdnsDeviceSource+"."+key, info.OSXVersion))
			}
		}
		claims = append(claims, claim)
	}
	facts, err := json.Marshal(claims)
	if err != nil {
		return false, ErrInvalidIdentity
	}
	name, err := json.Marshal([]capability.StoredFact{{Source: mdnsNameSource, Value: info.Name}})
	if err != nil {
		return false, ErrInvalidIdentity
	}
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, sanitizeDBError("begin transaction", err)
	}
	defer func() { _ = tx.Rollback() }()
	owner, origin, held, err := lockEvidenceOwner(ctx, tx, hostID, ip.String(),
		EvidenceRead{Snapshot: info.Snapshot, ObservedAt: info.ObservedAt})
	if err != nil || !held {
		return false, err
	}
	// A statement of its own sees what a lookup stored while this one waited for the
	// lock. It appends host-scoped evidence and updates the display cache. No device
	// MAC is proven by a TXT record.
	_, err = tx.ExecContext(ctx, `WITH held AS (SELECT $1::uuid AS id, $2::evidence_origin AS origin), observed AS (
		INSERT INTO identity_observations
			(host_id,address,observed_at,state,source,evidence,observed_mac,probe_state,period)
		SELECT id,(origin).address,(origin).observed_at,'collected',said.source,said.claim,(origin).mac,0,
			(origin).period
		FROM held CROSS JOIN LATERAL (
			SELECT '`+mdnsDeviceSource+`', claim FROM jsonb_array_elements($6::jsonb) claim
			WHERE family((origin).address) = 4 -- replies are IPv4 only (probe.Observation)
			UNION ALL SELECT '`+mdnsNameSource+`', $7::jsonb WHERE $3 <> ''
		) said(source, claim)
		WHERE (origin).observed_at IS NOT NULL
	)
	UPDATE hosts SET
		mdns_name = CASE WHEN `+laterMDNSReply(mdnsNameSource)+` THEN mdns_name
			ELSE COALESCE(NULLIF($3, ''), mdns_name) END,
		mdns_model = CASE WHEN `+laterMDNSReply(mdnsDeviceSource)+` THEN mdns_model
			WHEN jsonb_array_length($6::jsonb) > 1 THEN NULL
			ELSE COALESCE(NULLIF($4, ''), mdns_model) END,
		mdns_osxvers = CASE WHEN `+laterMDNSReply(mdnsDeviceSource)+` THEN mdns_osxvers
			ELSE COALESCE(NULLIF($5, ''), mdns_osxvers) END
		WHERE id = $1`,
		owner, origin, info.Name, info.Model, info.OSXVersion, string(facts), string(name))
	if err != nil {
		return false, sanitizeDBError("set mDNS info", err)
	}
	if err := tx.Commit(); err != nil {
		return false, sanitizeDBError("commit transaction", err)
	}
	return true, nil
}
