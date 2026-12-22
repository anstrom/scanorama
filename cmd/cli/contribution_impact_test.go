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

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

func impactArgs(t *testing.T, id uuid.UUID, data string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "patch.json")
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	return []string{id.String(), "--manufacturer", "Northstar", "--product", "WaveBox",
		"--patch", path, "--confirm-public-identity"}
}

const impactJSON = `{"files":[{"path":"product.yaml","content":"test"}]}`

func TestContributionImpact(t *testing.T) {
	target, other, unchanged := uuid.New(), uuid.New(), uuid.New()
	cmd := newImpactCommand(func(_ context.Context, req services.ContributionRequest, p *products.ContributionPatch) (
		services.ContributionSummary, []services.LocalContributionImpact, error) {
		require.Equal(t, services.ContributionRequest{Target: target, Manufacturer: "Northstar", Product: "WaveBox",
			ConfirmedPublicIdentity: true}, req)
		require.Equal(t, "product.yaml", p.Files[0].Path)
		match := products.Match{ID: "wavebox", Evidence: []products.Evidence{{
			Rule: products.Rule{Signal: "http_title"}, Value: "WaveBox\n"}}}
		return services.ContributionSummary{Evaluated: 3, TargetChanges: 1, UnrelatedChanges: 1,
				ManualDisagreements: 1},
			[]services.LocalContributionImpact{
				{HostID: target, After: products.Evaluation{ProductID: match.ID,
					ProductCandidates: []products.Match{match}}},
				{HostID: other, Before: products.Evaluation{ProductID: "original"},
					After: products.Evaluation{Ambiguous: true, PlatformMatches: []products.Match{match}},
					Inference: devicetype.Result{Type: devicetype.Printer, Confidence: 80,
						Scores:   map[devicetype.Type]int{devicetype.Printer: 80},
						Evidence: []devicetype.Evidence{{Source: "vendor", Detail: "brand\x1b", Points: 80}}},
					ManualType: "router", ManualDisagreement: true},
				{HostID: unchanged},
			}, nil
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(impactArgs(t, target, impactJSON))
	require.NoError(t, cmd.Execute())
	for _, part := range []string{"Target " + target.String(), "Other host " + other.String(), "Before: unresolved",
		"After: wavebox", "Before: original", "After: competing candidates", "MANUAL CONFLICT", `"router" preserved`,
		"Platform wavebox", `http_title "WaveBox\n"`, "confidence 80/100, score 80", `vendor "brand\x1b"`,
		"other changes 1, manual disagreements 1"} {
		require.Contains(t, out.String(), part)
	}
	require.NotContains(t, out.String(), unchanged.String())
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
	for _, failure := range []error{services.ErrContributionChanged, errors.New("inventory unavailable")} {
		cmd := newImpactCommand(func(context.Context, services.ContributionRequest, *products.ContributionPatch) (
			services.ContributionSummary, []services.LocalContributionImpact, error) {
			return services.ContributionSummary{}, nil, failure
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
	require.NoError(t, printImpact(&out, id, services.ContributionSummary{Evaluated: 1},
		[]services.LocalContributionImpact{{HostID: id}}))
	require.Contains(t, out.String(), "No stored product matches would change")
	require.Contains(t, out.String(), "Target "+id.String())
}
