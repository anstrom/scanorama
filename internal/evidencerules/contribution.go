package evidencerules

import (
	"context"
	"errors"
	"io/fs"
	"net/netip"
	"path"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// ContributionInput separates the identity that the user confirmed as public
// from untrusted stored observations. The observations only verify the draft;
// nothing of them is copied into it.
type ContributionInput struct {
	Kind                    productcatalog.Kind
	Vendor                  string
	Product                 string
	ConfirmedPublicIdentity bool
	Observations            []Observation
}

// ContributionDecision is the result of the public eligibility check.
type ContributionDecision string

const (
	ContributionNew            ContributionDecision = "new"
	ContributionAmend          ContributionDecision = "amend"
	ContributionAlreadyCovered ContributionDecision = "already-covered"
	ContributionKeepLocal      ContributionDecision = "keep-local"
)

// ContributionDraft is a decision and, if a contribution is possible, the exact
// files. Reason and MissingEvidence never quote rejected input.
type ContributionDraft struct {
	Decision        ContributionDecision
	Reason          string
	MissingEvidence string
	ProductID       string
	Patch           *ContributionPatch
	candidate       *Catalog
	labels          []string // see LocalNames
}

// LocalNames returns the new public names in the files that are also names of a
// host, as the user confirmed them. A host name can be private, but many devices
// announce their model as their own name. names can include DNS names and
// addresses. Names that the public catalog already has are no concern.
func (d *ContributionDraft) LocalNames(names []string, observations []Observation) []string {
	known := make(map[string]bool)
	add := func(name string) {
		known[productcatalog.JoinedName(name)] = true
		if _, err := netip.ParseAddr(name); err != nil {
			host, _, _ := strings.Cut(name, ".")
			known[productcatalog.JoinedName(host)] = true
		}
	}
	for _, name := range names {
		add(name)
	}
	for i := range observations {
		for _, name := range observations[i].Signals[SignalHostname] {
			add(name)
		}
	}
	return slices.DeleteFunc(slices.Clone(d.labels), func(label string) bool {
		return !known[productcatalog.JoinedName(label)]
	})
}

// Candidate returns the bundled catalog with the draft applied.
func (d *ContributionDraft) Candidate() *Catalog { return d.candidate }

// ContributionPatch is a set of complete files relative to the repository root.
type ContributionPatch struct {
	Version            int                `json:"version" validate:"required"`
	BaseRulesHash      string             `json:"base_rules_hash" validate:"required"`
	CandidateRulesHash string             `json:"candidate_rules_hash" validate:"required"`
	Provenance         string             `json:"provenance" validate:"required"`
	Files              []ContributionFile `json:"files" validate:"required"`
	PRTitle            string             `json:"pr_title" validate:"required"`
	PRDescription      string             `json:"pr_body" validate:"required"`
}

// ContributionFile is one complete file of a data-only contribution.
type ContributionFile struct {
	Path    string `json:"path" validate:"required"`
	Content string `json:"content" validate:"required"`
}

const (
	contributionVersion    = 2
	catalogRoot            = "internal/identity/assets/catalog"
	packageRoot            = "internal/evidencerules"
	contributionProvider   = "contribution"
	contributionProvenance = "Public vendor and product identity confirmed firsthand by the contributor."
)

// CompleteFor checks that a received patch has the files of a draft for this
// public identity. The server remains responsible for eligibility.
func (p *ContributionPatch) CompleteFor(kind productcatalog.Kind, id, vendor, product string) bool {
	if p == nil || p.Version != contributionVersion || p.BaseRulesHash == "" || p.CandidateRulesHash == "" ||
		p.Provenance == "" || p.PRTitle == "" || p.PRDescription == "" || id == "" || strings.ContainsAny(id, "/\\") {
		return false
	}
	want := []string{
		packageRoot + "/rules/" + id + ".yaml",
		packageRoot + "/" + contributionFixturePath(id, publicTitle(vendor, product)),
	}
	if len(p.Files) > len(want) {
		want = slices.Insert(want, 0, catalogRoot+"/"+productcatalog.Product{Kind: kind, ID: id}.Path())
	}
	return slices.EqualFunc(p.Files, want, func(file ContributionFile, name string) bool {
		return file.Path == name && file.Content != ""
	})
}

// contributionSource is the reviewed data that drafts build on. It has no local
// rules, so a draft cannot disclose any.
type contributionSource struct {
	bundle   *bundle
	files    map[string][]byte // by repository path
	fixtures []fixture
}

var bundledSource = sync.OnceValues(func() (*contributionSource, error) {
	b, err := loadBundle()
	if err != nil {
		return nil, errors.New("cannot load the public product catalog")
	}
	catalog, err := identity.CatalogFiles()
	if err != nil {
		return nil, errors.New("cannot load the public product catalog")
	}
	return newContributionSource(b, catalog, bundledRules, fixtureFiles)
})

// newContributionSource takes <kind>/<id>.yaml, rules/ with shared/, and fixtures/.
func newContributionSource(b *bundle, catalog, rules, fixtures fs.FS) (*contributionSource, error) {
	source := &contributionSource{bundle: b, files: make(map[string][]byte)}
	for _, from := range []struct {
		root  string
		files fs.FS
	}{{catalogRoot, catalog}, {packageRoot, rules}, {packageRoot, fixtures}} {
		err := fs.WalkDir(from.files, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			source.files[path.Join(from.root, name)], err = fs.ReadFile(from.files, name)
			return err
		})
		if err != nil {
			return nil, errors.New("cannot read the catalog baseline")
		}
	}
	var err error
	if source.fixtures, err = readFixtures(fixtures); err != nil {
		return nil, errors.New("cannot load the public fixtures")
	}
	return source, nil
}

