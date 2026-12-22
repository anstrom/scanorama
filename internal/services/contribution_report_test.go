package services

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
)

func TestContributionReportExport(t *testing.T) {
	hosts, req := contributionFixture(t)
	report, err := NewContributionService(hosts, hosts).Report(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, products.ContributionNew, report.Decision)
	require.True(t, report.Impact.Validated)
	require.Equal(t, 1, report.Impact.TargetChanges)
	require.Empty(t, report.Impact.Warnings)
	data, err := json.Marshal(report)
	require.NoError(t, err)
	require.NotContains(t, string(data), privateObservation)
	require.NotContains(t, string(data), req.Target.String())
	require.Contains(t, string(data), `"warnings":[]`)
	export := report.Export
	require.Contains(t, export.Destination, "anstrom/scanorama")
	for _, guidance := range []string{
		"explicit approval", "github.dev", "Closes #NNN", "impact and conversation private",
	} {
		require.Contains(t, export.Instructions, guidance)
	}
	require.Contains(t, export.CommitMessage, report.ProductID)
	require.NotEmpty(t, export.Patch.PRTitle)
	require.NotEmpty(t, export.Patch.PRDescription)
	require.NotEqual(t, export.Patch.BaseRulesHash, export.Patch.CandidateRulesHash)
	require.Equal(t, products.SchemaVersion, export.Patch.SchemaVersion)
	require.Len(t, export.Patch.Files, 2)
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "git", "apply", "-")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(export.Diff)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	for _, file := range export.Patch.Files {
		applied, readErr := os.ReadFile(filepath.Join(dir, file.Path))
		require.NoError(t, readErr)
		require.Equal(t, file.Content, string(applied))
	}
	// A fresh installation has no inventory, local overrides or draft state.
	fresh, err := products.LoadEmbedded()
	require.NoError(t, err)
	definition := export.Patch.Files[0]
	accepted, err := fresh.WithDefinition(
		strings.TrimPrefix(definition.Path, "internal/products/"), []byte(definition.Content))
	require.NoError(t, err)
	require.Equal(t, export.Patch.CandidateRulesHash, accepted.RulesHash())
	title := req.Manufacturer + " " + req.Product
	require.Equal(t, report.ProductID, accepted.Evaluate(products.Signals{"http_title": {title}}).ProductID)
	require.Empty(t, accepted.Evaluate(products.Signals{"http_title": {title + " Setup"}}).ProductID)
}

func TestContributionReportNoExport(t *testing.T) {
	hosts, req := contributionFixture(t)
	service := NewContributionService(hosts, hosts)
	hosts.listErr = errors.New(privateObservation)
	report, err := service.Report(t.Context(), req)
	require.Error(t, err)
	require.NotContains(t, err.Error(), privateObservation)
	require.Empty(t, report)
	hosts.signals[req.Target] = devicetype.Signals{HTTPTitles: []string{"404"}}
	report, err = service.Report(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, products.ContributionKeepLocal, report.Decision)
	require.NotEmpty(t, report.MissingEvidence)
	require.Nil(t, report.Export)
	req.Manufacturer, req.Product = "Synology", "DSM"
	hosts.signals[req.Target] = devicetype.Signals{OSName: "Synology DiskStation"}
	report, err = service.Report(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, products.ContributionAlreadyCovered, report.Decision)
	require.Equal(t, "synology-dsm", report.ProductID)
	require.Nil(t, report.Export)
}
