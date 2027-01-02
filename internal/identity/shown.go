package identity

import (
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Shown is the one candidate for a summary. Its state describes what is
// displayed. Only the enclosing answer can establish an identity.
type Shown struct {
	State      string       `json:"state" validate:"required" enums:"accepted,reported,disputed,suggested,description"`
	Source     string       `json:"source" validate:"required"`
	Label      string       `json:"label" validate:"required"`
	Target     *ShownTarget `json:"target" validate:"required" extensions:"x-nullable"`
	Family     *string      `json:"family,omitempty"`
	ObservedAt *time.Time   `json:"observed_at,omitempty"`

	catalogFamily string
}

// ShownTarget keeps the decision target separate from a versioned label.
// A maker description cannot be selected or rejected.
type ShownTarget struct {
	ProductID *string `json:"product_id" validate:"required" extensions:"x-nullable"`
	Label     *string `json:"label" validate:"required" extensions:"x-nullable"`
}

// CatalogProductID identifies the catalog record behind the label. A reported
// model code can display its catalog family while retaining its own target.
func (s *Shown) CatalogProductID() string {
	if s.catalogFamily != "" {
		return s.catalogFamily
	}
	if s.Target != nil && s.Target.ProductID != nil {
		return *s.Target.ProductID
	}
	return ""
}

func named(label, family, version *string) string {
	var name string
	if label != nil {
		name = strings.TrimSpace(*label)
	}
	if name == "" && family != nil {
		name = *family
	}
	if name != "" && version != nil && *version != "" {
		name += " " + *version
	}
	return name
}

func (a *answered) showHardware(products ProductLookup, maker string) {
	a.show(nil, nil, maker)
	if a.State != AnswerReported || a.Shown == nil || a.reportedCodeFamily == "" {
		return
	}
	if slices.ContainsFunc(a.Rejected, func(r Rejection) bool {
		return r.ProductID != nil && *r.ProductID == a.reportedCodeFamily
	}) {
		return
	}
	family := products.product(productcatalog.Hardware, Target{ProductID: a.reportedCodeFamily})
	if family.Name != "" && !family.Private && !family.Overridden {
		a.Shown.Label = family.Name
		a.Shown.catalogFamily = a.reportedCodeFamily
	}
}

func (a *Answer) show(family, version *string, maker string) {
	a.Shown = nil
	switch a.State {
	case AnswerAccepted, AnswerReported:
		name := named(a.Label, family, version)
		if name == "" {
			return
		}
		a.Shown = &Shown{State: string(a.State), Label: name, Family: family,
			Target: &ShownTarget{a.ProductID, a.Label}}
		if a.Evidence != nil {
			a.Shown.Source = a.Evidence.Source
			a.Shown.ObservedAt = &a.Evidence.ObservedAt
		}
		if a.Source != nil && *a.Source == SourceOperator {
			a.Shown.Source = string(SourceOperator)
		}
	case AnswerDisputed:
		for _, c := range slices.Backward(a.Choices) {
			v := c.Version
			if c.Label != nil && strings.TrimSpace(*c.Label) != "" {
				v = nil
			}
			if name := named(c.Label, c.Family, v); name != "" {
				a.Shown = &Shown{State: string(a.State), Label: name, Family: c.Family,
					Source: string(SourceOperator), Target: &ShownTarget{c.ProductID, c.Label}}
				return
			}
		}
	case AnswerUnidentified:
		if len(a.Suggestions) > 0 {
			s := &a.Suggestions[0]
			a.Shown = &Shown{State: "suggested", Source: s.Evidence.Source, Label: s.Label, Family: s.Family,
				Target: &ShownTarget{s.ProductID, &s.Label}, ObservedAt: &s.Evidence.ObservedAt}
		} else if maker != "" {
			a.Shown = &Shown{State: "description", Source: "adapter", Label: maker}
		}
	case AnswerUnknown:
	}
}

// Preserve endpoint order within each group, with confirmed software first.
func (a *SoftwareAnswer) priority() int {
	if a.State == AnswerAccepted {
		return 2
	}
	if a.Shown != nil {
		return 1
	}
	return 0
}
