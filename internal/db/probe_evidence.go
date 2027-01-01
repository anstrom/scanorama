package db

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

// ProbeEvidence reads the signals and the answer in one ownership window.
func (r *HostRepository) ProbeEvidence(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]probe.Evidence, error) {
	facts := make(map[uuid.UUID]probe.Evidence, len(ids))
	if len(ids) == 0 {
		return facts, nil
	}
	repo := NewIdentityRepository(r.db)
	repo.SupportCatalog = r.db.identityCatalog
	catalog, err := repo.supportCatalog(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := r.db.beginSnapshot(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin probe evidence read", err)
	}
	defer func() { _ = tx.Rollback() }()
	page, err := repo.readResolverPage(ctx, tx, ids, time.Now(), catalog.Rules,
		func(id uuid.UUID, e *HostEvidence) { facts[id] = probeEvidence(e) })
	if err != nil {
		return nil, err
	}
	if err := readReplyAges(ctx, tx, ids, page.At, facts); err != nil {
		return nil, err
	}
	page.eachResolution(catalog, func(id uuid.UUID, host *identity.Resolution) {
		e := facts[id]
		applyProbeDecisions(&e, host.Established)
		facts[id] = e
	})
	return facts, nil
}

func applyProbeDecisions(e *probe.Evidence, facts identity.Established) {
	e.ModelAnswered = facts.ModelAnswered
	e.ModelUserDecided = facts.ModelUserDecided
	if len(facts.SoftwareDecisions) == 0 {
		return
	}
	e.SoftwareDecisions = make(map[probe.Endpoint][]probe.SoftwareDecision)
	for i := range facts.SoftwareDecisions {
		decision := &facts.SoftwareDecisions[i]
		at := decision.Scope.Endpoint
		if at.VirtualHost != "" || at.Port <= 0 || at.Port > math.MaxUint16 {
			continue
		}
		endpoint := probe.Endpoint{Protocol: at.Transport, Port: uint16(at.Port)}
		e.SoftwareDecisions[endpoint] = append(e.SoftwareDecisions[endpoint], probe.SoftwareDecision{
			ProductID: decision.Target.ProductID, Rejected: decision.Action == identity.ActionReject,
			HasVersion: strings.TrimSpace(decision.Release.Version) != "",
		})
	}
}

// Prior participation is useful after a model expires. Only read timestamps
// for still-owned endpoints. Old values never enter the resolver.
func readReplyAges(ctx context.Context, q rowsQueryer, ids []uuid.UUID, at time.Time,
	facts map[uuid.UUID]probe.Evidence) error {
	query := `SELECT latest.host_id,latest.source,latest.evidence='[]'::jsonb,max(latest.observed_at)
 FROM identity_observations latest JOIN hosts ON hosts.id=latest.host_id
 WHERE latest.host_id=ANY($1::uuid[]) AND latest.state='collected' AND latest.port>0
 AND ` + latestObservation("latest.transport", "latest.port").eligibleWithin("'-infinity'::timestamptz", "$2") +
		` GROUP BY latest.host_id,latest.source,latest.evidence='[]'::jsonb`
	rows, err := q.QueryContext(ctx, query, pq.Array(ids), at)
	if err != nil {
		return sanitizeDBError("read plugin history", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var source string
		var declined bool
		var last time.Time
		if err := rows.Scan(&id, &source, &declined, &last); err != nil {
			return sanitizeDBError("scan plugin history", err)
		}
		e := facts[id]
		ages := &e.ReplyAge
		if declined {
			ages = &e.DeclinedAge
		}
		if *ages == nil {
			*ages = make(map[string]time.Duration)
		}
		(*ages)[source] = at.Sub(last)
		facts[id] = e
	}
	return sanitizeDBError("iterate plugin history", rows.Err())
}

type scanProbeProduct struct {
	name string
	at   time.Time
}

// Capture the newest nmap product actually identified at each endpoint. A
// port-table guess has no product observation, and a later plain port scan
// leaves the last identified product available until the listener closes.
func recordScanService(
	byHost map[uuid.UUID]map[probe.Endpoint]scanProbeProduct, id uuid.UUID, o *identity.Observation,
	items []identity.ObservedItem,
) {
	at := o.Subject
	if byHost == nil || o.Source != SourcePortScan || at.Transport != ProtocolTCP ||
		at.VirtualHost != "" || at.Port <= 0 || at.Port > math.MaxUint16 ||
		len(items) != 1 || items[0].Signal != colService || items[0].Name == "" {
		return
	}
	ep := probe.Endpoint{Protocol: at.Transport, Port: uint16(at.Port)}
	if byHost[id] == nil {
		byHost[id] = make(map[probe.Endpoint]scanProbeProduct)
	}
	if o.ObservedAt.After(byHost[id][ep].at) {
		byHost[id][ep] = scanProbeProduct{name: items[0].Name, at: o.ObservedAt}
	}
}

func probeEvidence(e *HostEvidence) probe.Evidence {
	facts := probe.Evidence{
		Vendor: cmp.Or(e.Adapter.Vendor, e.Vendor), Role: string(e.Type),
		Services: e.MDNSServices,
	}
	if e.MDNS.Name != "" {
		facts.Names = append(facts.Names, e.MDNS.Name)
	}
	for _, name := range e.ReverseNames {
		facts.Names = append(facts.Names, name.Name)
	}
	for _, p := range e.OpenPorts {
		if p.Number <= 0 || p.Number > math.MaxUint16 {
			continue
		}
		facts.Ports = append(facts.Ports, probe.Endpoint{Protocol: p.Protocol, Port: uint16(p.Number)})
	}
	for endpoint, read := range e.ScanServiceProducts {
		addProbeServiceNames(&facts, endpoint, read.name)
	}
	for i := range e.Reads {
		r := &e.Reads[i]
		facts.Banners = append(facts.Banners, r.Banner, r.HTTPTitle)
		if r.Port <= 0 || r.Port > math.MaxUint16 {
			continue
		}
		endpoint := probe.Endpoint{Protocol: r.Transport, Port: uint16(r.Port)}
		if r.HTTPTitle != "" {
			if facts.HTTPTitles == nil {
				facts.HTTPTitles = make(map[probe.Endpoint][]string)
			}
			facts.HTTPTitles[endpoint] = append(facts.HTTPTitles[endpoint], r.HTTPTitle)
		}
		var headers struct{ Server string }
		_ = json.Unmarshal(r.HTTPHeaders, &headers)
		names := []string{r.product, r.Version, r.Banner, headers.Server}
		if !r.ServiceGuessed {
			names = append(names, r.Service)
		}
		addProbeServiceNames(&facts, endpoint, names...)
	}
	if e.SNMPSysDescr != "" {
		facts.Banners = append(facts.Banners, e.SNMPSysDescr)
	}
	return facts
}

func addProbeServiceNames(facts *probe.Evidence, endpoint probe.Endpoint, names ...string) {
	names = slices.DeleteFunc(names, func(s string) bool { return s == "" })
	if len(names) == 0 {
		return
	}
	if facts.ServiceNames == nil {
		facts.ServiceNames = make(map[probe.Endpoint][]string)
	}
	facts.ServiceNames[endpoint] = append(facts.ServiceNames[endpoint], names...)
}
