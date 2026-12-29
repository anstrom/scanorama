package services

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

// LocalRuleReader supplies the same snapshot to both sides of a private rule
// preview. The page contains all resolver inputs except the rule matches.
type LocalRuleReader interface {
	RuleEvidenceReader
	RuleInputs(context.Context, []uuid.UUID, time.Time) (*db.ResolverPage, map[uuid.UUID]HostRuleEvidence, error)
}

type storedLocalRules struct {
	RuleEvidenceReader
	inputs resolverInputs
}

// NewLocalRuleReader uses the host page's identity repository and policy.
func NewLocalRuleReader(hosts ruleInventory, inputs resolverInputs) LocalRuleReader {
	return storedLocalRules{NewRuleEvidenceReader(hosts), inputs}
}

func (s storedLocalRules) RuleInputs(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (*db.ResolverPage, map[uuid.UUID]HostRuleEvidence, error) {
	// Defer matching until after the read. The repository supplies older
	// observations for selections first, then the current window for every host.
	hosts := make(map[uuid.UUID]HostRuleEvidence, len(ids))
	rules, err := resolverRules(func(id uuid.UUID, evidence *db.HostEvidence) ([]identity.Report, error) {
		hosts[id] = HostRuleEvidence{
			Earlier: hosts[id].Observations, Observations: ruleObservations(id, evidence),
			UserDecided: devicetype.UserDecided(evidence.Source),
		}
		return nil, ctx.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	page, err := s.inputs.ResolverInputs(ctx, ids, at, rules)
	return page, hosts, err
}

type localRulePage struct {
	*db.ResolverPage
	evidence map[uuid.UUID]HostRuleEvidence
}

func (s *LocalRuleService) readPage(ctx context.Context, ids []uuid.UUID, at time.Time) (localRulePage, error) {
	page, hosts, err := s.evidence.RuleInputs(ctx, ids, at)
	if err != nil {
		return localRulePage{}, ruleEvidenceError(ctx)
	}
	return localRulePage{page, hosts}, validateRuleEvidence(hosts)
}

type pageRules struct {
	catalog  *evidencerules.Catalog
	resolver *identity.Resolver
}

func (p localRulePage) rules(catalog *evidencerules.Catalog) pageRules {
	return pageRules{catalog, p.Resolver(ruleProductLookup(catalog))}
}

// resolve uses the same rule reports and product lookup as the host page.
// Only current matches explain the rule. Earlier reports can date a selection.
func (p localRulePage) resolve(
	ctx context.Context, id uuid.UUID, rules pageRules, result *evidencerules.Result,
) (identity.HostIdentity, error) {
	input := *p.Hosts[id]
	earlier, err := evaluateRules(ctx, rules.catalog, p.evidence[id].Earlier, input.Host.Period, false)
	if err != nil {
		return identity.HostIdentity{}, err
	}
	input.Reports = slices.Concat(input.Reports, earlier, ruleReports(result, input.Host.Period, false))
	return rules.resolver.Resolve(&input, p.At).Identity, nil
}
