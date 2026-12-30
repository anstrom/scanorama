package services

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func orbitContribution() RuleContributionRequest {
	return RuleContributionRequest{
		Target: sampleHost(6), Kind: productcatalog.Hardware, Vendor: "Example Labs", Product: "Orbit R9",
		ConfirmedPublicIdentity: true,
	}
}

func TestRuleContributionReport(t *testing.T) {
	inventory := loadSampleInventory(t)
	other := inventory.hosts[sampleHost(4)]
	other.Observations = append(other.Observations, inventory.hosts[sampleHost(6)].Observations...)
	other.Observations[1].ID, other.Observations[1].Subject.HostID = "other", sampleHost(4).String()
	inventory.hosts[sampleHost(4)] = other
	inventory.hosts[sampleHost(6)] = loadSampleInventory(t).hosts[sampleHost(6)]
	service := NewRuleContributionService(inventory)
	report, err := service.Report(t.Context(), orbitContribution())
	require.NoError(t, err)
	assert.Equal(t, evidencerules.ContributionNew, report.Decision)
	assert.Equal(t, 7, report.Impact.Evaluated)
	assert.Equal(t, 1, report.Impact.TargetChanges)
	assert.Equal(t, 1, report.Impact.UnrelatedChanges)
	assert.Equal(t, 1, report.Impact.UserDecidedAffected)
	assert.Len(t, report.Impact.Warnings, 2)

	encoded, err := json.Marshal(report)
	require.NoError(t, err)
	for _, private := range []string{
		"00000000-0000", "192.0.2", "sample-", "Sample", "wiki.example", "local-", "2026",
	} {
		assert.NotContains(t, string(encoded), private)
	}

	impact, results, err := service.Impact(t.Context(), orbitContribution(), report.Export.Patch)
	require.NoError(t, err)
	assert.Equal(t, *report.Impact, impact)
	assert.Equal(t, sampleHost(6), results.Target.HostID)
	assert.Empty(t, results.Target.Before.Suggestions)
	assert.Len(t, results.Target.After.Suggestions, 1)
	require.Len(t, results.Changed, 1)
	assert.Equal(t, sampleHost(4), results.Changed[0].HostID)
	assert.False(t, results.Truncated)
	encoded, err = json.Marshal([]any{results, results.Target})
	require.NoError(t, err)
	assert.Equal(t, "[{},{}]", string(encoded), "local results cannot be published by mistake")

	edited := *report.Export.Patch
	edited.Provenance = "edited"
	for _, patch := range []*evidencerules.ContributionPatch{nil, &edited} {
		_, results, err = service.Impact(t.Context(), orbitContribution(), patch)
		require.ErrorIs(t, err, ErrRuleContributionChanged)
		assert.Empty(t, results)
	}
}

func TestRuleContributionResultsAreBounded(t *testing.T) {
	inventory := loadSampleInventory(t)
	for range maxContributionResults + 1 {
		inventory.add(inventory.hosts[sampleHost(6)])
	}
	service := NewRuleContributionService(inventory)
	report, err := service.Report(t.Context(), orbitContribution())
	require.NoError(t, err)
	impact, results, err := service.Impact(t.Context(), orbitContribution(), report.Export.Patch)
	require.NoError(t, err)
	assert.Equal(t, maxContributionResults+1, impact.UnrelatedChanges, "the counts cover all hosts")
	assert.Len(t, results.Changed, maxContributionResults)
	assert.True(t, results.Truncated)
}

func TestRuleContributionNamesOfHosts(t *testing.T) {
	inventory := loadSampleInventory(t)
	service := NewRuleContributionService(inventory)
	report := func(request RuleContributionRequest) RuleContributionReport {
		t.Helper()
		result, err := service.Report(t.Context(), request)
		require.NoError(t, err)
		return result
	}
	unnamed := report(orbitContribution())
	name := func(host byte, names ...string) {
		stored := inventory.hosts[sampleHost(host)]
		stored.Names = names
		inventory.hosts[sampleHost(host)] = stored
	}
	name(2, "192.0.2.12", "Orbit-R9.example")
	name(3, "example-labs")
	matches := []string{"Example Labs", "Orbit R9"}

	for title, acknowledged := range map[string][]string{
		"none": nil, "partial": {"Orbit R9"}, "other name": {"Example Labs", "Orbit R8"},
		"too many":              {"Example Labs", "Orbit R9", "Kitchen"},
		"as the host spells it": {"example-labs", "Orbit-R9.example"},
	} {
		t.Run(title, func(t *testing.T) {
			request := orbitContribution()
			request.AcknowledgedNames = acknowledged
			refused := report(request)
			assert.Equal(t, evidencerules.ContributionKeepLocal, refused.Decision)
			assert.Equal(t, matches, refused.LocalNames, "all matches of all hosts")
			for _, match := range matches {
				assert.Contains(t, refused.Reason, match)
			}
			assert.NotContains(t, refused.Reason, "Orbit-R9.example")
			assert.Nil(t, refused.Export)
			assert.Nil(t, refused.Impact)
			assert.Empty(t, refused.ProductID)
			assert.Contains(t, refused.Privacy, "No files exported")
			_, _, err := service.Impact(t.Context(), request, unnamed.Export.Patch)
			require.ErrorIs(t, err, ErrRuleContributionChanged)
		})
	}

	request := orbitContribution()
	request.AcknowledgedNames = []string{"Orbit R9", "Example Labs"}
	accepted := report(request)
	assert.Equal(t, evidencerules.ContributionNew, accepted.Decision)
	assert.Equal(t, matches, accepted.LocalNames, "the report records what was acknowledged")
	assert.Equal(t, unnamed.Export, accepted.Export, "nothing for GitHub mentions it")
	_, _, err := service.Impact(t.Context(), request, accepted.Export.Patch)
	require.NoError(t, err)

	// The acknowledgment is for the names of now. Afterwards it must be renewed.
	name(3)
	assert.Equal(t, []string{"Orbit R9"}, report(request).LocalNames)
	assert.Nil(t, report(request).Export)
	name(2)
	stale := report(request)
	assert.Nil(t, stale.Export)
	assert.Empty(t, stale.LocalNames)
	assert.Contains(t, stale.MissingEvidence, "without acknowledged names")
	assert.Equal(t, unnamed, report(orbitContribution()))
}

