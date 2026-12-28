package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/capability"
)

const mdnsServiceSource = "mdns.service"

// MDNSService is one DNS-SD advertisement, not proof of an open listener.
type MDNSService struct {
	Type  string `json:"type"`
	Port  uint16 `json:"port"`
	Model string `json:"model,omitempty"`
}

type mdnsReply struct {
	Source string                  `json:"source"`
	Scope  string                  `json:"scope"`
	Facts  []capability.StoredFact `json:"facts"`
}

func mdnsFact(key, value string) capability.StoredFact {
	output, _ := capability.Lookup(key)
	return capability.StoredFact{Source: key, ParserRef: output.ParserRef, Value: value}
}

func mdnsReplies(services []MDNSService) (replies []mdnsReply, model string) {
	replies = make([]mdnsReply, 0, len(services)+1)
	var conflict bool
	for _, s := range services {
		port := strconv.Itoa(int(s.Port))
		facts := []capability.StoredFact{mdnsFact("mdns.service.type", s.Type), mdnsFact("mdns.service.port", port)}
		if s.Model != "" {
			facts = append(facts, mdnsFact("mdns.service.model", s.Model))
			if model != "" && model != s.Model {
				conflict = true
			}
			model = s.Model
		}
		replies = append(replies, mdnsReply{Source: mdnsServiceSource, Scope: s.Type + ":" + port, Facts: facts})
	}
	if conflict || model == "" {
		return replies, ""
	}
	replies = append(replies, mdnsReply{Source: "mdns.device",
		Facts: []capability.StoredFact{mdnsFact("mdns.device.model", model)}})
	return replies, model
}

// SaveMDNSServices attaches validated observations to the address owner from
// before browsing. No missing reply changes availability or clears evidence.
// A true result with an error means the evidence committed but refresh failed.
func (r *DeviceRepository) SaveMDNSServices(ctx context.Context, ip, snapshot string, observedAt time.Time,
	services []MDNSService) (bool, error) {
	if len(services) == 0 || !wellFormedSnapshot(snapshot) || observedAt.IsZero() || observedAt.After(time.Now()) {
		return false, ErrInvalidIdentity
	}
	replies, model := mdnsReplies(services)
	data, err := json.Marshal(replies)
	if err != nil {
		return false, ErrInvalidIdentity
	}
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, sanitizeDBError("begin mDNS import", err)
	}
	defer func() { _ = tx.Rollback() }()
	var id uuid.UUID
	err = tx.QueryRowContext(ctx, `SELECT owner FROM scan_write_owner($1,$2,$3,NULL) WHERE owner IS NOT NULL`,
		ip, snapshot, uuid.Nil).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("lock mDNS owner", err)
	}
	// The virtual host separates advertised service types even when both use
	// one port (IPP and IPPS). The host assertion keeps port and transport at
	// their defaults, since DNS-SD does not establish a port state.
	result, err := tx.ExecContext(ctx, `
 WITH inserted AS (
  INSERT INTO identity_observations
   (host_id,address,observed_at,state,source,virtual_host,evidence,observed_mac,probe_state)
  SELECT h.id,h.ip_address,$2,'collected',r.source,r.scope,r.facts,h.mac_address,0
  FROM hosts h CROSS JOIN jsonb_to_recordset($3::jsonb) r(source text,scope text,facts jsonb)
  WHERE h.id=$1 AND NOT h.ip_vacated AND NOT EXISTS (
   SELECT 1 FROM identity_observations prev
   WHERE prev.host_id=h.id AND prev.address=h.ip_address AND prev.state='collected'
    AND prev.source=r.source AND prev.virtual_host=r.scope AND prev.observed_at >= $2
  )
  RETURNING source
 )
 UPDATE hosts SET mdns_model=CASE WHEN EXISTS(SELECT FROM inserted WHERE source='mdns.device')
 THEN $4 ELSE mdns_model END
 WHERE id=$1 AND EXISTS(SELECT FROM inserted)`, id, observedAt.UTC().Truncate(time.Microsecond), string(data), model)
	saved, err := anyRows(result, err, "save mDNS services")
	if err != nil || !saved {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, sanitizeDBError("commit mDNS services", err)
	}
	return true, NewHostRepository(r.db).RefreshDeviceType(ctx, id)
}
