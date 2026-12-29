package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/services"
)

func impactArgs(t *testing.T, id uuid.UUID, data string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "patch.json")
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	return []string{id.String(), "--kind", "software", "--acknowledge-name", "WaveBox",
		"--vendor", "Northstar", "--product", "WaveBox",
		"--patch", path, "--confirm-public-identity"}
}

const impactJSON = `{"files":[{"path":"product.yaml","content":"test"}]}`

func TestContributionImpact(t *testing.T) {
	target, other := uuid.New(), uuid.New()
	cmd := newImpactCommand(func(
		_ context.Context, req services.RuleContributionRequest, p *evidencerules.ContributionPatch) (
		services.RuleContributionImpact, services.LocalContributionResults, error) {
		require.Equal(t, services.RuleContributionRequest{Target: target, Kind: productcatalog.Software,
			AcknowledgedNames: []string{"WaveBox"}, Vendor: "Northstar", Product: "WaveBox",
			ConfirmedPublicIdentity: true}, req)
		require.Equal(t, "product.yaml", p.Files[0].Path)
		after := services.RuleDecision{Suggestions: []services.RuleSuggestion{{
			Kind: "software", State: "suggested", Endpoint: "example.test\n",
			Products: []services.RuleProduct{{ID: "wavebox", Source: "bundled"}},
		}}}
		return services.RuleContributionImpact{Evaluated: 3, TargetChanges: 1, UnrelatedChanges: 1,
			UserDecidedAffected: 1}, services.LocalContributionResults{
			Target:    services.LocalContributionResult{HostID: target, After: after},
			Changed:   []services.LocalContributionResult{{HostID: other, UserDecided: true, Before: after}},
			Truncated: true,
		}, nil
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(impactArgs(t, target, impactJSON))
	require.NoError(t, cmd.Execute())
	for _, part := range []string{"Target " + target.String(), "Other host " + other.String(), "Before:", "After:",
		"software suggested", "example.test\\n", "wavebox (bundled)", "user-decided role: true",
		"first 1 other changed hosts", "other changes 1, user-decided roles affected 1"} {
		require.Contains(t, out.String(), part)
	}

	require.NotContains(t, out.String(), "\x1b")
}

func TestContributionImpactRejectsInvalidInput(t *testing.T) {
	id := uuid.New()
	valid := impactArgs(t, id, impactJSON)
	for _, args := range [][]string{valid[:len(valid)-1], impactArgs(t, uuid.Nil, impactJSON),
		impactArgs(t, id, impactJSON+"{}"), impactArgs(t, id, `{"export":{}}`),
		{id.String(), "--confirm-public-identity"}} {
		cmd := newImpactCommand(nil)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs(args)
		require.Error(t, cmd.Execute())
	}
}

func TestContributionImpactFailure(t *testing.T) {
	for _, failure := range []error{services.ErrRuleContributionChanged, errors.New("inventory unavailable")} {
		cmd := newImpactCommand(func(
			context.Context, services.RuleContributionRequest, *evidencerules.ContributionPatch) (
			services.RuleContributionImpact, services.LocalContributionResults, error) {
			return services.RuleContributionImpact{}, services.LocalContributionResults{}, failure
		})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs(impactArgs(t, uuid.New(), impactJSON))
		err := cmd.Execute()
		require.ErrorIs(t, err, failure)
		require.Empty(t, out.String())
	}
}

func TestContributionImpactNoChanges(t *testing.T) {
	var out bytes.Buffer
	id := uuid.New()
	require.NoError(t, printImpact(&out, services.RuleContributionImpact{Evaluated: 1},
		services.LocalContributionResults{Target: services.LocalContributionResult{HostID: id}}))
	require.Contains(t, out.String(), "No stored rule outcomes would change")
	require.Contains(t, out.String(), "Target "+id.String())
}
