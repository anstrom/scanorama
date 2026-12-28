package evidencerules

import (
	"bytes"
	"errors"
	"fmt"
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

// ValidateContribution checks a complete candidate repository against the data
// compiled into this binary. Never relay filesystem or parser errors to CI
// logs: even a filename or YAML comment can contain private data.
func ValidateContribution(repo fs.FS) (string, error) {
	source, err := bundledSource()
	if err != nil {
		return "", err
	}
	return source.validate(repo)
}

func (s *contributionSource) validate(repo fs.FS) (string, error) {
	changes, err := s.changes(repo)
	if err != nil {
		return "", errors.New("cannot compare catalog data with the trusted baseline")
	}
	if len(changes) == 0 {
		return "", errors.New("no contribution found relative to the compiled baseline")
	}
	draft := s.reproduce(changes)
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

// reproduce derives the confirmed identity from the changed files and drafts
// the contribution again.
func (s *contributionSource) reproduce(changes map[string][]byte) ContributionDraft {
	var file ruleFile
	var product productcatalog.Product
	for name, data := range changes {
		switch {
		case strings.HasPrefix(name, catalogRoot+"/"):
			decoded, err := productcatalog.Decode(data)
			if err != nil {
				return ContributionDraft{}
			}
			product = decoded
		case path.Dir(name) == packageRoot+"/rules":
			if file.Target != "" || decodeYAML(data, &file) != nil {
				return ContributionDraft{}
			}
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
		}
	}
	example := fixture{Observations: []fixtureData{{Port: 1, Signals: Signals{SignalHTTPTitle: {title}}}}}
	draft, err := s.draft(ContributionInput{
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
			return err
		}
		compare, skip := contributionPath(name, entry)
		if !compare {
			return skip
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxContributionBytes {
			return fs.ErrInvalid
		}
		data, err := fs.ReadFile(repo, name)
		if err != nil {
			return err
		}
		original, exists := missing[name]
		delete(missing, name)
		if !exists || !bytes.Equal(original, data) {
			changes[name] = data
			if len(changes) > maxContributionFiles {
				return fs.ErrInvalid
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(missing) != 0 {
		return nil, fs.ErrNotExist
	}
	return changes, nil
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
