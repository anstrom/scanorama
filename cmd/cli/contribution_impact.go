package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

func init() {
	rootCmd.AddCommand(newImpactCommand(loadImpact))
}

type impactReader func(context.Context, services.ContributionRequest, *products.ContributionPatch) (
	services.ContributionSummary, []services.LocalContributionImpact, error,
)

func newImpactCommand(read impactReader) *cobra.Command {
	var req services.ContributionRequest
	var path string
	cmd := &cobra.Command{
		Use:   "contribution-impact HOST_UUID",
		Short: "Inspect a saved product patch against local inventory without applying it",
		Long: "Read stored inventory directly from the configured database. Output contains private host details. " +
			"Keep it local and out of assistant conversations and pull requests.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := uuid.Parse(args[0])
			if err != nil || id == uuid.Nil {
				return errors.New("provide a valid inventory host UUID")
			}
			req.Target = id
			if !req.ConfirmedPublicIdentity || strings.TrimSpace(req.Manufacturer) == "" ||
				strings.TrimSpace(req.Product) == "" {
				return errors.New("require --manufacturer, --product and --confirm-public-identity")
			}
			patch, err := readImpactPatch(path)
			if err != nil {
				return err
			}
			summary, rows, err := read(cmd.Context(), req, patch)
			if err != nil {
				if errors.Is(err, services.ErrContributionChanged) {
					return fmt.Errorf("rerun preview_product_contribution: %w", err)
				}
				return fmt.Errorf("preview contribution: %w", err)
			}
			return printImpact(cmd.OutOrStdout(), id, summary, rows)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&path, "patch", "", "JSON file containing only export.patch from the preview")
	flags.StringVar(&req.Manufacturer, "manufacturer", "", "Public manufacturer used in the preview")
	flags.StringVar(&req.Product, "product", "", "Public product used in the preview")
	flags.BoolVar(&req.ConfirmedPublicIdentity, "confirm-public-identity", false,
		"Confirm the public identity firsthand")
	return cmd
}

func readImpactPatch(path string) (*products.ContributionPatch, error) {
	if path == "" {
		return nil, errors.New("provide --patch with the saved export.patch JSON file")
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read patch: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var patch products.ContributionPatch
	if dec.Decode(&patch) != nil || dec.Decode(new(any)) != io.EOF || len(patch.Files) == 0 {
		return nil, errors.New("expected a single export.patch JSON object with files")
	}
	return &patch, nil
}

func loadImpact(ctx context.Context, req services.ContributionRequest, patch *products.ContributionPatch) (
	services.ContributionSummary, []services.LocalContributionImpact, error,
) {
	database, err := setupDatabaseConnection()
	if err != nil {
		return services.ContributionSummary{}, nil, err
	}
	defer func() { _ = database.Close() }()
	service := services.NewContributionService(db.NewHostRepository(database), db.NewBannerRepository(database))
	preview, err := service.Preview(ctx, req, patch)
	if err != nil {
		return services.ContributionSummary{}, nil, err
	}
	summary, err := preview.SummaryFor(patch)
	if err != nil {
		return services.ContributionSummary{}, nil, err
	}
	return summary, preview.LocalResults(), nil
}

func printImpact(out io.Writer, target uuid.UUID, summary services.ContributionSummary,
	rows []services.LocalContributionImpact) error {
	var b strings.Builder
	b.WriteString("Private inventory preview — do not share. No changes saved.\n")
	fmt.Fprintf(&b, "Evaluated %d hosts. Target changes %d, other changes %d, manual disagreements %d.\n",
		summary.Evaluated, summary.TargetChanges, summary.UnrelatedChanges, summary.ManualDisagreements)
	if summary.TargetChanges == 0 && summary.UnrelatedChanges == 0 {
		b.WriteString("No stored product matches would change.\n")
	}
	for i := range rows {
		row := &rows[i]
		label := "Other host"
		if row.HostID == target {
			label = "Target"
		} else if reflect.DeepEqual(row.Before, row.After) {
			continue
		}
		fmt.Fprintf(&b, "\n%s %s\n", label, row.HostID)
		writeMatch(&b, "Before", row.Before)
		writeMatch(&b, "After", row.After)
		fmt.Fprintf(&b, "  Inferred type (unchanged) %s, confidence %d/100, score %d\n",
			row.Inference.Type, row.Inference.Confidence, row.Inference.Scores[row.Inference.Type])
		for _, e := range row.Inference.Evidence {
			fmt.Fprintf(&b, "    %s %q (%+d)\n", e.Source, e.Detail, e.Points)
		}
		if row.ManualType != "" {
			fmt.Fprintf(&b, "  Manual type %q preserved", row.ManualType)
			if row.ManualDisagreement {
				b.WriteString(" — MANUAL CONFLICT: disagrees with inference")
			}
			b.WriteByte('\n')
		}
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func writeMatch(b *strings.Builder, label string, eval products.Evaluation) {
	name := eval.ProductID
	if eval.Ambiguous {
		name = "competing candidates"
	} else if name == "" {
		name = "unresolved"
	}
	fmt.Fprintf(b, "  %s: %s\n", label, name)
	writeEvidence(b, "Candidate", eval.ProductCandidates)
	writeEvidence(b, "Platform", eval.PlatformMatches)
}

func writeEvidence(b *strings.Builder, label string, matches []products.Match) {
	for _, m := range matches {
		for _, e := range m.Evidence {
			fmt.Fprintf(b, "    %s %s via %s %q\n", label, m.ID, e.Rule.Signal, e.Value)
		}
	}
}
