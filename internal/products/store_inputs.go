package products

import (
	"fmt"
	"log/slog"
	"os"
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
	layer, diagnostics, err := applyLayer(in.builtins, in.admin.Rules, SourceAdmin, nil)
	if err != nil {
		return nil, nil, err
	}
	if _, _, err := layer.catalog(); err != nil {
		return nil, nil, err
	}
	return layer, diagnostics, nil
}

func (in *storeInputs) startup() (Snapshot, error) {
	admin, diagnostics, err := in.adminLayer()
	if err != nil {
		return in.fallback(in.builtins, nil, SourceAdmin, err)
	}
	if in.stateErr != nil {
		return in.fallback(admin, diagnostics, SourcePrivate, in.stateErr)
	}
	view, err := in.withPrivate(admin, diagnostics, in.state.Rules)
	if err != nil {
		return in.fallback(admin, diagnostics, SourcePrivate, err)
	}
	return view, nil
}

func (in *storeInputs) withPrivate(
	admin catalogLayer, diagnostics []Diagnostic, rules []LocalRule,
) (Snapshot, error) {
	layer, notices, err := applyLayer(admin, rules, SourcePrivate, in.state.Rules)
	if err != nil {
		return Snapshot{}, err
	}
	catalog, entries, err := layer.catalog()
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{
		Catalog: catalog, Entries: entries, Private: rules, Revision: in.revision,
		Diagnostics: append(diagnostics, notices...), CanRollback: in.state.Previous != nil,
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
	recovery := "Correct the administrator catalog and reload."
	if source == SourcePrivate {
		recovery = "Restore a compatible backup, roll back if available, or revise the conflicting entries."
	}
	return Snapshot{
		Catalog: catalog, Entries: entries, Revision: in.revision, Private: in.state.Rules,
		CanRollback: in.state.Previous != nil,
		Diagnostics: append(diagnostics, Diagnostic{
			reason: RuleConflictMessage(cause),
			Source: source, Message: fmt.Sprintf("%s catalog rejected: %v", source, cause), Recovery: recovery,
		}),
	}, nil
}

func (in *storeInputs) candidate(rules []LocalRule) (Snapshot, error) {
	admin, diagnostics, err := in.adminLayer()
	if err != nil {
		return Snapshot{}, fmt.Errorf("validate administrator catalog: %w", err)
	}
	view, err := in.withPrivate(admin, diagnostics, rules)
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

func (s *Store) write(expected string, rules []LocalRule) error {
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
	candidate, err := input.candidate(rules)
	if err != nil {
		return err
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
