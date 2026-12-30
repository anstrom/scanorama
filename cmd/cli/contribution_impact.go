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
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/services"
)

func init() {
	rootCmd.AddCommand(newImpactCommand(loadImpact))
}

type impactReader func(context.Context, services.RuleContributionRequest, *evidencerules.ContributionPatch) (
	services.RuleContributionImpact, services.LocalContributionResults, error,
)

func newImpactCommand(read impactReader) *cobra.Command {
	var req services.RuleContributionRequest
	var path, kind string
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
			req.Target, req.Kind = id, productcatalog.Kind(kind)
			switch req.Kind {
			case productcatalog.Hardware, productcatalog.OS, productcatalog.Software:
			default:
				return errors.New("require --kind hardware, os or software")
			}
			if !req.ConfirmedPublicIdentity || strings.TrimSpace(req.Vendor) == "" ||
				strings.TrimSpace(req.Product) == "" {
				return errors.New("require --vendor, --product and --confirm-public-identity")
			}
			patch, err := readImpactPatch(path)
			if err != nil {
				return err
			}
			summary, rows, err := read(cmd.Context(), req, patch)
			if err != nil {
				if errors.Is(err, services.ErrRuleContributionChanged) {
					return fmt.Errorf("rerun preview_product_contribution: %w", err)
				}
				return fmt.Errorf("preview contribution: %w", err)
			}
			return printImpact(cmd.OutOrStdout(), summary, rows)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&path, "patch", "", "JSON file containing only export.patch from the preview")
	flags.StringVar(&kind, "kind", "", "Public product kind: hardware, os or software")
	flags.StringArrayVar(&req.AcknowledgedNames, "acknowledge-name", nil,
		"Exact public name acknowledged in the preview (repeat for each)")
	flags.StringVar(&req.Vendor, "vendor", "", "Public vendor used in the preview")
	flags.StringVar(&req.Product, "product", "", "Public product used in the preview")
	flags.BoolVar(&req.ConfirmedPublicIdentity, "confirm-public-identity", false,
		"Confirm the public identity firsthand")
	return cmd
}

func readImpactPatch(path string) (*evidencerules.ContributionPatch, error) {
	if path == "" {
		return nil, errors.New("provide --patch with the saved export.patch JSON file")
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read patch: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var patch evidencerules.ContributionPatch
	if dec.Decode(&patch) != nil || dec.Decode(new(any)) != io.EOF || len(patch.Files) == 0 {
		return nil, errors.New("expected a single export.patch JSON object with files")
	}
	return &patch, nil
}

func loadImpact(ctx context.Context, req services.RuleContributionRequest, patch *evidencerules.ContributionPatch) (
	services.RuleContributionImpact, services.LocalContributionResults, error,
) {
	database, err := setupDatabaseConnection()
	if err != nil {
		return services.RuleContributionImpact{}, services.LocalContributionResults{}, err
	}
	defer func() { _ = database.Close() }()
	reader := services.NewLocalRuleReader(db.NewHostRepository(database), db.NewIdentityRepository(database))
	return services.NewRuleContributionService(reader).Impact(ctx, req, patch)
}

func printImpact(out io.Writer, summary services.RuleContributionImpact, rows services.LocalContributionResults) error {
	var b strings.Builder
	b.WriteString("Private inventory preview — do not share. No changes saved.\n")
	fmt.Fprintf(&b, "Evaluated %d hosts. Target changes %d, other changes %d, user-decided roles affected %d.\n",
		summary.Evaluated, summary.TargetChanges, summary.UnrelatedChanges, summary.UserDecidedAffected)
	if summary.TargetChanges == 0 && summary.UnrelatedChanges == 0 {
		b.WriteString("No stored rule outcomes would change.\n")
	}
	writeImpactHost(&b, "Target", &rows.Target)
	for i := range rows.Changed {
		writeImpactHost(&b, "Other host", &rows.Changed[i])
	}
	if rows.Truncated {
		fmt.Fprintf(&b, "Showing only the first %d other changed hosts.\n", len(rows.Changed))
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func writeImpactHost(b *strings.Builder, label string, row *services.LocalContributionResult) {
	fmt.Fprintf(b, "\n%s %s (user-decided role: %t)\n", label, row.HostID, row.UserDecided)
	writeOutcome(b, "Before", &row.Before)
	writeOutcome(b, "After", &row.After)
}

func writeOutcome(b *strings.Builder, label string, d *services.RuleDecision) {
	fmt.Fprintf(b, "  %s:\n", label)
	if len(d.Suggestions) == 0 {
		b.WriteString("    No suggestions\n")
	}
	for _, s := range d.Suggestions {
		fmt.Fprintf(b, "    %s %s", s.Kind, s.State)
		if s.Endpoint != "" {
			fmt.Fprintf(b, " on %q", s.Endpoint)
		}
		for _, p := range s.Products {
			fmt.Fprintf(b, " %s (%s)", p.ID, p.Source)
		}
		b.WriteByte('\n')
	}
	for _, id := range d.Platforms {
		fmt.Fprintf(b, "    Platform %s\n", id)
	}
	for _, p := range d.PlatformProducts {
		fmt.Fprintf(b, "    Possible %s via %s\n", p.ID, p.PlatformID)
	}
	for _, p := range d.Candidates {
		fmt.Fprintf(b, "    Candidate %s (%s)\n", p.ID, p.Source)
	}
}
