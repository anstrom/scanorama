package products

import (
	"fmt"
	"log/slog"
	"os"
	"slices"
)

type storeInputs struct {
	builtins catalogLayer
	admin    adminCatalog
	state    savedCatalog
	revision string
	upstream string
	adminErr error
	stateErr error
}

func (s *Store) readInputs(root *os.Root) storeInputs {
	input := storeInputs{builtins: s.builtins}
	adminData, adminErr := readAdmin(s.adminDir)
	if adminErr == nil && adminData != nil {
		adminErr = decodeJSON(adminData, &input.admin)
		if adminErr == nil && input.admin.Rules == nil {
			adminErr = errMissingRules
		}
	}
	input.adminErr = adminErr
	state, stateData, stateErr := readPrivate(root)
	input.state, input.stateErr = state, stateErr
	input.upstream = s.baseID + digest(adminData)
	input.revision = input.revisionFor(stateData)
	return input
}

func (in *storeInputs) revisionFor(state []byte) string {
	return digest([]byte(in.upstream + digest(state)))
}

func (in *storeInputs) adminLayer() (catalogLayer, []Diagnostic, error) {
	if in.adminErr != nil {
		return nil, nil, in.adminErr
	}
	result := applyLayer(in.builtins, in.admin.Rules, SourceAdmin, nil)
	if len(result.rejected) > 0 {
		return nil, nil, result.rejected[0].err
	}
	if _, _, err := result.layer.catalog(); err != nil {
		return nil, nil, err
	}
	return result.layer, result.layer.overrideNotices(in.builtins, SourceAdmin), nil
}

func (in *storeInputs) startup() (Snapshot, error) {
	admin, diagnostics, err := in.adminLayer()
	if err != nil {
		return in.fallback(in.builtins, nil, SourceAdmin, err)
	}
	if in.stateErr != nil {
		return in.fallback(admin, diagnostics, SourcePrivate, in.stateErr)
	}
	private := applyLayer(admin, in.state.Rules, SourcePrivate, in.state.Rules)
	view, err := in.withPrivate(admin, diagnostics, in.state.Rules, private)
	if err != nil {
		return in.fallback(admin, diagnostics, SourcePrivate, err)
	}
	if rejected := private.rejected; len(rejected) > 0 {
		slog.Warn("Private catalog rules rejected",
			"count", len(rejected), "first_cause", CatalogFailureReason(rejected[0].err))
	}
	return view, nil
}

// withPrivate activates the private rules that apply and reports the others.
func (in *storeInputs) withPrivate(
	admin catalogLayer, diagnostics []Diagnostic, rules []LocalRule, private layerResult,
) (Snapshot, error) {
	catalog, entries, err := private.layer.catalog()
	if err != nil {
		return Snapshot{}, err
	}
	diagnostics = append(diagnostics, private.layer.overrideNotices(admin, SourcePrivate)...)
	for _, rejected := range private.rejected {
		diagnostics = append(diagnostics, Diagnostic{
			Source: SourcePrivate, Message: fmt.Sprintf("private rule rejected: %v", rejected.err),
			Recovery: "Revise or disable this rule.",
			reason:   RuleConflictMessage(rejected.err),
		})
	}
	return Snapshot{
		Catalog: catalog, Entries: entries, Private: rules, Revision: in.revision,
		Diagnostics: diagnostics, CanRollback: in.state.Previous != nil,
	}, nil
}

func (in *storeInputs) fallback(
	layer catalogLayer, diagnostics []Diagnostic, source Source, cause error,
) (Snapshot, error) {
	catalog, entries, err := layer.catalog()
	if err != nil {
		return Snapshot{}, err
	}
	slog.Warn("Catalog layer rejected", "source", source, "cause", CatalogFailureReason(cause))
	recovery := "Correct the administrator catalog and restart the server."
	if source == SourcePrivate {
		recovery = "Repair the private catalog file or restore a backup, then restart the server."
	}
	return Snapshot{
		Catalog: catalog, Entries: entries, Revision: in.revision, Private: in.state.Rules,
		CanRollback: in.state.Previous != nil,
		Diagnostics: append(diagnostics, Diagnostic{
			reason: RuleConflictMessage(cause), layer: true,
			Source: source, Message: fmt.Sprintf("%s catalog rejected: %v", source, cause), Recovery: recovery,
		}),
	}, nil
}

// candidate validates a rule set before it is saved. Rules that saved already
// had to leave out may stay, so that one of them does not block every other
// change, but the new set may not reject anything else.
func (in *storeInputs) candidate(rules, saved []LocalRule) (Snapshot, error) {
	admin, diagnostics, err := in.adminLayer()
	if err != nil {
		return Snapshot{}, fmt.Errorf("validate administrator catalog: %w", err)
	}
	known := applyLayer(admin, saved, SourcePrivate, saved).rejected
	private := applyLayer(admin, rules, SourcePrivate, saved)
	for _, rejected := range private.rejected {
		index := slices.IndexFunc(known, func(k rejectedRule) bool { return k.rule.Equal(&rejected.rule) })
		if index < 0 {
			return Snapshot{}, fmt.Errorf("%w: %w", ErrInvalidPrivateRules, rejected.err)
		}
		// Each known rejection excuses one entry: with a duplicated ID, a second
		// broken copy would otherwise replace the entry that is active.
		known = slices.Delete(known, index, index+1)
	}
	view, err := in.withPrivate(admin, diagnostics, rules, private)
	if err != nil {
		return Snapshot{}, fmt.Errorf("%w: %w", ErrInvalidPrivateRules, err)
	}
	return view, nil
}

func (in *storeInputs) checkWrite(expected string) error {
	if expected != in.revision {
		return ErrStaleRevision
	}
	if in.stateErr != nil {
		return fmt.Errorf("restore the unreadable private catalog before writing: %w", in.stateErr)
	}
	return nil
}

func (s *Store) write(expected string, rules []LocalRule, rollback bool) error {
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
	if err := input.checkWrite(expected); err != nil {
		return err
	}
	saved := input.state.Rules
	if rollback && input.state.Previous != nil {
		saved = *input.state.Previous
	}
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
	state := savedCatalog{
		Format: storeFormat, Generation: input.state.Generation + 1, Rules: rules, Previous: &previous,
	}
	committed, writeErr := writePrivate(root, state)
	if committed != nil {
		candidate.Revision = input.revisionFor(committed)
		candidate.CanRollback = true
		s.active = candidate
	}
	return writeErr
}
