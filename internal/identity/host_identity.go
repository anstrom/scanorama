package identity

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// HostIdentity is what a host is: the identity object of every host response.
type HostIdentity struct {
	Form     devicetype.HardwareResult `json:"-"`
	Hardware Answer                    `json:"hardware" validate:"required"`
	OS       OSAnswer                  `json:"os" validate:"required"`
	Software []SoftwareAnswer          `json:"software" validate:"required"` // one per product and endpoint
}

// AnswerState tells how well a subject is known.
type AnswerState string

const (
	AnswerAccepted     AnswerState = "accepted"
	AnswerSuggested    AnswerState = "suggested"
	AnswerReported     AnswerState = "reported" // device model outside the catalog
	AnswerDisputed     AnswerState = "disputed"
	AnswerUnknown      AnswerState = "unknown"
	AnswerUnidentified AnswerState = "unidentified"
)

// AnswerSource tells who gave an answer.
type AnswerSource string

const (
	SourceOperator AnswerSource = "operator"
	SourceObserved AnswerSource = "observed"
)

// SupportState is the outcome of the lifecycle assessment.
type SupportState string

const (
	SupportSupported   SupportState = "supported"
	SupportEnded       SupportState = "ended"
	SupportUnknown     SupportState = "unknown"
	SupportNeedsReview SupportState = "needs-review"
	SupportNotAssessed SupportState = "not-assessed"
)

// SuggestionState tells why there is a suggestion or none.
type SuggestionState string

const (
	SuggestionsAvailable   SuggestionState = "available"
	SuggestionsEmpty       SuggestionState = "empty"
	SuggestionsHidden      SuggestionState = "hidden" // by the operator
	SuggestionsConflicting SuggestionState = "conflicting"
)

// Answer is what is known about one subject. Only an accepted product has a
// ProductID. Label names a product or reported model. Description gives the
// maker and type of unidentified hardware when known. A suggestion always stays in Suggestions.
type Answer struct {
	State           AnswerState     `json:"state" validate:"required" enums:"accepted,suggested,reported,disputed,unknown,unidentified"` //nolint:lll // Swagger enum
	Source          *AnswerSource   `json:"source" validate:"required" extensions:"x-nullable" enums:"operator,observed"`                //nolint:lll // Swagger enum
	ProductID       *string         `json:"product_id" validate:"required" extensions:"x-nullable"`
	Label           *string         `json:"label" validate:"required" extensions:"x-nullable"`
	Description     *string         `json:"description,omitempty"`
	Scope           Scope           `json:"scope" validate:"required"`
	Evidence        *AnswerEvidence `json:"evidence" validate:"required" extensions:"x-nullable"`
	Support         SupportState    `json:"support" validate:"required" enums:"supported,ended,unknown,needs-review,not-assessed"` //nolint:lll // Swagger enum
	DecisionIDs     []string        `json:"decision_ids" validate:"required"`
	Choices         []Choice        `json:"choices" validate:"required"`
	SuggestionState SuggestionState `json:"suggestion_state" validate:"required" enums:"available,empty,hidden,conflicting"` //nolint:lll // Swagger enum
	Suggestions     []Suggestion    `json:"suggestions" validate:"required"`
	Rejected        []Rejection     `json:"rejected" validate:"required"`
}

// OSAnswer is the answer about the OS. Stated names the details that the
// operator gave. The others were observed.
type OSAnswer struct {
	Applicability string `json:"-"`
	// NmapGuess is for the separate evidence field on host details.
	NmapGuess *ObservedItem `json:"-"`
	// FingerprintAccepted lets the classifier use the original name and class,
	// even when the inventory has no label for the release.
	FingerprintAccepted bool `json:"-"`
	suggestedFamily     *string
	Answer
	Family  *string  `json:"family" validate:"required" extensions:"x-nullable"`
	Version *string  `json:"version" validate:"required" extensions:"x-nullable"`
	Stated  []string `json:"stated" validate:"required"`
}

// HasOS counts accepted answers and older stored families. A displayed
// suggestion alone cannot establish OS knowledge.
func (a OSAnswer) HasOS() bool {
	return a.State == AnswerAccepted || a.Family != nil && *a.Family != ""
}

// DisplayFamily is for inventory grouping only. Family stays empty for
// suggestions so classification and OS confirmation cannot consume a guess.
func (a OSAnswer) DisplayFamily() *string {
	if a.State == AnswerSuggested {
		return a.suggestedFamily
	}
	return a.Family
}

// InventoryGroup keeps a named platform searchable without assigning it
// a kernel family. Never feed the grouping label back to classification.
func (a OSAnswer) InventoryGroup() *string {
	if family := a.DisplayFamily(); family != nil && *family != "" {
		return family
	}
	if !a.HasOS() {
		return nil
	}
	if a.ProductID != nil && a.Label != nil {
		return a.Label
	}
	// Keep uncataloged device text out of group labels.
	return new(osfamily.Other)
}

