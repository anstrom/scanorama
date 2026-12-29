package evidencerules

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	maxContributionFiles = 3
	maxContributionBytes = 64 << 10
)

// contributionRoots are the directories whose files must equal the reviewed ones,
// apart from the contribution itself.
var contributionRoots = []string{
	catalogRoot, packageRoot + "/rules", packageRoot + "/shared", packageRoot + "/fixtures",
}

// ValidateContribution compares two complete checkouts. The trusted checkout
// must be the one that built this binary. Never relay filesystem or parser
// errors to CI logs: even filenames and YAML comments can contain private data.
func ValidateContribution(trusted, candidate fs.FS) (string, error) {
	if err := checkRepository(trusted, candidate); err != nil {
		return "", err
	}
	source, err := bundledSource()
	if err != nil {
		return "", err
	}
	return source.validate(candidate)
}

func (s *contributionSource) validate(repo fs.FS) (string, error) {
	changes, err := s.changes(repo)
	if err != nil {
		return "", err
	}
	if len(changes) == 0 {
		return "", errors.New("no contribution found relative to the compiled baseline")
	}
	product, err := s.checkCatalogChanges(changes)
	if err != nil {
		return "", err
	}
	draft := s.reproduce(changes, product)
	if draft.Patch == nil {
		return "", errors.New("ineligible product, conflicting match or fixture regression")
	}
	// Exact regeneration also protects comments, provenance, existing rules and
	// counterexamples that a semantic YAML comparison would discard.
	if len(changes) != len(draft.Patch.Files) || slices.ContainsFunc(draft.Patch.Files, func(f ContributionFile) bool {
		return string(changes[f.Path]) != f.Content
	}) {
		return "", errors.New("files differ from the permitted public draft")
	}
	return fmt.Sprintf("%s %s: positive unresolved -> %s, near miss and insufficient evidence unresolved, "+
		"baseline fixtures unchanged", draft.Decision, draft.ProductID, draft.ProductID), nil
}

// checkCatalogChanges validates a new entry against all reviewed products.
// Public amendments leave the catalog entry byte-for-byte intact.
func (s *contributionSource) checkCatalogChanges(changes map[string][]byte) (productcatalog.Product, error) {
	var product productcatalog.Product
	for _, name := range slices.Sorted(maps.Keys(changes)) {
		if !strings.HasPrefix(name, catalogRoot+"/") {
			continue
		}
		decoded, err := productcatalog.Decode(changes[name])
		if err != nil {
			return product, errors.New("invalid product schema")
		}
		if original, ok := s.bundle.entries[strings.TrimSuffix(path.Base(name), ".yaml")]; ok &&
			name == catalogRoot+"/"+original.Product.Path() {
			if decoded.ID != original.Product.ID || decoded.Kind != original.Product.Kind ||
				decoded.Name != original.Product.Name {
				return product, fmt.Errorf("reviewed product %s was renamed", original.Product.ID)
			}
			return product, fmt.Errorf("public drafts cannot edit reviewed catalog entry %s", original.Product.ID)
		}
		if product.ID != "" || name != catalogRoot+"/"+decoded.Path() {
			return product, errors.New("expected one new product at its canonical catalog path")
		}
		if err := productcatalog.Validate(append(slices.Clone(s.bundle.products), decoded)); err != nil {
			if errors.Is(err, productcatalog.ErrExcluded) {
				return product, errors.New("product name, ID or alias is excluded")
			}
			return product, errors.New("conflicting product ID, name, alias or relation")
		}
		if !validPublicIdentity(decoded.Vendor, decoded.Name) {
			return product, errors.New("product requires public vendor and product labels")
		}
		product = decoded
	}
	return product, nil
}

// reproduce derives the confirmed identity from the changed rule and drafts
// the contribution again. This also checks the title used for an amendment.
func (s *contributionSource) reproduce(changes map[string][]byte, product productcatalog.Product) ContributionDraft {
	var file ruleFile
	for name, data := range changes {
		if path.Dir(name) == packageRoot+"/rules" && (file.Target != "" || decodeYAML(data, &file) != nil) {
			return ContributionDraft{}
		}
	}
	if file.Target == "" || len(file.Rules) == 0 {
		return ContributionDraft{}
	}
	title := file.Rules[len(file.Rules)-1].Pattern
	if entry, ok := s.bundle.entries[file.Target]; ok {
		product = entry.Product
		// An amendment keeps the original metadata even when the contributor
		// confirmed an alias or different casing.
		if len(title) >= len(product.Vendor) {
			product.Vendor = title[:len(product.Vendor)]
			product.Name = withoutVendor(product.Vendor, title)
			if publicTitle(product.Vendor, product.Name) != title ||
				!validPublicIdentity(product.Vendor, product.Name) {
				product.Name = title
			}
		}
	}
	example := fixture{Observations: []fixtureData{{Port: 1, Signals: Signals{SignalHTTPTitle: {title}}}}}
	draft, err := s.draft(context.Background(), ContributionInput{
		ConfirmedPublicIdentity: true, Kind: product.Kind, Vendor: product.Vendor, Product: product.Name,
		Observations: example.observations(),
	})
	if err != nil {
		return ContributionDraft{}
	}
	return draft
}

