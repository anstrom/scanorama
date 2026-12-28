package db

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/capability"
)

// MDNSInfo holds the non-empty observations from one mDNS lookup.
type MDNSInfo struct {
	Name, Model, OSXVersion string
	// Conflict holds two hardware models the host reported that contradict each
	// other. Model is empty then.
	Conflict [2]string
	// Snapshot is the ownership boundary before this batch of lookups.
	Snapshot string
	// ObservedAt is when the lookup began. Without it the model is not evidence.
	ObservedAt time.Time
}

// models returns the claims of the lookup about the host's model.
func (i *MDNSInfo) models() []string {
	if i.Conflict != [2]string{} {
		return i.Conflict[:]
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
// evidence, which leaves the host without a model (see projectMDNS).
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
		claims = append(claims, []capability.StoredFact{mdnsFact(mdnsDeviceSource+".model", model)})
	}
	facts, err := json.Marshal(claims)
	if err != nil {
		return false, ErrInvalidIdentity
	}
	// One statement locks the owner, appends host-scoped evidence and updates
	// the display cache atomically. No device MAC is proven by a TXT record.
	result, err := r.db.ExecContext(ctx, `WITH held AS (
		SELECT owner, period FROM evidence_owner($2, NULLIF($6,'')::pg_snapshot, $1, NULL)
	), observed AS (
		INSERT INTO identity_observations
			(host_id,address,observed_at,state,source,evidence,observed_mac,probe_state,period)
		SELECT id,ip_address,$7::timestamptz,'collected','`+mdnsDeviceSource+`',claim,mac_address,0,held.period
		FROM hosts JOIN held ON held.owner = hosts.id CROSS JOIN jsonb_array_elements($8::jsonb) claim
		WHERE $7::timestamptz IS NOT NULL AND family(ip_address) = 4
	)
	UPDATE hosts SET
		mdns_name = COALESCE(NULLIF($3, ''), mdns_name),
		mdns_model = CASE WHEN jsonb_array_length($8::jsonb) > 1 THEN NULL
			ELSE COALESCE(NULLIF($4, ''), mdns_model) END,
		mdns_osxvers = COALESCE(NULLIF($5, ''), mdns_osxvers)
		WHERE id = (SELECT owner FROM held)`, hostID, ip.String(), info.Name, info.Model, info.OSXVersion,
		info.Snapshot, observationTime(info.ObservedAt, time.Now()), string(facts))
	return anyRows(result, err, "set mDNS info")
}