// DraftContribution builds a draft against the bundled catalog. It reads no
// local rules, writes no files and submits nothing. Before anyone sees the
// files, the caller must compare LocalNames with the whole inventory.
func DraftContribution(input ContributionInput) (ContributionDraft, error) {
	return DraftContributionContext(context.Background(), input)
}

// DraftContributionContext stops matching the inventory when the request ends.
func DraftContributionContext(ctx context.Context, input ContributionInput) (ContributionDraft, error) {
	source, err := bundledSource()
	if err != nil {
		return ContributionDraft{}, err
	}
	return source.draft(ctx, input)
}

func keepLocal(reason, missing string) ContributionDraft {
	return ContributionDraft{Decision: ContributionKeepLocal, Reason: reason, MissingEvidence: missing}
}

func (s *contributionSource) draft(ctx context.Context, input ContributionInput) (ContributionDraft, error) {
	if !input.ConfirmedPublicIdentity || !validPublicIdentity(input.Vendor, input.Product) ||
		!validKind(input.Kind) {
		return keepLocal("A public kind, vendor and product name are required.",
			"Confirm the kind and short public vendor and product names separately from device observations."), nil
	}
	result, err := s.bundle.catalog.EvaluateContext(ctx, input.Observations)
	if err != nil {
		if ctx.Err() != nil {
			return ContributionDraft{}, ctx.Err()
		}
		return ContributionDraft{}, errors.New("cannot evaluate the stored evidence")
	}
	product, ambiguous := s.findProduct(&input)
	suggested, conflicting := suggestedProduct(&result, input.Kind, product.ID)
	if ambiguous || conflicting {
		return keepLocal("The public catalog or stored evidence indicates conflicting products.",
			"Confirm a single product and supply distinguishing public evidence."), nil
	}
	if suggested {
		return ContributionDraft{
			Decision: ContributionAlreadyCovered, ProductID: product.ID,
			Reason: "The bundled rules already suggest the confirmed product.",
		}, nil
	}
	title := publicTitle(input.Vendor, input.Product)
	model := withoutVendor(input.Vendor, input.Product)
	if model == "" || product.ID == "" && genericPublicLabel(model) || !hasTitle(input.Observations, title) {
		return keepLocal("The stored observations lack a distinguishing public product title.",
			"Supply a stored HTTP title exactly matching the confirmed public vendor and product."), nil
	}
	if product.ID != "" {
		return s.build(ctx, &product, title, input.Observations, ContributionAmend)
	}
	return s.draftProduct(ctx, &input, title)
}