func (s *contributionSource) changes(repo fs.FS) (map[string][]byte, error) {
	missing := maps.Clone(s.files)
	changes := make(map[string][]byte)
	// Walk from the repository root so even symlinked ancestors are rejected.
	err := fs.WalkDir(repo, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return errors.New("cannot read candidate catalog data")
		}
		compare, skip := contributionPath(name, entry)
		if !compare {
			return skip
		}
		data, err := readContributionFile(repo, name, entry)
		if err != nil {
			return err
		}
		original, exists := missing[name]
		delete(missing, name)
		if !exists || !bytes.Equal(original, data) {
			changes[name] = data
			if len(changes) > maxContributionFiles {
				return errors.New("a public draft can change at most three data files")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i := range s.bundle.products {
		p := &s.bundle.products[i]
		if _, removed := missing[catalogRoot+"/"+p.Path()]; removed {
			return nil, fmt.Errorf("reviewed product %s was removed or moved", p.ID)
		}
	}
	if len(missing) != 0 {
		return nil, errors.New("a reviewed rule or fixture file was removed or moved")
	}
	return changes, nil
}

func readContributionFile(repo fs.FS, name string, entry fs.DirEntry) ([]byte, error) {
	info, err := entry.Info()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&executable != 0 {
		return nil, errors.New("contribution data must be regular non-executable files")
	}
	sizeError := errors.New("contribution data exceeds 64 KiB per file")
	if info.Size() > maxContributionBytes {
		return nil, sizeError
	}
	file, err := repo.Open(name)
	if err != nil {
		return nil, errors.New("cannot open contribution data")
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxContributionBytes+1))
	if err != nil {
		return nil, errors.New("cannot read contribution data")
	}
	if len(data) > maxContributionBytes {
		return nil, sizeError
	}
	return data, nil
}

// contributionPath says whether to compare a file. Everything outside the
// contribution roots is skipped.
func contributionPath(name string, entry fs.DirEntry) (compare bool, skip error) {
	for _, root := range contributionRoots {
		if name == "." || name == root || strings.HasPrefix(root, name+"/") {
			if !entry.IsDir() {
				return false, fs.ErrInvalid
			}
			return false, nil
		}
		if strings.HasPrefix(name, root+"/") {
			return !entry.IsDir(), nil
		}
	}
	if entry.IsDir() {
		return false, fs.SkipDir
	}
	return false, nil
}

// UnifiedDiff compares the files with the bundled originals. It keeps all
// context so a reviewer can see exactly what is amended.
func (p *ContributionPatch) UnifiedDiff() (string, error) {
	source, err := bundledSource()
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, file := range p.Files {
		original, exists := source.files[file.Path]
		fmt.Fprintf(&out, "diff --git a/%s b/%s\n", file.Path, file.Path)
		if exists {
			fmt.Fprintf(&out, "--- a/%s\n", file.Path)
		} else {
			out.WriteString("new file mode 100644\n--- /dev/null\n")
		}
		fmt.Fprintf(&out, "+++ b/%s\n", file.Path)
		writeReplacement(&out, string(original), file.Content)
	}
	return out.String(), nil
}

func writeReplacement(out *strings.Builder, before, after string) {
	old := slices.Collect(strings.Lines(before))
	next := slices.Collect(strings.Lines(after))
	start := 1
	if len(old) == 0 {
		start = 0
	}
	fmt.Fprintf(out, "@@ -%d,%d +1,%d @@\n", start, len(old), len(next))
	for len(old) > 0 && len(next) > 0 && old[0] == next[0] {
		out.WriteString(" " + old[0])
		old, next = old[1:], next[1:]
	}
	for _, line := range old {
		out.WriteString("-" + line)
		if !strings.HasSuffix(line, "\n") {
			out.WriteString("\n\\ No newline at end of file\n")
		}
	}
	// Generated YAML always ends in a newline.
	for _, line := range next {
		out.WriteString("+" + line)
	}
}
