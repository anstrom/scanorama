package evidencerules

import (
	"errors"
	"fmt"
	"os"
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
	// OmittedLayer identifies a layer missing from this catalog since startup.
	// A failed reload keeps the previous catalog and its OmittedLayer.
	OmittedLayer Source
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
	// Only a directory absent from the start may be created on first save.
	initialized bool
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
		return nil, errSameDirectory
	}
	input, err := store.load()
	if err != nil {
		return nil, err
	}
	if errors.Is(input.adminErr, errSameDirectory) {
		return nil, errSameDirectory
	}
	store.active = input.startup()
	return store, nil
}

// load never creates a directory, even for the first list or preview. Once
// opened, a missing directory indicates a failed reload, not an empty layer.
// The caller holds mu or is constructing the store.
func (s *Store) load() (storeInputs, error) {
	root, err := openExistingPrivate(s.dir)
	if !s.initialized && errors.Is(err, os.ErrNotExist) {
		if err := s.checkParents(); err != nil {
			return storeInputs{}, err
		}
		return s.readInputs(nil), nil
	}
	if err != nil {
		return storeInputs{}, err
	}
	defer func() { _ = root.Close() }()
	s.initialized = true
	return s.readInputs(root), nil
}

// Until products.d exists, its identity is the resolved parent and base name.
// Stat follows links in either parent. A missing work directory is always an
// error, even on installations without administrator rules.
func (s *Store) checkParents() error {
	work, err := os.Stat(filepath.Dir(s.dir))
	if err != nil {
		return err
	}
	if s.adminDir == "" || filepath.Base(s.adminDir) != filepath.Base(s.dir) {
		return nil
	}
	admin, err := os.Stat(filepath.Dir(s.adminDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if os.SameFile(work, admin) {
		return errSameDirectory
	}
	return nil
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
	input, err := s.load()
	if err != nil {
		return s.failReload(SourcePrivate, err)
	}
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
	s.mu.Lock()
	input, err := s.load()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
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
	_, err := s.SaveRevision(preview)
	return err
}

// SaveRevision returns the revision committed by this call, before releasing
// the store lock to other writers or reloads.
func (s *Store) SaveRevision(preview *Preview) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.save(preview); err != nil {
		return "", err
	}
	return s.active.Revision, nil
}

func (s *Store) openForSave() (*os.Root, error) {
	// A dangling administrator link could start resolving as soon as we
	// create the private directory. Refuse it before touching that path.
	admin, err := openAdministrator(s.adminDir, nil)
	if err != nil {
		return nil, err
	}
	if admin != nil {
		defer func() { _ = admin.Close() }()
	}
	open := openExistingPrivate
	if !s.initialized {
		if err := s.checkParents(); err != nil {
			return nil, err
		}
		open = openPrivateRoot
	}
	root, err := open(s.dir)
	if err != nil {
		return nil, err
	}
	s.initialized = true
	// Even creating the lock must wait for this check. readInputs checks
	// again under the lock in case the administrator link changed.
	if admin != nil {
		if err := checkDirectories(admin, root); err != nil {
			return nil, errors.Join(err, root.Close())
		}
	}
	return root, nil
}

func (s *Store) save(preview *Preview) error {
	if preview == nil || preview.store != s {
		return errors.New("the preview must come from this store")
	}
	root, err := s.openForSave()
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