func (s *contributionSource) draftProduct(
	ctx context.Context, input *ContributionInput, title string,
) (ContributionDraft, error) {
	product := productcatalog.Product{
		Kind: input.Kind, ID: publicID(title), Name: input.Product, Vendor: input.Vendor,
		Source: productcatalog.Source{Provider: contributionProvider},
	}
	err := productcatalog.Validate(append(slices.Clone(s.bundle.products), product))
	if errors.Is(err, productcatalog.ErrExcluded) {
		return keepLocal("Review keeps this name out of the public catalog: it names a shared technology, a "+
			"vendor role or another spelling.", "Confirm the public name of one product."), nil
	}
	if err != nil {
		return keepLocal("The proposed public product collides with an existing one.",
			"Choose the existing public product identity or confirm its distinct public name."), nil
	}
	draft, err := s.build(ctx, &product, title, input.Observations, ContributionNew)
	draft.labels = s.newLabels(input.Vendor, input.Product, title)
	return draft, err
}

// newLabels returns the different names that would become public with a product.
func (s *contributionSource) newLabels(vendor, product, title string) []string {
	labels := []string{product, withoutVendor(vendor, product), title}
	if !slices.ContainsFunc(s.bundle.products, func(p productcatalog.Product) bool {
		return strings.EqualFold(p.Vendor, vendor)
	}) {
		labels = append(labels, vendor)
	}
	seen := make(map[string]bool)
	return slices.DeleteFunc(labels, func(label string) bool {
		joined := productcatalog.JoinedName(label)
		repeated := seen[joined]
		seen[joined] = true
		return repeated
	})
}

func validKind(kind productcatalog.Kind) bool {
	return kind == productcatalog.Hardware || kind == productcatalog.OS || kind == productcatalog.Software
}

// suggestedProduct compares what the reviewed rules already say with the
// confirmed product. Other software may run next to the confirmed one.
func suggestedProduct(result *Result, kind productcatalog.Kind, id string) (found, conflicting bool) {
	answers := result.Answers()
	for i := range answers {
		answer := &answers[i]
		if answer.Kind != kind {
			continue
		}
		switch {
		case id != "" && answer.ProductID() == id:
			found = true
		case kind != productcatalog.Software:
			conflicting = true
		}
	}
	return found, conflicting
}

func (s *contributionSource) findProduct(input *ContributionInput) (match productcatalog.Product, ambiguous bool) {
	label := publicTitle(input.Vendor, input.Product)
	for i := range s.bundle.products {
		p := &s.bundle.products[i]
		if p.Kind != input.Kind || !strings.EqualFold(p.Vendor, input.Vendor) ||
			!slices.ContainsFunc(append([]string{p.Name}, p.Aliases...), func(name string) bool {
				return strings.EqualFold(publicTitle(input.Vendor, name), label)
			}) {
			continue
		}
		if match.ID != "" {
			return productcatalog.Product{}, true
		}
		match = *p
	}
	return match, false
}

func hasTitle(observations []Observation, expected string) bool {
	return slices.ContainsFunc(observations, func(o Observation) bool {
		return slices.ContainsFunc(o.Signals[SignalHTTPTitle], func(title string) bool {
			return strings.TrimSpace(title) == expected
		})
	})
}