// The target is renamed while the report reads the inventory.
func TestRuleContributionUsesOneReadOfTheTarget(t *testing.T) {
	inventory := loadSampleInventory(t)
	target := inventory.hosts[sampleHost(6)]
	target.Names = []string{"Orbit R9"}
	inventory.hosts[sampleHost(6)] = target
	inventory.afterRead = func() {
		target.Names = []string{"kitchen"}
		inventory.hosts[sampleHost(6)] = target
	}
	report, err := NewRuleContributionService(inventory).Report(t.Context(), orbitContribution())
	require.NoError(t, err)
	assert.Equal(t, []string{"Orbit R9"}, report.LocalNames)
	assert.Nil(t, report.Export)
}

// A host gets the name while the report reads the inventory.
func TestRuleContributionChecksTheLaterRead(t *testing.T) {
	inventory := loadSampleInventory(t)
	inventory.afterRead = func() {
		target := inventory.hosts[sampleHost(6)]
		target.Names = []string{"Orbit R9"}
		inventory.hosts[sampleHost(6)] = target
	}
	report, err := NewRuleContributionService(inventory).Report(t.Context(), orbitContribution())
	require.NoError(t, err)
	assert.Equal(t, evidencerules.ContributionKeepLocal, report.Decision)
	assert.Equal(t, []string{"Orbit R9"}, report.LocalNames)
	assert.Nil(t, report.Export)
}

func TestPrivateLookingNamesCannotBeAcknowledged(t *testing.T) {
	inventory := loadSampleInventory(t)
	for _, product := range []string{"Rack AABB-CCDD-EEFF", "Rack 192-0-2-113", "SN-A9B2X7", "Rack A1B2C3"} {
		host := inventory.hosts[sampleHost(6)]
		host.Names = []string{product}
		host.Observations[0].Signals = evidencerules.Signals{evidencerules.SignalHTTPTitle: {"Acme " + product}}
		inventory.hosts[sampleHost(6)] = host
		request := orbitContribution()
		request.Vendor, request.Product = "Acme", product
		request.AcknowledgedNames = []string{product}
		report, err := NewRuleContributionService(inventory).Report(t.Context(), request)
		require.NoError(t, err)
		assert.Equal(t, evidencerules.ContributionKeepLocal, report.Decision, product)
		assert.Nil(t, report.Export)
		assert.Empty(t, report.LocalNames)
		assert.NotContains(t, report.Reason+report.MissingEvidence, product)
	}
}

func TestRuleContributionWithoutAnExport(t *testing.T) {
	inventory := loadSampleInventory(t)
	service := NewRuleContributionService(inventory)
	unconfirmed := orbitContribution()
	unconfirmed.ConfirmedPublicIdentity = false
	for name, request := range map[string]RuleContributionRequest{
		"already covered": {
			Target: sampleHost(1), Kind: productcatalog.Hardware, Vendor: "SMA Solar", Product: "SMA Sunny WebBox",
			ConfirmedPublicIdentity: true,
		},
		"unconfirmed": unconfirmed,
	} {
		report, err := service.Report(t.Context(), request)
		require.NoError(t, err, name)
		assert.Nil(t, report.Export, name)
		assert.Nil(t, report.Impact, name)
		assert.Contains(t, report.Privacy, "No files exported", name)
	}
	_, err := service.Report(t.Context(), RuleContributionRequest{})
	require.Error(t, err)
	missing := orbitContribution()
	missing.Target = sampleHost(99)
	_, err = service.Report(t.Context(), missing)
	require.True(t, scanerrors.IsNotFound(err))
	inventory.ids = slices.Clone(inventory.ids[:2])
	_, err = service.Report(t.Context(), orbitContribution())
	require.True(t, scanerrors.IsNotFound(err), "the target must be part of the impact")
}

func TestLocalRuleSamplesContribution(t *testing.T) {
	setup := setupLocalRules(t)
	report, err := NewRuleContributionService(setup.inventory).Report(t.Context(), orbitContribution())
	require.NoError(t, err)
	report.Export.Patch.CandidateRulesHash = "sample-candidate-hash"
	setup.checkSample(t, "contribution.json", report)
}

func TestRuleContributionEvidenceFailures(t *testing.T) {
	secret := errors.New("secret-host 192.0.2.99")
	for name, fail := range map[string]func(*sampleInventory){
		"list": func(i *sampleInventory) { i.listErr = secret },
		"read": func(i *sampleInventory) { i.readErr = secret },
		"evidence of another host": func(i *sampleInventory) {
			i.hosts[sampleHost(6)] = i.hosts[sampleHost(1)]
		},
	} {
		inventory := loadSampleInventory(t)
		fail(inventory)
		_, err := NewRuleContributionService(inventory).Report(t.Context(), orbitContribution())
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), "secret", name)
	}
}
