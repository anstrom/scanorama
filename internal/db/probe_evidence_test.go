package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestModelAnswered(t *testing.T) {
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	for _, tc := range []struct {
		answer identity.Answer
		want   bool
	}{
		{identity.Answer{}, false},
		{identity.Answer{State: identity.AnswerDisputed, DecisionIDs: []string{"choice"}}, true},
		{identity.Answer{State: identity.AnswerSuggested}, false},
		{identity.Answer{State: identity.AnswerAccepted, ProductID: new("hp-printers")}, false},
		{identity.Answer{State: identity.AnswerAccepted, ProductID: new("ubiquiti-udr7")}, true},
		{identity.Answer{State: identity.AnswerReported}, true},
		{identity.Answer{State: identity.AnswerUnknown, Source: new(identity.SourceOperator)}, true},
		{identity.Answer{State: identity.AnswerAccepted, Source: new(identity.SourceOperator)}, true},
	} {
		assert.Equal(t, tc.want, probeModelAnswered(tc.answer, catalog), "%+v", tc.answer)
	}
}

func TestProbeNames(t *testing.T) {
	e := &HostEvidence{}
	e.MDNS.Name = "HPIABC123.local"
	e.ReverseNames = []ObservedName{{Name: "printer.example"}}
	assert.Equal(t, []string{"HPIABC123.local", "printer.example"}, probeEvidence(e).Names)
}
