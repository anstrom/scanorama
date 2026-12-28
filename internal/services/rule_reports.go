package services

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

// LocalRuleReports is what the local rules suggest for some hosts, as input for
// identity.Resolver. Both fields come from one state of the rules, so use them
// together.
type LocalRuleReports struct {
	// Products knows the bundled and the local products.
	Products identity.ProductLookup
	Hosts    map[uuid.UUID][]identity.Report
}

// LocalRuleReporter evaluates the local rules for a page of hosts. A host without
// a match has no entry. It is LocalRuleService.Reports.
type LocalRuleReporter func(ctx context.Context, ids []uuid.UUID, at time.Time) (LocalRuleReports, error)

var _ LocalRuleReporter = (*LocalRuleService)(nil).Reports

// Reports evaluates the active local rules for hosts with the evidence that is
// eligible at a time. Bundled rules, shared text and candidates report nothing.
func (s *LocalRuleService) Reports(ctx context.Context, ids []uuid.UUID, at time.Time) (LocalRuleReports, error) {
	catalog := s.store.Snapshot().Catalog
	reports := LocalRuleReports{Products: ruleProductLookup(catalog), Hosts: make(map[uuid.UUID][]identity.Report)}
	hosts, err := readRuleEvidence(ctx, s.evidence, ids, at)
	if err != nil {
		return LocalRuleReports{}, err
	}
	for id, host := range hosts {
		if err := ctx.Err(); err != nil {
			return LocalRuleReports{}, err
		}
		result, err := catalog.Evaluate(host.Observations)
		if err != nil {
			return LocalRuleReports{}, errors.New("the stored evidence is not usable by the rules")
		}
		for i := range result.Matches {
			if result.Matches[i].Source != evidencerules.SourceBundled {
				reports.Hosts[id] = append(reports.Hosts[id], matchReports(&result.Matches[i], host.Period)...)
			}
		}
	}
	return reports, nil
}

// matchReports has a report for each observation that identifies the product. The
// rule is the source: another rule that disagrees is a conflict, not an update.
func matchReports(match *evidencerules.Match, period int64) []identity.Report {
	reports := make([]identity.Report, 0, len(match.Evidence))
	for i := range match.Evidence {
		e := &match.Evidence[i]
		if e.Shared || e.Supporting {
			continue
		}
		reports = append(reports, identity.Report{
			ID: e.ObservationID, Kind: match.Kind, Period: period,
			Endpoint: identity.Endpoint{Address: e.Subject.Address, Transport: e.Subject.Transport,
				Port: e.Subject.Port, VirtualHost: e.Subject.VirtualHost},
			Target: identity.Target{ProductID: match.ProductID},
			Source: match.RuleID, Strength: identity.StrengthPrivate, ObservedAt: e.ObservedAt,
		})
	}
	return slices.Compact(reports) // two values of one observation
}

func ruleProductLookup(catalog *evidencerules.Catalog) identity.ProductLookup {
	return func(id string) (identity.ProductInfo, bool) {
		entry, ok := catalog.Product(id)
		if !ok {
			return identity.ProductInfo{}, false
		}
		return identity.ProductInfo{
			Kind: entry.Product.Kind, Name: entry.Product.Name, Parent: entry.Product.Relations.Parent,
			Private: entry.Source != evidencerules.SourceBundled, Overridden: entry.OverriddenBy != "",
		}, true
	}
}
