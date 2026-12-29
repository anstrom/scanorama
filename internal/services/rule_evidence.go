package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"

	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
)

// ruleEvidenceBatch is how many hosts a preview reads at once.
const ruleEvidenceBatch = 500

// RuleEvidenceReader reads the stored evidence that rules may use. Which
// evidence still counts at the given time is entirely its decision, so every
// caller agrees on it. It only reads.
type RuleEvidenceReader interface {
	// HostIDs lists the next hosts after an ID, in the order of their IDs. The
	// zero ID starts the list.
	HostIDs(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error)
	// RuleEvidence has an entry for each host that exists, even one without
	// evidence. Each observation names the endpoint and time it came from.
	RuleEvidence(ctx context.Context, ids []uuid.UUID, at time.Time) (map[uuid.UUID]HostRuleEvidence, error)
}

// HostRuleEvidence is what rules may use of one host.
type HostRuleEvidence struct {
	Observations []evidencerules.Observation
	// Earlier is populated for previews of hosts with an operator selection.
	Earlier []evidencerules.Observation
	// Period is the one of the host's address that the observations are from.
	Period int64
	// Names are all names and addresses of the host: host names, DNS names, the
	// custom name and every address. They only keep private names out of drafts.
	Names []string
	// UserDecided means a user set or confirmed the host's device type.
	UserDecided bool
}

// Errors of the reader can contain host identifiers and stored values.
func ruleEvidenceError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("could not read the stored evidence; try again")
}

func readRuleEvidence(
	ctx context.Context, reader RuleEvidenceReader, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]HostRuleEvidence, error) {
	hosts, err := reader.RuleEvidence(ctx, ids, at)
	if err != nil {
		return nil, ruleEvidenceError(ctx)
	}
	return hosts, validateRuleEvidence(hosts)
}

func validateRuleEvidence(hosts map[uuid.UUID]HostRuleEvidence) error {
	for id, host := range hosts {
		hostID := id.String()
		foreign := func(o evidencerules.Observation) bool { return o.Subject.HostID != hostID }
		if slices.ContainsFunc(host.Observations, foreign) || slices.ContainsFunc(host.Earlier, foreign) {
			return errors.New("the stored evidence belongs to another host")
		}
	}
	return nil
}

func hostRuleEvidence(
	ctx context.Context, reader RuleEvidenceReader, id uuid.UUID, at time.Time,
) (HostRuleEvidence, error) {
	hosts, err := readRuleEvidence(ctx, reader, []uuid.UUID{id}, at)
	if err != nil {
		return HostRuleEvidence{}, err
	}
	host, ok := hosts[id]
	if !ok {
		return HostRuleEvidence{}, scanerrors.ErrNotFoundWithID("host", id.String())
	}
	return host, nil
}

