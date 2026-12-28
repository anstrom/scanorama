package identity

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Recognize interprets one structured report from a trusted collector. It
// retains separate claims for competing matches so decisions can be audited.
// The caller authenticates sources and validates observation IDs and locations.
func (c *Catalog) Recognize(o Observation) []Claim {
	scope := scopeHost
	if o.Subject.Port != 0 {
		if o.State != "open" {
			return []Claim{}
		}
		scope = scopeListener
		if o.Subject.VirtualHost != "" {
			scope = scopeRoute
		}
	}
	claims := make([]Claim, 0, len(o.Evidence))
	for i, evidence := range o.Evidence {
		if o.Source == sourceOperator {
			if out, ok := c.manualOutput(evidence, scope); ok {
				claims = append(claims, c.claim(o, i, "", out))
			}
			continue
		}
		for j := range c.rules {
			r := &c.rules[j]
			if !r.applies(scope) || r.Signal != evidence.Signal ||
				!strings.EqualFold(strings.TrimSpace(evidence.Name), r.Match.Exact) {
				continue
			}
			for _, out := range r.Outputs {
				claims = append(claims, c.claim(o, i, r.ID, out))
			}
		}
	}
	return c.preferModels(claims)
}

func (r *recognitionRule) applies(scope string) bool {
	return r.Scope == scope || (r.Scope == scopeEndpoint && scope != scopeHost)
}

// A manual selection may refer to an entry without a rule. Reuse a known
// component when possible so the selection competes in the same slot.
func (c *Catalog) manualOutput(e Evidence, scope string) (recognitionOutput, bool) {
	p := c.byID[e.Name]
	if e.Signal != "manual" || p == nil || (scope != scopeHost && p.Kind != productcatalog.Software) {
		return recognitionOutput{}, false
	}
	out := recognitionOutput{Product: p.ID, VersionFrom: "version", EditionFrom: "edition", BuildFrom: "build"}
	for i := range c.rules {
		r := &c.rules[i]
		if r.applies(scope) {
			for _, candidate := range r.Outputs {
				if candidate.Product == p.ID {
					out.Component = candidate.Component
					return out, true
				}
			}
		}
	}
	return out, true
}

func (c *Catalog) claim(o Observation, index int, rule string, out recognitionOutput) Claim {
	p := c.byID[out.Product]
	e := o.Evidence[index]
	key := fmt.Sprintf("%s/%s/%d/%s/%s", c.revision, o.ID, index, rule, p.ID)
	claim := Claim{
		ID:            fmt.Sprintf("%x", sha256.Sum256([]byte(key))),
		ObservationID: o.ID, ObservedAt: o.ObservedAt, Source: o.Source, Subject: subjectKey(o.Subject),
		Rule: rule, EvidenceIndex: index, Automatic: accepted,
		Product: p.ID, Kind: string(p.Kind), Component: out.Component,
		PackageSource: e.PackageSource,
	}
	if rule == "" {
		claim.Automatic = candidate
	}
	if p.Kind != productcatalog.Software {
		claim.Component = string(p.Kind)
	}
	if out.VersionFrom != "" {
		claim.Version = e.Version
	}
	if out.EditionFrom != "" {
		claim.Edition = e.Edition
	}
	if out.BuildFrom != "" {
		claim.Build = e.Build
	}
	return claim
}

func (c *Catalog) preferModels(claims []Claim) []Claim {
	if len(claims) < 2 {
		return claims
	}
	parents := make(map[string]bool)
	for i := range claims {
		for p := c.byID[claims[i].Product]; p.Relations.Parent != ""; p = c.byID[p.Relations.Parent] {
			parents[p.Relations.Parent] = true
		}
	}
	return slices.DeleteFunc(claims, func(claim Claim) bool { return parents[claim.Product] })
}
