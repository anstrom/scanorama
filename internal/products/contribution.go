package products

import (
	"errors"
	"io/fs"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ContributionInput separates the user's confirmed public identity from
// untrusted stored observations. A caller must obtain confirmation before
// setting ConfirmedPublicIdentity. Observations are used only for verification.
type ContributionInput struct {
	Manufacturer            string
	Product                 string
	ConfirmedPublicIdentity bool
	Observed                Signals
}

// ContributionDecision describes the result of the public eligibility check.
type ContributionDecision string

const (
	ContributionNew            ContributionDecision = "new"
	ContributionAmend          ContributionDecision = "amend"
	ContributionAlreadyCovered ContributionDecision = "already-covered"
	ContributionKeepLocal      ContributionDecision = "keep-local"
)

// ContributionDraft contains a public decision and, when eligible, the exact
// proposed files. Reasons and missing evidence never quote rejected input.
type ContributionDraft struct {
	Decision        ContributionDecision
	Reason          string
	MissingEvidence string
	ProductID       string
	Patch           *ContributionPatch
	candidate       *Catalog
}

// Candidate returns the immutable catalog represented by an eligible draft.
func (d ContributionDraft) Candidate() *Catalog { return d.candidate }

// ContributionPatch is a set of complete file replacements/additions rooted
// at the repository. Patch and schema versions describe independent formats.
type ContributionPatch struct {
	Version            int                `json:"version"`
	SchemaVersion      int                `json:"schema_version"`
	BaseRulesHash      string             `json:"base_rules_hash"`
	CandidateRulesHash string             `json:"candidate_rules_hash"`
	Provenance         string             `json:"provenance"`
	Files              []ContributionFile `json:"files"`
	PRTitle            string             `json:"pr_title"`
	PRDescription      string             `json:"pr_body"`
}

// ContributionFile is one complete file in a data-only contribution.
type ContributionFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

const (
	contributionPatchVersion = 1
	publicTitleSignal        = "http_title"
	contributionRoot         = "internal/products/"
	contributionProvenance   = "Public manufacturer and product identity confirmed firsthand by the contributor."
)

// CompleteFor checks the wire format against the requested public identity.
// Eligibility and inventory validation remain the server's responsibility.
func (p *ContributionPatch) CompleteFor(id, manufacturer, product string) bool {
	const fileCount = 2
	if p == nil || p.Version != contributionPatchVersion || p.SchemaVersion != SchemaVersion ||
		p.BaseRulesHash == "" || p.CandidateRulesHash == "" || p.Provenance == "" ||
		p.PRTitle == "" || p.PRDescription == "" || len(p.Files) != fileCount ||
		id == "" || strings.ContainsAny(id, "/\\") {
		return false
	}
	title := publicProductTitle(manufacturer, product)
	definition, fixture := p.Files[0], p.Files[1]
	return definition.Path == contributionRoot+"products/"+id+".yaml" && definition.Content != "" &&
		fixture.Path == contributionRoot+contributionFixturePath(id, title) && fixture.Content != ""
}

// DraftContribution verifies the proposed public identity and builds a draft
// against the embedded catalog. It neither reads private state nor writes files.
func DraftContribution(input ContributionInput) (ContributionDraft, error) {
	source := contributionSource{definitions: embedded, fixtures: fixtureFiles}
	return source.draft(input)
}

type contributionSource struct {
	definitions fs.FS
	fixtures    fs.FS
}

func (source contributionSource) draft(input ContributionInput) (ContributionDraft, error) {
	if !input.ConfirmedPublicIdentity || !validPublicLabel(input.Manufacturer) || !validPublicLabel(input.Product) {
		return keepLocal("Public manufacturer and product labels are required.",
			"Confirm short public manufacturer and product names separately from device observations."), nil
	}
	baseline, err := loadCatalogFiles(source.definitions)
	if err != nil {
		return ContributionDraft{}, errors.New("cannot load the public product catalog")
	}
	definition, ambiguous := findPublicProduct(baseline, input.Manufacturer, input.Product)
	observed := baseline.Evaluate(input.Observed)
	if ambiguous || observed.Ambiguous || (observed.ProductID != "" && observed.ProductID != definition.ID) {
		return keepLocal("The public catalog or stored evidence indicates conflicting products.",
			"Confirm a single product and supply distinguishing public evidence."), nil
	}
	if observed.ProductID != "" {
		return ContributionDraft{
			Decision: ContributionAlreadyCovered, ProductID: definition.ID,
			Reason: "The embedded catalog already recognizes the confirmed product.",
		}, nil
	}

	title := publicProductTitle(input.Manufacturer, input.Product)
	generic := input.lacksModel(definition.ID == "")
	if generic || !hasExactTitle(input.Observed[publicTitleSignal], title) {
		return keepLocal("The stored observations lack a distinguishing public product title.",
			"Supply a stored HTTP title exactly matching the confirmed public manufacturer and product."), nil
	}
	decision := ContributionAmend
	if definition.ID == "" {
		decision = ContributionNew
		definition = Definition{
			SchemaVersion: SchemaVersion, Kind: KindProduct, ID: publicSlug(title),
			Name: input.Product, Manufacturer: input.Manufacturer,
			Provenance: contributionProvenance,
		}
		collision := slices.ContainsFunc(baseline.definitions, func(existing Definition) bool {
			return existing.ID == definition.ID
		})
		if collision {
			return keepLocal("The proposed public identifier collides with an embedded definition.",
				"Choose the existing public product identity or confirm its distinct public name."), nil
		}
	}
	rule := Rule{Signal: publicTitleSignal, Operator: OperatorExact, Pattern: title, Strength: StrengthStrong}
	return source.buildContribution(baseline, &definition, rule, input.Observed, decision)
}

func keepLocal(reason, missing string) ContributionDraft {
	return ContributionDraft{Decision: ContributionKeepLocal, Reason: reason, MissingEvidence: missing}
}

func findPublicProduct(baseline *Catalog, manufacturer, product string) (Definition, bool) {
	var match Definition
	label := publicProductTitle(manufacturer, product)
	for i := range baseline.definitions {
		definition := &baseline.definitions[i]
		if definition.Kind != KindProduct || !strings.EqualFold(definition.Manufacturer, manufacturer) {
			continue
		}
		if !strings.EqualFold(publicProductTitle(manufacturer, definition.Name), label) &&
			!slices.ContainsFunc(definition.Aliases, func(alias string) bool {
				return strings.EqualFold(publicProductTitle(manufacturer, alias), label)
			}) {
			continue
		}
		if match.ID != "" {
			return Definition{}, true
		}
		match = *definition
	}
	return match, false
}

func hasExactTitle(titles []string, expected string) bool {
	return slices.ContainsFunc(titles, func(title string) bool { return strings.TrimSpace(title) == expected })
}

func (source contributionSource) buildContribution(
	baseline *Catalog, definition *Definition, rule Rule, observations Signals, decision ContributionDecision,
) (ContributionDraft, error) {
	path := definition.canonicalPath()
	data, err := contributionDefinition(source.definitions, definition, rule, decision)
	if err != nil {
		return ContributionDraft{}, err
	}
	candidate, err := baseline.WithDefinition(path, data)
	if err != nil {
		return ContributionDraft{}, errors.New("cannot validate the proposed public definition")
	}
	proposed := candidate.Evaluate(observations)
	if proposed.ProductID != definition.ID || proposed.Ambiguous {
		return keepLocal("The proposed rule cannot identify a single product from the stored evidence.",
			"Supply a title that distinguishes this product from shared platforms and other products."), nil
	}
	newFixtures := syntheticContributionFixtures(definition, rule.Pattern)
	fixturePath := contributionFixturePath(definition.ID, rule.Pattern)
	if _, err := fs.Stat(source.fixtures, fixturePath); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return ContributionDraft{}, errors.New("cannot inspect the public catalog fixtures")
		}
		return keepLocal("The proposed fixture path is already in use.",
			"Review the existing fixture before proposing a new public rule."), nil
	}
	fixtures, err := readCatalogFixtureFiles(source.fixtures)
	if err != nil {
		return ContributionDraft{}, errors.New("cannot load the public catalog fixtures")
	}
	if !checkCatalogFixtures(candidate, fixtures) || !checkCatalogFixtures(candidate, newFixtures) {
		return keepLocal("The proposed rule changes an existing fixture or fails its synthetic checks.",
			"Use a more specific public product title."), nil
	}
	fixtureData, err := yaml.Marshal(newFixtures)
	if err != nil {
		return ContributionDraft{}, errors.New("cannot encode the synthetic contribution fixtures")
	}
	return ContributionDraft{
		Decision: decision, ProductID: definition.ID, candidate: candidate,
		Reason: "A confirmed public HTTP title uniquely identifies the product and passes the catalog fixtures.",
		Patch: &ContributionPatch{
			Version: contributionPatchVersion, SchemaVersion: SchemaVersion,
			BaseRulesHash: baseline.RulesHash(), CandidateRulesHash: candidate.RulesHash(),
			Provenance: contributionProvenance,
			Files: []ContributionFile{
				{Path: contributionRoot + path, Content: string(data)},
				{Path: contributionRoot + fixturePath, Content: string(fixtureData)},
			},
			PRTitle: "Recognize " + rule.Pattern,
			PRDescription: "Use the confirmed public product title as exact HTTP title evidence. " +
				"Run the synthetic positive, near-miss, and insufficient-evidence fixtures against the public catalog.",
		},
	}, nil
}

func (input ContributionInput) lacksModel(newProduct bool) bool {
	model := productWithoutManufacturer(input.Manufacturer, input.Product)
	return model == "" || (newProduct && genericPublicLabel(model))
}
