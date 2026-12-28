package evidencerules

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
)

// ErrStaleRevision means a caller must refresh its snapshot and preview again.
var ErrStaleRevision = errors.New("local rule revision changed")

// ErrInvalidRules marks a private rule set that cannot be activated.
var ErrInvalidRules = errors.New("private rules are invalid")

// ErrNoPreviousRevision means there is no saved revision to restore.
var ErrNoPreviousRevision = errors.New("no previous revision of the private rules is available")

// Snapshot is the active catalog with its local state. Revision covers the
// stored rules and what they build on. After a failed reload, only Diagnostics
// says so: the rest still describes the last valid state.
type Snapshot struct {
	Catalog     *Catalog
	Revision    string
	Private     []LocalRule
	Diagnostics []Diagnostic
	CanRollback bool
}

// Preview is an immutable proposal tied to a revision and the store that made it.
type Preview struct {
	store       *Store
	catalog     *Catalog
	diagnostics []Diagnostic
	revision    string
	rules       []LocalRule
	rollback    bool
}

// Catalog returns the candidate for offline evaluation.
func (p *Preview) Catalog() *Catalog { return p.catalog }

// Diagnostics reports the entries that would not take effect after saving, and
// the bundled products that others would override.
func (p *Preview) Diagnostics() []Diagnostic { return slices.Clone(p.diagnostics) }

// Rules returns an independent copy of the complete private rule set.
func (p *Preview) Rules() []LocalRule { return cloneLocalRules(p.rules) }

// Store manages the private rules in the daemon's work directory.
type Store struct {
	mu       sync.RWMutex
	dir      string
	adminDir string
	bundle   *bundle
	active   Snapshot
}

// OpenStore starts with the layers that are valid. An empty adminDir disables
// the administrator layer. The work directory must exist.
func OpenStore(workDir, adminDir string) (*Store, error) {
	b, err := loadBundle()
	if err != nil {
		return nil, fmt.Errorf("load bundled evidence rules: %w", err)
	}
	return openStore(b, workDir, adminDir)
}

func openStore(b *bundle, workDir, adminDir string) (*Store, error) {
	if workDir == "" {
		return nil, errors.New("a work directory is required for local rules")
	}
	absolute, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve work directory: %w", err)
	}
	if adminDir != "" {
		if adminDir, err = filepath.Abs(adminDir); err != nil {
			return nil, fmt.Errorf("resolve administrator rule directory: %w", err)
		}
	}
	store := &Store{dir: filepath.Join(absolute, localDirName), adminDir: adminDir, bundle: b}
	if store.dir == store.adminDir {
		return nil, errors.New("administrator and private rule directories must be distinct")
	}
	root, err := openPrivateRoot(store.dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	input := store.readInputs(root)
	store.active = input.startup()
	return store, nil
}

// Snapshot returns an independent copy of the active state.
func (s *Store) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := s.active
	result.Private = cloneLocalRules(result.Private)
	result.Diagnostics = slices.Clone(result.Diagnostics)
	return result
}

// Reload reads and validates all layers. If a whole layer fails, the last valid
// state stays active and the diagnostics name the problem. A single private
// entry that is rejected is left out and reported.
func (s *Store) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := openExistingPrivate(s.dir)
	if err != nil {
		return s.failReload(SourcePrivate, err)
	}
	defer func() { _ = root.Close() }()
	input := s.readInputs(root)
	if source, err := input.failure(); err != nil {
		return s.failReload(source, err)
	}
	s.active = input.startup()
	return nil
}

func (s *Store) failReload(source Source, cause error) error {
	s.active.Diagnostics = slices.DeleteFunc(slices.Clone(s.active.Diagnostics), func(d Diagnostic) bool {
		return d.layer
	})
	s.active.Diagnostics = append(s.active.Diagnostics, layerFailure(source, cause))
	return fmt.Errorf("%s rules rejected: %w", source, cause)
}

// Preview validates a complete proposed private rule set against the expected
// revision. It fails if the set rejects an entry that the saved set does not. It
// neither changes the store nor writes a file.
func (s *Store) Preview(expected string, rules []LocalRule) (*Preview, error) {
	return s.preview(expected, rules, false)
}

// PreviewRollback previews the previous private rule set. Entries in it that
// cannot take effect are left out and named in its diagnostics.
func (s *Store) PreviewRollback(expected string) (*Preview, error) {
	return s.preview(expected, nil, true)
}

func (s *Store) preview(expected string, rules []LocalRule, rollback bool) (*Preview, error) {
	root, err := openExistingPrivate(s.dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	input := s.readInputs(root)
	if err := input.checkWrite(expected); err != nil {
		return nil, err
	}
	saved := input.state.Rules
	if rollback {
		if input.state.Previous == nil {
			return nil, ErrNoPreviousRevision
		}
		rules, saved = *input.state.Previous, *input.state.Previous
	}
	candidate, err := input.candidate(rules, saved)
	if err != nil {
		return nil, err
	}
	return &Preview{
		store: s, catalog: candidate.Catalog, diagnostics: candidate.Diagnostics,
		revision: expected, rules: cloneLocalRules(rules), rollback: rollback,
	}, nil
}

// Save activates exactly the rules that were previewed, after checking the
// revision on disk and validating them against the current administrator rules.
// Rules equal to the saved ones keep the revision and the rollback point.
func (s *Store) Save(preview *Preview) error {
	if preview == nil || preview.store != s {
		return errors.New("the preview must come from this store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Writes require the existing directory so an accidental removal cannot
	// cause the store to silently recreate its previously active state.
	root, err := openExistingPrivate(s.dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	lock, err := lockPrivate(root)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	input := s.readInputs(root)
	if err := input.checkWrite(preview.revision); err != nil {
		return err
	}
	saved := input.state.Rules
	if preview.rollback && input.state.Previous != nil {
		saved = *input.state.Previous
	}
	rules := cloneLocalRules(preview.rules)
	candidate, err := input.candidate(rules, saved)
	if err != nil {
		return err
	}
	// Saving the same rules again would make the previous revision a copy of
	// the current one, and leave nothing to roll back to.
	if slices.EqualFunc(rules, input.state.Rules, func(a, b LocalRule) bool { return a.Equal(&b) }) {
		s.active = candidate
		return nil
	}
	previous := cloneLocalRules(input.state.Rules)
	committed, writeErr := writePrivate(root, savedRules{
		Format: StoreFormat, Generation: input.state.Generation + 1, Rules: rules, Previous: &previous,
	})
	if committed != nil {
		candidate.Revision = input.revisionFor(committed)
		candidate.CanRollback = true
		s.active = candidate
	}
	return writeErr
}
