package products

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// ErrStaleRevision means a caller must refresh its snapshot and preview again.
var ErrStaleRevision = errors.New("local catalog revision changed")

// ErrInvalidPrivateRules marks a rule set that cannot be activated.
var ErrInvalidPrivateRules = errors.New("private catalog rules are invalid")

// ErrNoPreviousRevision means there is no saved catalog revision to restore.
var ErrNoPreviousRevision = errors.New("no previous private catalog revision is available")

var localIDPattern = regexp.MustCompile(`^local-[a-z0-9]+(-[a-z0-9]+)*$`)

// Snapshot exposes the active catalog and local-only state. Revision covers
// the persisted rules and their upstream inputs, even when reload failed.
type Snapshot struct {
	Catalog     *Catalog
	Revision    string
	Entries     map[string]CatalogEntry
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

// Diagnostics reports the rules that would not take effect after saving, and
// the embedded definitions that others would replace.
func (p *Preview) Diagnostics() []Diagnostic { return slices.Clone(p.diagnostics) }

// Rules returns an independent copy of the complete private rule set.
func (p *Preview) Rules() []LocalRule { return cloneLocalRules(p.rules) }

// Store manages the private catalog in a configured daemon work directory.
type Store struct {
	mu       sync.RWMutex
	dir      string
	adminDir string
	builtins catalogLayer
	baseID   string
	active   Snapshot
}

// OpenStore starts with the highest valid catalog layers. An empty adminDir
// disables the optional administrator layer. The configured workDir must exist.
func OpenStore(workDir, adminDir string) (*Store, error) {
	if workDir == "" {
		return nil, errors.New("catalog work directory is required")
	}
	absolute, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve catalog work directory: %w", err)
	}
	builtins, err := embeddedLayer()
	if err != nil {
		return nil, err
	}
	if adminDir != "" {
		adminDir, err = filepath.Abs(adminDir)
		if err != nil {
			return nil, fmt.Errorf("resolve administrator catalog directory: %w", err)
		}
	}
	var versions []string
	for _, id := range slices.Sorted(maps.Keys(builtins)) {
		versions = append(versions, builtins[id].entry.Version)
	}
	store := &Store{
		dir: filepath.Join(absolute, localDirName), adminDir: adminDir,
		builtins: builtins, baseID: digest([]byte(strings.Join(versions, ""))),
	}
	if store.dir == store.adminDir {
		return nil, errors.New("administrator and private catalog directories must be distinct")
	}
	root, err := openPrivateRoot(store.dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	input := store.readInputs(root)
	startup, err := input.startup()
	if err != nil {
		return nil, err
	}
	store.active = startup
	return store, nil
}

// Snapshot returns an independent copy of the active view and diagnostics.
func (s *Store) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := s.active
	result.Entries = maps.Clone(result.Entries)
	result.Private = cloneLocalRules(result.Private)
	result.Diagnostics = slices.Clone(result.Diagnostics)
	return result
}

// Reload reads and validates the complete catalog. It keeps the last valid
// catalog when a layer fails and updates local diagnostics and the disk
// revision. A private rule that is rejected is left out and reported only.
func (s *Store) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := openExistingPrivate(s.dir)
	if err != nil {
		slog.Warn("Cannot reload private catalog directory", "cause", CatalogFailureReason(err))
		s.active.Diagnostics = []Diagnostic{{
			Source: SourcePrivate, Message: err.Error(), Recovery: "Restore the private catalog directory and reload.",
		}}
		return err
	}
	defer func() { _ = root.Close() }()
	input := s.readInputs(root)
	view, err := input.startup()
	if err != nil {
		return err
	}
	for _, diagnostic := range view.Diagnostics {
		if diagnostic.layer {
			view.Catalog = s.active.Catalog
			view.Entries = s.active.Entries
			s.active = view
			return errors.New(diagnostic.Message)
		}
	}
	s.active = view
	return nil
}

// Preview validates a complete proposed private rule set against the expected
// revision. It fails if the set rejects a rule that the saved set does not. It
// does not change the store or write any files.
func (s *Store) Preview(expected string, rules []LocalRule) (*Preview, error) {
	return s.preview(expected, rules, false)
}

// PreviewRollback previews the previous private rule set. Rules in it that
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
// live disk revision and revalidating against the current administrator rules.
// Rules equal to the saved ones keep the revision and the rollback point.
func (s *Store) Save(preview *Preview) error {
	if preview == nil || preview.store != s {
		return errors.New("catalog preview must come from this store")
	}
	return s.write(preview.revision, preview.rules, preview.rollback)
}

// Rollback activates the previous saved rule set after revalidating it.
func (s *Store) Rollback(expected string) error {
	preview, err := s.PreviewRollback(expected)
	if err != nil {
		return err
	}
	return s.Save(preview)
}

func cloneLocalRules(rules []LocalRule) []LocalRule {
	copied := make([]LocalRule, len(rules))
	for i := range rules {
		copied[i] = rules[i]
		if rules[i].Override != nil {
			override := *rules[i].Override
			copied[i].Override = &override
		}
	}
	return copied
}
