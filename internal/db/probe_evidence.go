package db

import (
	"cmp"
	"context"
	"math"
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
	page, err := repo.readResolverPage(ctx, tx, ids, time.Now(), catalog.Rules, facts)
	if err != nil {
		return nil, err
	}
	if err := readReplyAges(ctx, tx, ids, page.At, facts); err != nil {
		return nil, err
	}
	page.eachIdentity(catalog, func(id uuid.UUID, host *identity.HostIdentity) {
		e := facts[id]
		e.ModelAnswered = probeModelAnswered(host.Hardware, catalog.Rules.Catalog)
		facts[id] = e
	})
	return facts, nil
}

func probeModelAnswered(a identity.Answer, catalog *identity.Catalog) bool {
	// Disputed operator answers retain their IDs even without a single source.
	if len(a.DecisionIDs) > 0 || a.State == identity.AnswerReported ||
		a.Source != nil && *a.Source == identity.SourceOperator {
		return true
	}
	if a.State != identity.AnswerAccepted || a.ProductID == nil {
		return false
	}
	p, ok := catalog.Product(*a.ProductID)
	return ok && p.Model != ""
}

// Prior participation is useful after a model expires. Only read timestamps
// for still-owned endpoints. Old values never enter the resolver.
func readReplyAges(ctx context.Context, q rowsQueryer, ids []uuid.UUID, at time.Time,
	facts map[uuid.UUID]probe.Evidence) error {
	query := `SELECT latest.host_id,latest.source,max(latest.observed_at)
 FROM identity_observations latest JOIN hosts ON hosts.id=latest.host_id
 WHERE latest.host_id=ANY($1::uuid[]) AND latest.state='collected' AND latest.port>0
 AND ` + latestObservation("latest.transport", "latest.port").eligibleWithin("'-infinity'::timestamptz", "$2") +
		` GROUP BY latest.host_id,latest.source`
	rows, err := q.QueryContext(ctx, query, pq.Array(ids), at)
	if err != nil {
		return sanitizeDBError("read plugin history", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var source string
		var last time.Time
		if err := rows.Scan(&id, &source, &last); err != nil {
			return sanitizeDBError("scan plugin history", err)
		}
		e := facts[id]
		if e.ReplyAge == nil {
			e.ReplyAge = make(map[string]time.Duration)
		}
		e.ReplyAge[source] = at.Sub(last)
		facts[id] = e
	}
	return sanitizeDBError("iterate plugin history", rows.Err())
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
	for i := range e.Reads {
		r := &e.Reads[i]
		facts.Banners = append(facts.Banners, r.Banner, r.HTTPTitle)
	}
	if e.SNMPSysDescr != "" {
		facts.Banners = append(facts.Banners, e.SNMPSysDescr)
	}
	return facts
}
