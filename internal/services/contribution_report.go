package services

import (
	"context"
	"time"

	"github.com/anstrom/scanorama/internal/products"
)

// ContributionReport deliberately excludes local results and observations.
type ContributionReport struct {
	Decision        products.ContributionDecision `json:"decision"`
	Reason          string                        `json:"reason"`
	MissingEvidence string                        `json:"missing_evidence"`
	ProductID       string                        `json:"product_id,omitempty"`
	Privacy         string                        `json:"privacy"`
	Impact          *ContributionSummary          `json:"impact,omitempty"`
	Export          *ContributionExport           `json:"export,omitempty"`
}

// ContributionExport contains only public files and publication instructions.
type ContributionExport struct {
	Patch         *products.ContributionPatch `json:"patch"`
	Diff          string                      `json:"diff"`
	CommitMessage string                      `json:"commit_message"`
	Destination   string                      `json:"destination"`
	Instructions  string                      `json:"instructions"`
}

// Report builds and evaluates one server-owned draft with the same target
// observations. No independently editable candidate crosses the API boundary.
func (s *ContributionService) Report(ctx context.Context, req ContributionRequest) (ContributionReport, error) {
	at := time.Now()
	draft, target, err := s.draft(ctx, req, at)
	if err != nil {
		return ContributionReport{}, err
	}
	report := ContributionReport{
		Decision: draft.Decision, Reason: draft.Reason, MissingEvidence: draft.MissingEvidence,
		ProductID: draft.ProductID,
		Privacy:   "No files exported. A hosted assistant may already know inventory from earlier tools.",
	}
	if draft.Patch == nil {
		return report, nil
	}
	preview, err := s.evaluate(ctx, req.Target, draft, target, at)
	if err != nil {
		return ContributionReport{}, err
	}
	summary, err := preview.SummaryFor(draft.Patch)
	if err != nil {
		return ContributionReport{}, err
	}
	diff, err := draft.Patch.UnifiedDiff()
	if err != nil {
		return ContributionReport{}, err
	}
	report.Impact = &summary
	report.Privacy = "Public label checks passed. Only public catalog data, confirmed labels and synthetic fixtures " +
		"are used in the patch. Review for private identifiers. Publishing may associate your GitHub identity " +
		"with this product. A hosted assistant may already know inventory from earlier tools."
	report.Export = &ContributionExport{
		Patch: draft.Patch, Diff: diff, CommitMessage: "feat(products): recognize " + draft.ProductID,
		Destination: "https://github.com/anstrom/scanorama (main)",
		Instructions: "Show the exact diff, commit message, destination, PR title and body, privacy and impact. " +
			"Never submit from Scanorama or give it GitHub credentials. Require explicit approval in your separate " +
			"GitHub client before pushing or publishing. Keep the request, host ID, impact and conversation private. " +
			"Publish only the files and commit message with the proposed PR title and body. Add Closes #NNN " +
			"using the actual issue number before approval. In your fork, create a branch from main, open it " +
			"in github.dev, copy both files to their paths and stage both in Source Control. Review both diffs " +
			"before committing. File edits or baseline mismatches require a fresh preview.",
	}
	return report, nil
}
