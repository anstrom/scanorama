package identity

import "time"

// HostIdentity is what a host is: the identity object of every host response.
type HostIdentity struct {
	Hardware Answer           `json:"hardware"`
	OS       OSAnswer         `json:"os"`
	Software []SoftwareAnswer `json:"software"` // one per product and endpoint
}

// AnswerState tells how well a subject is known.
type AnswerState string

const (
	AnswerAccepted     AnswerState = "accepted"
	AnswerSuggested    AnswerState = "suggested"
	AnswerDisputed     AnswerState = "disputed"
	AnswerNone         AnswerState = "none"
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
	SuggestionsHidden      SuggestionState = "hidden" // by none or unknown
	SuggestionsConflicting SuggestionState = "conflicting"
)

// Answer is what is known about one subject. ProductID, Label, Source and
// Evidence describe an accepted answer only, never a suggestion.
type Answer struct {
	State           AnswerState     `json:"state"`
	Source          *AnswerSource   `json:"source"`
	ProductID       *string         `json:"product_id"`
	Label           *string         `json:"label"`
	Scope           Scope           `json:"scope"`
	Evidence        *AnswerEvidence `json:"evidence"`
	Support         SupportState    `json:"support"`
	DecisionIDs     []string        `json:"decision_ids"`
	Choices         []Choice        `json:"choices"`
	SuggestionState SuggestionState `json:"suggestion_state"`
	Suggestions     []Suggestion    `json:"suggestions"`
	Rejected        []Rejection     `json:"rejected"`
}

// OSAnswer is the answer about the OS. Stated names the details that the
// operator gave. The others were observed.
type OSAnswer struct {
	Answer
	Family  *string  `json:"family"`
	Version *string  `json:"version"`
	Stated  []string `json:"stated"`
}

// SoftwareAnswer is the answer about one product on one endpoint.
type SoftwareAnswer struct {
	Answer
	Version *string  `json:"version"`
	Edition *string  `json:"edition"`
	Build   *string  `json:"build"`
	Stated  []string `json:"stated"`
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
	State      EvidenceState `json:"state"`
	ObservedAt time.Time     `json:"observed_at"`
	Source     string        `json:"source"`
}

// Choice is a live answer that another one, or a rejection, contradicts. Its
// state is accepted, none or unknown.
type Choice struct {
	State      AnswerState `json:"state"`
	ProductID  *string     `json:"product_id"`
	Label      *string     `json:"label"`
	Family     *string     `json:"family"`
	Version    *string     `json:"version"`
	Edition    *string     `json:"edition"`
	Build      *string     `json:"build"`
	DecisionID string      `json:"decision_id"`
}

// Suggestion is a target that the evidence points to and nobody accepted. Refines
// marks a model of the accepted family.
type Suggestion struct {
	ProductID *string        `json:"product_id"`
	Label     string         `json:"label"`
	Source    Strength       `json:"source"`
	Evidence  AnswerEvidence `json:"evidence"`
	Refines   bool           `json:"refines"`
}

// Rejection is a hidden target and the decision that hides it.
type Rejection struct {
	ProductID  *string `json:"product_id"`
	Label      string  `json:"label"`
	DecisionID string  `json:"decision_id"`
}

// nullable is nil for an empty value, which responses show as null.
func nullable[T ~string](value T) *T {
	if value == "" {
		return nil
	}
	return &value
}
