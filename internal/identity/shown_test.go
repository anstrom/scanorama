package identity

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShownHardwarePrecedence(t *testing.T) {
	r, assessed := testResolver(t)
	hint := hardwareReport(testIPhone6, "name", StrengthHint)
	in := testInput(hint)
	in.HardwareMaker, in.HardwareDescription = "Example", "Phone"
	check := func(products ...string) Answer {
		t.Helper()
		result := r.Resolve(in, resolvedAt)
		assert.ElementsMatch(t, products, result.Identity.DisplayProducts(r.Products))
		return result.Identity.Hardware
	}
	a := check(testIPhone6)
	require.Len(t, a.Suggestions, 1)
	assert.Equal(t, "iPhone 6", a.Suggestions[0].Label)
	assert.Empty(t, *assessed)

	model := hardwareReport("", "model", StrengthReported)
	model.Target.Label = "Example Reader"
	in.Reports = append(in.Reports, model)
	a = check()
	assert.Equal(t, AnswerReported, a.State)
	assert.Equal(t, new("Example Reader"), a.Label)
	require.Len(t, a.Suggestions, 1)

	choice := selection("first", "wiim-pro", time.Hour)
	in.Decisions = []OperatorDecision{choice}
	assert.Equal(t, AnswerAccepted, check("wiim-pro").State)
	free := selection("second", "", 0)
	free.Target.Label = "Other model"
	in.Decisions = append(in.Decisions, free)
	assert.Equal(t, AnswerDisputed, check().State)
	free.Action, free.Target = ActionUnknown, Target{}
	in.Decisions[1] = free
	assert.Equal(t, AnswerDisputed, check("wiim-pro").State)
	in.Decisions = []OperatorDecision{free}
	assert.Equal(t, AnswerUnknown, check().State)
}

func TestModelAnswered(t *testing.T) {
	catalog, err := DefaultCatalog()
	require.NoError(t, err)
	for _, tc := range []struct {
		answer Answer
		want   bool
	}{
		{Answer{}, false},
		{Answer{State: AnswerDisputed, DecisionIDs: []string{"choice"}}, true},
		{Answer{State: AnswerSuggested}, false},
		{Answer{State: AnswerAccepted, ProductID: new("hp-printers")}, false},
		{Answer{State: AnswerAccepted, ProductID: new("ubiquiti-udr7")}, true},
		{Answer{State: AnswerReported}, true},
		{Answer{State: AnswerUnknown, Source: new(SourceOperator)}, true},
		{Answer{State: AnswerAccepted, Source: new(SourceOperator)}, true},
	} {
		assert.Equal(t, tc.want, ProductLookup(catalog.ProductInfo).modelAnswered(&tc.answer), "%+v", tc.answer)
	}
}
