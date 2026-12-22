package products

import (
	"bytes"
	"errors"
	"io/fs"
	"strings"
)

const patchSize = 2
const maxContributionBytes = 64 << 10

// ValidateContribution checks a complete candidate repository against the
// catalog compiled into this binary. Never relay filesystem or parser errors
// to CI logs: even a filename or YAML comment can contain private data.
func ValidateContribution(repo fs.FS) (string, error) {
	source := contributionSource{definitions: embedded, fixtures: fixtureFiles}
	return source.validateContribution(repo)
}

func (source contributionSource) validateContribution(repo fs.FS) (string, error) {
	changes, err := source.contributionChanges(repo)
	if err != nil {
		return "", errors.New("cannot compare catalog data with the trusted baseline")
	}
	if len(changes) == 0 {
		return "", errors.New("no contribution found relative to the compiled baseline")
	}
	if len(changes) != patchSize {
		return "", errors.New("expected one product change and one new synthetic fixture file")
	}
	for path, data := range changes {
		if !strings.HasPrefix(path, "products/") {
			continue
		}
		def, err := ValidateDefinition(path, data)
		if err != nil || len(def.Rules) == 0 {
			return "", errors.New("invalid product schema, path or rules")
		}
		draft := source.reproduceDraft(&def)
		if draft.Patch == nil {
			return "", errors.New("ineligible product, conflicting match or fixture regression")
		}
		// Exact regeneration also protects comments, provenance, existing rules
		// and counterexamples that a semantic YAML comparison would discard.
		for _, file := range draft.Patch.Files {
			if string(changes[strings.TrimPrefix(file.Path, contributionRoot)]) != file.Content {
				return "", errors.New("definition or fixtures differ from the permitted public draft")
			}
		}
		return string(draft.Decision) + " " + draft.ProductID +
			": positive unresolved -> " + draft.ProductID +
			", near miss and insufficient evidence unresolved, baseline fixtures unchanged", nil
	}
	return "", errors.New("missing product definition")
}

func (source contributionSource) reproduceDraft(def *Definition) ContributionDraft {
	title := def.Rules[len(def.Rules)-1].Pattern
	manufacturer, product := def.Manufacturer, def.Name
	// Amendments retain the original metadata even when the contributor
	// confirmed an alias or different casing (e.g. Synology DSM).
	if _, err := fs.Stat(source.definitions, def.canonicalPath()); err == nil && len(title) >= len(manufacturer) {
		manufacturer = title[:len(manufacturer)]
		product = productWithoutManufacturer(manufacturer, title)
	}
	draft, err := source.draft(ContributionInput{
		ConfirmedPublicIdentity: true, Manufacturer: manufacturer, Product: product,
		Observed: Signals{publicTitleSignal: {title}},
	})
	if err != nil {
		return ContributionDraft{}
	}
	return draft
}

func (source contributionSource) contributionChanges(repo fs.FS) (map[string][]byte, error) {
	baseline := map[string][]byte{"schema.json": schemaJSON}
	for _, files := range []fs.FS{source.definitions, source.fixtures} {
		err := fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			baseline[path], err = fs.ReadFile(files, path)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return compareContributionFiles(repo, baseline)
}

func compareContributionFiles(repo fs.FS, baseline map[string][]byte) (map[string][]byte, error) {
	changes := make(map[string][]byte)
	// Walk from the repository root so even symlinked ancestors are rejected.
	err := fs.WalkDir(repo, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		path, skip := catalogDataPath(name, entry)
		if path == "" {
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
		original, exists := baseline[path]
		delete(baseline, path)
		if !exists || !bytes.Equal(original, data) {
			changes[path] = data
			if len(changes) > patchSize {
				return fs.ErrInvalid
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(baseline) != 0 {
		return nil, fs.ErrNotExist
	}
	return changes, nil
}

func catalogDataPath(name string, entry fs.DirEntry) (string, error) {
	switch name {
	case ".", "internal", "internal/products", contributionRoot + "products", contributionRoot + "generic",
		contributionRoot + "platforms", contributionRoot + "testdata", contributionRoot + "testdata/contributions":
		if !entry.IsDir() {
			return "", fs.ErrInvalid
		}
		return "", nil
	}
	path, inside := strings.CutPrefix(name, contributionRoot)
	if inside && (path == "schema.json" || strings.Contains(path, "/")) {
		return path, nil
	}
	if entry.IsDir() {
		return "", fs.SkipDir
	}
	return "", nil
}
