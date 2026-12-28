package db

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/structured"
)

const mdnsDeviceSource = "mdns.device"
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

func mdnsReplies(services []MDNSService) []mdnsReply {
	replies := make([]mdnsReply, 0, len(services))
	for _, s := range services {
		port := strconv.Itoa(int(s.Port))
		facts := []capability.StoredFact{mdnsFact("mdns.service.type", s.Type), mdnsFact("mdns.service.port", port)}
		if s.Model != "" {
			facts = append(facts, mdnsFact("mdns.service.model", s.Model))
		}
		replies = append(replies, mdnsReply{Source: mdnsServiceSource, Scope: s.Type + ":" + port, Facts: facts})
	}
	return replies
}

// hardwareModel returns the model a reply gives for the host itself: a device
// claim, or a service with a reviewed type and model family. A printer queue may
// describe a remote printer, so its model says nothing about the host.
func hardwareModel(reply *structured.Reply) string {
	model := reply.Fields["model"]
	switch reply.Source {
	case mdnsDeviceSource:
		return model
	case mdnsServiceSource:
		if devicetype.MDNSHardwareModel(reply.Fields["type"], model) {
			return model
		}
	}
	return ""
}

// projectMDNS gives the host the model its hardware claims agree on, and none
// when two of them differ. Every service reply stays in the result.
func projectMDNS(replies []structured.Reply) []structured.Reply {
	var model string
	var device bool
	for i := range replies {
		claim := hardwareModel(&replies[i])
		if claim == "" {
			continue
		}
		if model != "" && !devicetype.SameMDNSHardware(model, claim) {
			return slices.DeleteFunc(replies, func(r structured.Reply) bool { return r.Source == mdnsDeviceSource })
		}
		model = cmp.Or(model, claim)
		device = device || replies[i].Source == mdnsDeviceSource
	}
	if model != "" && !device {
		replies = append(replies, structured.Reply{Source: mdnsDeviceSource, Fields: map[string]string{"model": model}})
	}
	return replies
}

// CurrentMDNSModel reads only ownership-checked, unexpired device evidence.
func CurrentMDNSModel(replies []structured.Reply) string {
	for _, r := range replies {
		if r.Source == mdnsDeviceSource {
			return r.Fields["model"]
		}
	}
	return ""
}

// SaveMDNSServices attaches validated observations to the address owner from
// before browsing. No missing reply changes availability or clears evidence.
// A true result with an error means the evidence committed but refresh failed.
func (r *HostRepository) SaveMDNSServices(ctx context.Context, ip, snapshot string, observedAt time.Time,
	services []MDNSService) (bool, error) {
	if len(services) == 0 || !wellFormedSnapshot(snapshot) || observedAt.IsZero() || observedAt.After(time.Now()) {
		return false, ErrInvalidIdentity
	}
	data, err := json.Marshal(mdnsReplies(services))
	if err != nil {
		return false, ErrInvalidIdentity
	}
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, sanitizeDBError("begin mDNS import", err)
	}
	defer func() { _ = tx.Rollback() }()
	var id uuid.UUID
	var period int64
	err = tx.QueryRowContext(ctx, `SELECT owner, period FROM evidence_owner($1,$2,$3,NULL)`,
		ip, snapshot, uuid.Nil).Scan(&id, &period)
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
  INSERT INTO identity_observations
   (host_id,address,observed_at,state,source,virtual_host,evidence,observed_mac,probe_state,period)
  SELECT h.id,h.ip_address,$2,'collected',r.source,r.scope,r.facts,h.mac_address,0,$4
  FROM hosts h CROSS JOIN jsonb_to_recordset($3::jsonb) r(source text,scope text,facts jsonb)
  WHERE h.id=$1 AND NOT h.ip_vacated AND NOT EXISTS (
   SELECT 1 FROM identity_observations prev
   WHERE prev.host_id=h.id AND prev.address=h.ip_address AND prev.state='collected'
    AND prev.source=r.source AND prev.virtual_host=r.scope AND prev.period=$4 AND prev.observed_at >= $2
  )
`, id, observedAt.UTC().Truncate(time.Microsecond), string(data), period)
	saved, err := anyRows(result, err, "save mDNS services")
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, sanitizeDBError("commit mDNS services", err)
	}
	// A retry after a failed refresh must reclassify even if all rows already exist.
	return saved, r.RefreshDeviceType(ctx, id)
}
