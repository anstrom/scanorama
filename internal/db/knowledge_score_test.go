package db

import (
	"testing"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/stretchr/testify/assert"
)

func TestKnowledgeScoreStructuredHardware(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer identity.Answer
		want   int
	}{
		{"maker", identity.Answer{State: identity.AnswerAccepted, Label: new("Miele"),
			Evidence: &identity.AnswerEvidence{Appliance: &identity.Appliance{Maker: "Miele"}}}, 10},
		{"maker and type", identity.Answer{State: identity.AnswerAccepted, Label: new("Miele Washer"),
			Evidence: &identity.AnswerEvidence{Appliance: &identity.Appliance{Maker: "Miele", Type: "Washer"}}}, 10},
		{"maker and model", identity.Answer{State: identity.AnswerAccepted, Label: new("Miele W1"),
			Evidence: &identity.AnswerEvidence{Appliance: &identity.Appliance{Maker: "Miele", Model: "W1"}}}, 20},
		{"reported model", identity.Answer{State: identity.AnswerReported, Label: new("Model W1")}, 20},
		{"operator's own model", identity.Answer{State: identity.AnswerAccepted, Label: new("Printer ZX200"),
			Source: new(identity.SourceOperator)}, 20},
		{"maker the operator accepted", identity.Answer{State: identity.AnswerAccepted, Label: new("Miele"),
			Source: new(identity.SourceOperator)}, 10},
		{"maker and type the operator accepted", identity.Answer{State: identity.AnswerAccepted,
			Label: new("Miele Washer"), Source: new(identity.SourceOperator)}, 10},
		{"appliance model the operator accepted", identity.Answer{State: identity.AnswerAccepted,
			Label: new("Miele W1"), Source: new(identity.SourceOperator)}, 20},
		{"accepted catalog product", identity.Answer{State: identity.AnswerAccepted, ProductID: new("wiim-pro")}, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, (scoreInputs{}).score(&identity.Resolution{
				Identity: identity.HostIdentity{Hardware: tc.answer},
			}))
		})
	}
}
