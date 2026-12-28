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
	// Snapshot is the ownership boundary before this batch of lookups.
	Snapshot string
}

// MDNSSnapshot guards against moves away and back while the lookup is in flight.
func (r *HostRepository) MDNSSnapshot(ctx context.Context) (string, error) {
	return r.ScanSnapshot(ctx)
}

// UpdateMDNSInfo saves the answer of an mDNS lookup of ip. A partial one keeps
// the fields observed before.
//
// It returns false, and writes nothing, when the host has left ip or a pending
// MAC conflict makes the answer unreliable.
func (r *HostRepository) UpdateMDNSInfo(
	ctx context.Context, hostID uuid.UUID, ip IPAddr, info MDNSInfo,
) (bool, error) {
	// Record only the model in this reply. In particular, a name-only lookup
	// keeps the display cache but must not renew its old model as evidence.
	const model = "mdns.device.model"
	output, ok := capability.Lookup(model)
	if !ok {
		return false, ErrInvalidIdentity
	}
	facts, err := json.Marshal([]capability.StoredFact{{Source: model, ParserRef: output.ParserRef, Value: info.Model}})
	if err != nil {
		return false, ErrInvalidIdentity
	}
	// One statement locks the owner, appends host-scoped evidence and updates
	// the display cache atomically. No device MAC is proven by a TXT record.
	result, err := r.db.ExecContext(ctx, `WITH held AS (
		SELECT owner FROM scan_write_owner($2, NULLIF($6,'')::pg_snapshot, $1, NULL)
	), observed AS (
		INSERT INTO identity_observations
			(host_id,address,observed_at,state,source,evidence,observed_mac,probe_state)
		SELECT id,ip_address,$7,'collected','mdns.device',$8,mac_address,0 FROM hosts
		WHERE id = (SELECT owner FROM held) AND $4 <> '' AND family(ip_address) = 4
	)
	UPDATE hosts SET
		mdns_name = COALESCE(NULLIF($3, ''), mdns_name),
		mdns_model = COALESCE(NULLIF($4, ''), mdns_model),
		mdns_osxvers = COALESCE(NULLIF($5, ''), mdns_osxvers)
		WHERE id = (SELECT owner FROM held)`, hostID, ip.String(), info.Name, info.Model, info.OSXVersion,
		info.Snapshot, time.Now().UTC(), string(facts))
	return anyRows(result, err, "set mDNS info")
}
