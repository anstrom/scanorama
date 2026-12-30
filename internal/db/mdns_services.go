package db

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/dnssd"
	"github.com/anstrom/scanorama/internal/productrules"
	"github.com/anstrom/scanorama/internal/structured"
)

const mdnsDeviceSource = "mdns.device"
const mdnsServiceSource = "mdns.service"

// Enumeration is display-only, outside the capability registry and resolver.
const mdnsTypesSource = "mdns.types"

var catalogServices = productrules.Builtin().MDNS

func unrecognizedType(name string) bool {
	_, known := catalogServices[name]
	return !known && productrules.ValidMDNSType(name)
}

// MDNSService is one DNS-SD advertisement. Port zero denotes only a listed type.
type MDNSService struct {
	Type    string `json:"type"`
	Port    uint16 `json:"port"`
	Model   string `json:"model,omitempty"`
	Version string `json:"version,omitempty"`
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
	listing := mdnsReply{Source: mdnsTypesSource}
	for _, s := range services {
		if s.Port == 0 {
			if !unrecognizedType(s.Type) || s.Model != "" || s.Version != "" ||
				len(listing.Facts) >= dnssd.MaxUnrecognizedTypes {
				return nil
			}
			listing.Facts = append(listing.Facts, capability.StoredFact{Source: mdnsTypesSource, Value: s.Type})
			continue
		}
		port := strconv.Itoa(int(s.Port))
		facts := []capability.StoredFact{mdnsFact("mdns.service.type", s.Type), mdnsFact("mdns.service.port", port)}
		if s.Model != "" {
			facts = append(facts, mdnsFact("mdns.service.model", s.Model))
		}
		if key := capability.MDNSVersionKey(s.Type, s.Version); key != "" {
			facts = append(facts, mdnsFact(mdnsServiceSource+"."+key, s.Version))
		}
		replies = append(replies, mdnsReply{Source: mdnsServiceSource, Scope: s.Type + ":" + port, Facts: facts})
	}
	if len(listing.Facts) > 0 {
		replies = append(replies, listing)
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
	replies := mdnsReplies(services)
	if len(replies) == 0 {
		return false, ErrInvalidIdentity
	}
	data, err := json.Marshal(replies)
	if err != nil {
		return false, ErrInvalidIdentity
	}
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, sanitizeDBError("begin mDNS import", err)
	}
	defer func() { _ = tx.Rollback() }()
	id, origin, held, err := lockEvidenceOwner(ctx, tx, uuid.Nil, ip,
		EvidenceRead{Snapshot: snapshot, ObservedAt: observedAt})
	if err != nil || !held {
		return false, err
	}
	// The virtual host separates advertised service types even when both use
	// one port (IPP and IPPS). The host assertion keeps port and transport at
	// their defaults, since DNS-SD does not establish a port state.
	// Listings and service replies copy the MAC for ownership checks.
	// Only discovery and port scans write adapter sightings.
	// Keep just one bounded enumeration per host. The owner lock serializes
	// replacement. A missing or out-of-order listing never clears newer data.
	result, err := tx.ExecContext(ctx, `
  WITH incoming AS (
    SELECT r.*, CASE WHEN source='mdns.types' THEN 'listed' ELSE 'collected' END AS state
    FROM jsonb_to_recordset($3::jsonb) r(source text,scope text,facts jsonb)
  ), replaced AS (
    DELETE FROM identity_observations
    WHERE host_id=$1 AND source='mdns.types' AND observed_at < ($2::evidence_origin).observed_at
      AND EXISTS (SELECT FROM incoming WHERE source='mdns.types')
  )
  INSERT INTO identity_observations
   (host_id,address,observed_at,state,source,virtual_host,evidence,observed_mac,probe_state,period)
  SELECT $1,o.address,o.observed_at,r.state,r.source,r.scope,r.facts,o.mac,0,o.period
  FROM (SELECT ($2::evidence_origin).*) o
  CROSS JOIN incoming r
  WHERE NOT EXISTS (
   SELECT 1 FROM identity_observations prev
   WHERE prev.host_id=$1 AND prev.address=o.address AND prev.state=r.state AND prev.source=r.source
    AND prev.virtual_host=r.scope AND prev.period=o.period AND prev.observed_at >= o.observed_at
  )
`, id, origin, string(data))
	saved, err := anyRows(result, err, "save mDNS services")
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, sanitizeDBError("commit mDNS services", err)
	}
	if len(replies) == 1 && replies[0].Source == mdnsTypesSource {
		return saved, nil
	}
	// A retry after a failed refresh must reclassify even if all rows already exist.
	return saved, r.RefreshDeviceType(ctx, id)
}

// Drop names that have since joined the catalog. Old listings never become
// endpoint evidence just because the catalog changed.
func listedTypes(facts []capability.StoredFact) []string {
	names := make([]string, 0, min(len(facts), dnssd.MaxUnrecognizedTypes))
	for _, f := range facts {
		if f.Source == mdnsTypesSource && unrecognizedType(f.Value) {
			names = append(names, f.Value)
			if len(names) == dnssd.MaxUnrecognizedTypes {
				break
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
