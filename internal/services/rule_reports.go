package services

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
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
		found, err := evaluateRules(ctx, catalog, host.Observations, host.Period, true)
		if err != nil {
			return LocalRuleReports{}, err
		}
		if len(found) != 0 {
			reports.Hosts[id] = found
		}
	}
	return reports, nil
}

// IdentityCatalog binds the lookup and the matcher to one active revision. The
// repository supplies each evidence window from its own snapshot and sets the
// address period on the reports. A match never needs another database read.
func (s *LocalRuleService) IdentityCatalog(ctx context.Context) (*IdentityCatalog, error) {
	snapshot := s.store.Snapshot()
	catalog, err := identityCatalog(ctx, snapshot.Catalog)
	if err != nil {
		return nil, err
	}
	catalog.Diagnostics = omittedRuleDiagnostics(snapshot.OmittedLayer)
	return catalog, nil
}

func hostRuleMatcher(ctx context.Context, catalog *evidencerules.Catalog) db.RuleMatcher {
	return func(id uuid.UUID, evidence *db.HostEvidence) ([]identity.Report, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return evaluateRules(ctx, catalog, ruleObservations(id, evidence), 0, false)
	}
}

func evaluateRules(
	ctx context.Context, catalog *evidencerules.Catalog, observations []evidencerules.Observation,
	period int64, localOnly bool,
) ([]identity.Report, error) {
	if len(observations) == 0 {
		return nil, nil
	}
	result, err := evaluateStoredRules(ctx, catalog, observations)
	if err != nil {
		return nil, err
	}
	return ruleReports(&result, period, localOnly), nil
}

func ruleReports(result *evidencerules.Result, period int64, localOnly bool) []identity.Report {
	var found []identity.Report
	for i := range result.Matches {
		if !localOnly || result.Matches[i].Source != evidencerules.SourceBundled {
			found = append(found, matchReports(&result.Matches[i], period)...)
		}
	}
	return found
}

// matchReports has a report for each observation that identifies the product. The
// observation is the source of the evidence. Keep local rules separate for
// replacement, even when they read the same source. Their IDs stay private.
func matchReports(match *evidencerules.Match, period int64) []identity.Report {
	reports := make([]identity.Report, 0, len(match.Evidence))
	for i := range match.Evidence {
		e := &match.Evidence[i]
		if e.Shared || e.Supporting {
			continue
		}
		service, strength := match.RuleID, identity.StrengthPrivate
		if match.Source == evidencerules.SourceBundled {
			service, strength = "", identity.StrengthHint
		}
		reports = append(reports, identity.Report{
			ID: e.ObservationID, Kind: match.Kind, Period: period,
			Endpoint: identity.Endpoint{Address: e.Subject.Address, Transport: e.Subject.Transport,
				Port: e.Subject.Port, VirtualHost: e.Subject.VirtualHost},
			Target: identity.Target{ProductID: match.ProductID},
			Source: e.ReportedBy, Service: service, Strength: strength, ObservedAt: e.ObservedAt,
			LocalModelTable: match.ModelTable,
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
			OSProduct: entry.Product.OSProduct,
			Model:     entry.Product.Model != "",
			Kind:      entry.Product.Kind, Name: entry.Product.Name, Vendor: entry.Product.Vendor,
			Parent:          entry.Product.Relations.Parent,
			OSApplicability: entry.Product.OSApplicability, OSPlatform: entry.Product.OSPlatform,
			FirmwareVersion: entry.Product.FirmwareVersion,
			Private:         entry.Source != evidencerules.SourceBundled, Overridden: entry.OverriddenBy != "",
		}, true
	}
}
