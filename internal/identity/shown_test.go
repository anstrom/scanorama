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
		assert.ElementsMatch(t, products, result.Products)
		return result.Identity.Hardware
	}
	a := check(testIPhone6)
	require.Len(t, a.Suggestions, 1)
	assert.Equal(t, "iPhone 6", a.Suggestions[0].Label)
	require.NotNil(t, a.Shown)
	assert.Equal(t, "suggested", a.Shown.State)
	assert.Equal(t, "name", a.Shown.Source)
	assert.Equal(t, a.Suggestions[0].ProductID, a.Shown.Target.ProductID)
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
	a = check()
	assert.Equal(t, AnswerUnknown, a.State)
	assert.Nil(t, a.Shown)
}

func TestShownCodeFamilyRespectsOverrides(t *testing.T) {
	const code = "Mac99,1"
	r, _ := testResolver(t)
	model := hardwareReport("", "mdns.device", StrengthReported)
	model.Target.Label, model.ReportedFamily, model.ReportedCodeFamily = code, macFamily, true
	in := testInput(model)

	answer := r.Resolve(in, resolvedAt).Identity.Hardware
	require.NotNil(t, answer.Shown)
	assert.Equal(t, "Apple Mac", answer.Shown.Label)
	assert.Equal(t, new(code), answer.Shown.Target.Label)

	base := r.Products
	r.Products = func(id string) (ProductInfo, bool) {
		product, ok := base(id)
		product.Overridden = id == macFamily
		return product, ok
	}
	answer = r.Resolve(in, resolvedAt).Identity.Hardware
	require.NotNil(t, answer.Shown)
	assert.Equal(t, code, answer.Shown.Label)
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
		{Answer{State: AnswerUnidentified}, false},
		{Answer{State: AnswerAccepted, ProductID: new("hp-printers")}, false},
		{Answer{State: AnswerAccepted, ProductID: new("ubiquiti-udr7")}, true},
		{Answer{State: AnswerReported}, true},
		{Answer{State: AnswerUnknown, Source: new(SourceOperator)}, true},
		{Answer{State: AnswerAccepted, Source: new(SourceOperator)}, true},
	} {
		assert.Equal(t, tc.want, ProductLookup(catalog.ProductInfo).modelAnswered(&tc.answer), "%+v", tc.answer)
	}
}

func TestShownOSIsNotAnEstablishedRelease(t *testing.T) {
	r, assessed := testResolver(t)
	linux := osReport(testUbuntu, "Linux", "a", time.Minute)
	linux.Release.Version = "24.04"
	in := testInput(linux)
	got := r.Resolve(in, resolvedAt)
	shown := got.Identity.OS.Shown
	require.NotNil(t, shown)
	assert.Equal(t, "Ubuntu 24.04", shown.Label)
	assert.Equal(t, new("Ubuntu"), shown.Target.Label)
	assert.True(t, got.Established.OS.Known)
	*assessed = nil
	in.Reports = append(in.Reports, osReport("", "Windows", "b", time.Hour))
	got = r.Resolve(in, resolvedAt)
	os := got.Identity.OS
	assert.Equal(t, AnswerUnidentified, os.State)
	assert.Equal(t, SuggestionsConflicting, os.SuggestionState)
	require.Len(t, os.Suggestions, 2)
	assert.Equal(t, new("Linux"), os.Suggestions[0].Family)
	assert.Equal(t, new("Windows"), os.Suggestions[1].Family)
	assert.Equal(t, os.Shown.Family, os.InventoryGroup())
	assert.Equal(t, []string{testUbuntu}, got.Products)
	assert.Nil(t, os.Family)
	assert.False(t, got.Established.OS.Known)
	assert.Nil(t, got.Established.OS.Family)
	assert.Empty(t, *assessed)
}

func TestMakerIsOnlyShownWithoutABetterAnswer(t *testing.T) {
	r, _ := testResolver(t)
	in := testInput()
	in.HardwareDescription = "Printer"
	assert.Nil(t, r.Resolve(in, resolvedAt).Identity.Hardware.Shown)
	in.HardwareMaker = "Example"
	got := r.Resolve(in, resolvedAt)
	require.NotNil(t, got.Identity.Hardware.Shown)
	assert.Equal(t, "Example", got.Identity.Hardware.Shown.Label)
	assert.Nil(t, got.Identity.Hardware.Shown.Target)
	assert.Empty(t, got.Products)
	assert.False(t, got.Established.ModelAnswered)
}