// eachHostRuleEvidence visits every stored host by ID, judged at one time. It
// holds one page at a time. A host that was deleted since its ID was read is
// skipped.
func eachHostRuleEvidence(
	ctx context.Context, reader RuleEvidenceReader, at time.Time, visit func(uuid.UUID, *HostRuleEvidence) error,
) error {
	return eachRulePage(ctx, reader, func(ids []uuid.UUID) error {
		hosts, err := readRuleEvidence(ctx, reader, ids, at)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if host, ok := hosts[id]; ok {
				if err := visit(id, &host); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func eachRulePage(ctx context.Context, reader RuleEvidenceReader, visit func([]uuid.UUID) error) error {
	var last uuid.UUID
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ids, err := reader.HostIDs(ctx, last, ruleEvidenceBatch)
		if err != nil {
			return ruleEvidenceError(ctx)
		}
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			// Without progress, the list would never end.
			if bytes.Compare(id[:], last[:]) <= 0 {
				return errors.New("the list of hosts is out of order")
			}
			last = id
		}
		if err := visit(ids); err != nil {
			return err
		}
	}
}

// RuleDecision is what the evidence rules alone suggest for one host. Nothing
// in it is accepted or assessed for support.
type RuleDecision struct {
	Suggestions []RuleSuggestion `json:"suggestions" validate:"required"`
	RuleOptions
}

// RuleOptions lists the products and platforms that rules can only point to.
type RuleOptions struct {
	Platforms []string `json:"platforms" validate:"required"`
	// PlatformProducts are known to use one of the platforms.
	PlatformProducts []RulePlatformProduct `json:"platform_products" validate:"required"`
	// Candidates have only shared or supporting evidence, so they are not
	// suggested.
	Candidates []RuleProduct `json:"candidates" validate:"required"`
}

// sameOutcome ignores the candidates, which have no effect.
func (d *RuleDecision) sameOutcome(other *RuleDecision) bool {
	return reflect.DeepEqual(d.Suggestions, other.Suggestions) && d.samePlatforms(&other.RuleOptions)
}

func (d *RuleOptions) samePlatforms(other *RuleOptions) bool {
	return slices.Equal(d.Platforms, other.Platforms) &&
		reflect.DeepEqual(d.PlatformProducts, other.PlatformProducts)
}

// RuleSuggestion is the outcome for one subject. It names several products only
// when they conflict.
type RuleSuggestion struct {
	Kind     string                    `json:"kind" validate:"required" enums:"hardware,os,software"`
	Endpoint string                    `json:"endpoint,omitempty"` // of software
	State    evidencerules.AnswerState `json:"state" validate:"required"`
	Products []RuleProduct             `json:"products" validate:"required"`
}

// RuleProduct is a product and the owner of the rule that names it. Models are
// the choices of a local product.
type RuleProduct struct {
	ID     string               `json:"id" validate:"required"`
	Label  string               `json:"label" validate:"required"`
	Source evidencerules.Source `json:"source" validate:"required" enums:"bundled,administrator,private"`
	Model  string               `json:"model,omitempty"`
	Models []string             `json:"models,omitempty"`
}

// RulePlatformProduct is a product and the platform link that names it, with the
// owner of each.
type RulePlatformProduct struct {
	RuleProduct
	PlatformID     string               `json:"platform_id" validate:"required"`
	PlatformSource evidencerules.Source `json:"platform_source" validate:"required"`
}

func evaluateStoredRules(
	ctx context.Context, catalog *evidencerules.Catalog, observations []evidencerules.Observation,
) (evidencerules.Result, error) {
	result, err := catalog.EvaluateContext(ctx, observations)
	if err != nil {
		if ctx.Err() != nil {
			return evidencerules.Result{}, ctx.Err()
		}
		return evidencerules.Result{}, errors.New("the stored evidence is not usable by the rules")
	}
	return result, nil
}

// Contribution checks compare the public rules in isolation. Local rules and
// saved decisions must not mask what a proposed public patch would suggest.
func contributionDecision(
	ctx context.Context, catalog *evidencerules.Catalog, observations []evidencerules.Observation,
) (RuleDecision, error) {
	result, err := evaluateStoredRules(ctx, catalog, observations)
	if err != nil {
		return RuleDecision{}, err
	}
	decision := RuleDecision{
		Suggestions: make([]RuleSuggestion, 0), RuleOptions: ruleOptions(catalog, &result),
	}
	answers := result.Answers()
	for i := range answers {
		decision.Suggestions = append(decision.Suggestions, ruleSuggestion(catalog, &answers[i]))
	}
	return decision, nil
}

func ruleOptions(catalog *evidencerules.Catalog, result *evidencerules.Result) RuleOptions {
	decision := RuleOptions{
		Platforms:        make([]string, 0),
		PlatformProducts: make([]RulePlatformProduct, 0),
		// Another rule may suggest what this one only names as a candidate.
		Candidates: slices.DeleteFunc(ruleProducts(catalog, result.Candidates), func(p RuleProduct) bool {
			return slices.ContainsFunc(result.Matches, func(m evidencerules.Match) bool { return m.ProductID == p.ID })
		}),
	}
	for i := range result.Shared {
		if result.Shared[i].Kind == evidencerules.SharedPlatform {
			decision.Platforms = append(decision.Platforms, result.Shared[i].ID)
		}
	}
	possible := catalog.PlatformProducts(result)
	for i := range possible {
		p := &possible[i]
		decision.PlatformProducts = append(decision.PlatformProducts, RulePlatformProduct{
			ruleProduct(&p.ProductEntry, p.Source), p.PlatformID, p.PlatformSource,
		})
	}
	return decision
}

func ruleSuggestion(catalog *evidencerules.Catalog, answer *evidencerules.Answer) RuleSuggestion {
	suggestion := RuleSuggestion{
		Kind: string(answer.Kind), State: answer.State, Products: ruleProducts(catalog, answer.Matches),
	}
	if subject := answer.Subject; subject.Port != 0 {
		suggestion.Endpoint = fmt.Sprintf("%s %d/%s", subject.Address, subject.Port, subject.Transport)
		if subject.VirtualHost != "" {
			suggestion.Endpoint += " " + subject.VirtualHost
		}
	}
	return suggestion
}

// ruleProducts lists each product once. Matches of a subject are sorted, so an
// administrator rule comes before a private one.
func ruleProducts(catalog *evidencerules.Catalog, matches []evidencerules.Match) []RuleProduct {
	products := make([]RuleProduct, 0, len(matches))
	for i := range matches {
		id := matches[i].ProductID
		if !slices.ContainsFunc(products, func(p RuleProduct) bool { return p.ID == id }) {
			entry, _ := catalog.Product(id)
			products = append(products, ruleProduct(&entry, matches[i].Source))
		}
	}
	return products
}

func ruleProduct(entry *evidencerules.ProductEntry, source evidencerules.Source) RuleProduct {
	return RuleProduct{
		ID: entry.Product.ID, Label: entry.Product.Name, Source: source,
		Model: entry.Product.Model, Models: entry.Models,
	}
}