// SoftwareAnswer is the answer about one product on one endpoint.
type SoftwareAnswer struct {
	Answer
	Version *string  `json:"version" validate:"required" extensions:"x-nullable"`
	Edition *string  `json:"edition" validate:"required" extensions:"x-nullable"`
	Build   *string  `json:"build" validate:"required" extensions:"x-nullable"`
	Stated  []string `json:"stated" validate:"required"`
}

// EvidenceState tells whether evidence is recent enough to assess support.
type EvidenceState string

const (
	EvidenceFresh EvidenceState = "fresh"
	EvidenceStale EvidenceState = "stale"
)

// AnswerEvidence is the newest support for an answer. ObservedAt is when it was
// observed or stated, never when it was stored, merged or reviewed.
type AnswerEvidence struct {
	Appliance *Appliance `json:"appliance,omitempty"`
	// AdapterObservedAt dates the independent vendor evidence behind a name.
	AdapterObservedAt *time.Time    `json:"adapter_observed_at,omitempty"`
	State             EvidenceState `json:"state" validate:"required" enums:"fresh,stale"`
	ObservedAt        time.Time     `json:"observed_at" validate:"required"`
	Source            string        `json:"source" validate:"required"`
}

// Choice is a live answer that another one, or a rejection, contradicts. Its
// state is accepted or unknown.
type Choice struct {
	State      AnswerState `json:"state" validate:"required" enums:"accepted,unknown"`
	ProductID  *string     `json:"product_id" validate:"required" extensions:"x-nullable"`
	Label      *string     `json:"label" validate:"required" extensions:"x-nullable"`
	Family     *string     `json:"family" validate:"required" extensions:"x-nullable"`
	Version    *string     `json:"version" validate:"required" extensions:"x-nullable"`
	Edition    *string     `json:"edition" validate:"required" extensions:"x-nullable"`
	Build      *string     `json:"build" validate:"required" extensions:"x-nullable"`
	DecisionID string      `json:"decision_id" validate:"required"`
}

// Suggestion is a target that the evidence points to and nobody accepted. Refines
// marks a model of the accepted family.
type Suggestion struct {
	ProductID *string        `json:"product_id" validate:"required" extensions:"x-nullable"`
	Label     string         `json:"label" validate:"required"`
	Source    Strength       `json:"source" validate:"required" enums:"observed,hint,private"`
	Evidence  AnswerEvidence `json:"evidence" validate:"required"`
	Refines   bool           `json:"refines" validate:"required"`
}

// Rejection is a hidden target and the decision that hides it.
type Rejection struct {
	ProductID  *string `json:"product_id" validate:"required" extensions:"x-nullable"`
	Label      string  `json:"label" validate:"required"`
	DecisionID string  `json:"decision_id" validate:"required"`
}

// nullable is nil for an empty value, which responses show as null.
func nullable[T ~string](value T) *T {
	if value == "" {
		return nil
	}
	return &value
}

// displayProduct follows bestGuess in the host UI. A named choice without
// a catalog ID still wins over earlier choices, as does a free-text answer.
func (a *Answer) displayProduct() *string {
	switch a.State {
	case AnswerAccepted, AnswerReported:
		return a.ProductID
	case AnswerDisputed:
		for _, choice := range slices.Backward(a.Choices) {
			if choice.Label != nil && strings.TrimSpace(*choice.Label) != "" ||
				choice.Family != nil && *choice.Family != "" {
				return choice.ProductID
			}
		}
	case AnswerSuggested, AnswerUnidentified:
		if len(a.Suggestions) > 0 {
			return a.Suggestions[0].ProductID
		}
	}
	return nil
}

// DisplayProducts returns a host's shown products once each, even when
// several endpoints run the same software. No parent is implied.
func (h *HostIdentity) DisplayProducts(lookup ProductLookup) []string {
	ids := make([]string, 0)
	add := func(kind productcatalog.Kind, a *Answer) {
		id := a.displayProduct()
		if id == nil || slices.Contains(ids, *id) {
			return
		}
		// An old decision can still show a missing local product's ID,
		// even when the ID now belongs to a product of a different kind.
		if p, ok := lookup(*id); ok && p.Kind == kind {
			ids = append(ids, *id)
		}
	}
	add(productcatalog.Hardware, &h.Hardware)
	add(productcatalog.OS, &h.OS.Answer)
	for i := range h.Software {
		add(productcatalog.Software, &h.Software[i].Answer)
	}
	return ids
}

// LocalProductFilter keeps local names and IDs out of browser history.
// It is a link identifier only. Catalog visibility still governs matching.
func LocalProductFilter(id string) string {
	return fmt.Sprintf("~%x", sha256.Sum256([]byte(id)))
}