func (s *contributionSource) build(
	ctx context.Context, product *productcatalog.Product, title string, observations []Observation,
	decision ContributionDecision,
) (ContributionDraft, error) {
	files, candidate, err := s.proposal(product, title, decision)
	if err != nil {
		return ContributionDraft{}, err
	}
	result, err := candidate.EvaluateContext(ctx, observations)
	if err != nil {
		if ctx.Err() != nil {
			return ContributionDraft{}, ctx.Err()
		}
		return ContributionDraft{}, errors.New("cannot evaluate the proposed rule")
	}
	if found, conflicting := suggestedProduct(&result, product.Kind, product.ID); !found || conflicting {
		return keepLocal("The proposed rule cannot identify a single product from the stored evidence.",
			"Supply a title that distinguishes this product from shared platforms and other products."), nil
	}
	fixturePath := packageRoot + "/" + contributionFixturePath(product.ID, title)
	if _, used := s.files[fixturePath]; used {
		return keepLocal("The proposed fixture path is already in use.",
			"Review the existing fixture before proposing a new public rule."), nil
	}
	added := contributionFixtures(product, title)
	if !checkFixtures(candidate, s.fixtures) || !checkFixtures(candidate, added) {
		return keepLocal("The proposed rule changes an existing fixture or fails its synthetic checks.",
			"Use a more specific public product title."), nil
	}
	data, err := encodeYAML(added)
	if err != nil {
		return ContributionDraft{}, err
	}
	files = append(files, ContributionFile{Path: fixturePath, Content: data})
	return ContributionDraft{
		Decision: decision, ProductID: product.ID, candidate: candidate,
		Reason: "A confirmed public HTTP title uniquely identifies the product and passes the public fixtures.",
		Patch: &ContributionPatch{
			Version: contributionVersion, BaseRulesHash: s.bundle.catalog.RulesHash(),
			CandidateRulesHash: candidate.RulesHash(),
			Provenance:         contributionProvenance, Files: files,
			PRTitle: "feat(evidencerules): recognize " + title,
			PRDescription: "Use the confirmed public product title as exact HTTP title evidence. " +
				"Run the synthetic positive, near-miss, and insufficient-evidence fixtures against the public catalog.",
		},
	}, nil
}

// proposal renders the catalog and rule files and loads them together with the
// reviewed ones, exactly as a build would.
func (s *contributionSource) proposal(
	product *productcatalog.Product, title string, decision ContributionDecision,
) ([]ContributionFile, *Catalog, error) {
	files := make([]ContributionFile, 0)
	products := slices.Clone(s.bundle.products)
	if decision == ContributionNew {
		data, err := encodeYAML(product)
		if err != nil {
			return nil, nil, err
		}
		decoded, err := productcatalog.Decode([]byte(data))
		if err != nil {
			return nil, nil, errors.New("cannot validate the proposed product")
		}
		products = append(products, decoded)
		files = append(files, ContributionFile{Path: catalogRoot + "/" + product.Path(), Content: data})
	}
	name := "rules/" + product.ID + ".yaml"
	rules, err := s.renderRules(name, product.ID, Rule{SignalHTTPTitle, OperatorExact, title})
	if err != nil {
		return nil, nil, err
	}
	extended, err := bundleOf(products)
	if err != nil {
		return nil, nil, errors.New("cannot validate the proposed product")
	}
	added, err := extended.decodeFile(name, []byte(rules))
	if err != nil {
		return nil, nil, errors.New("cannot validate the proposed rule")
	}
	extended.definitions = append(slices.DeleteFunc(slices.Clone(s.bundle.definitions), func(def definition) bool {
		return def.productID == product.ID
	}), added)
	extended.complete()
	return append(files, ContributionFile{Path: packageRoot + "/" + name, Content: rules}), extended.catalog, nil
}

// renderRules appends to the original file, with its comments, or starts one.
func (s *contributionSource) renderRules(name, target string, rule Rule) (string, error) {
	data, exists := s.files[packageRoot+"/"+name]
	if !exists {
		return encodeYAML(struct {
			Target     string
			Provenance string
			Rules      []Rule
		}{target, contributionProvenance, []Rule{rule}})
	}
	var document, added yaml.Node
	if yaml.Unmarshal(data, &document) != nil || added.Encode(rule) != nil {
		return "", errors.New("cannot read the bundled rules for amendment")
	}
	fields := document.Content[0]
	for i := 0; i < len(fields.Content); i += 2 {
		if fields.Content[i].Value == "rules" {
			fields.Content[i+1].Content = append(fields.Content[i+1].Content, &added)
		}
	}
	return encodeYAML(&document)
}

func encodeYAML(value any) (string, error) {
	var output strings.Builder
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(value); err != nil {
		return "", errors.New("cannot encode the public contribution")
	}
	return output.String(), nil
}
