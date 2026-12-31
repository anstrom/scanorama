package evidencerules

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"
)

// storeInputs is one read of the rule files. If a layer has an error, none of
// its rules apply.
type storeInputs struct {
	bundle   *bundle
	admin    []definition
	adminErr error
	state    savedRules
	stateErr error
	notices  []Diagnostic
	upstream string
	revision string
}

func (s *Store) readInputs(root *os.Root) storeInputs {
	input := storeInputs{bundle: s.bundle}
	adminData, oldAdmin, err := readAdministrator(s.adminDir, root)
	if err == nil && adminData != nil {
		input.admin, err = decodeAdministrator(s.bundle, adminData)
	}
	input.adminErr = err
	state, stateData, err := readPrivate(root)
	input.state, input.stateErr = state, err
	input.notices = append(oldFileNotices(oldAdmin, root != nil && exists(root, oldStateName)),
		overrideNotices(input.admin, SourceAdministrator)...)
	input.upstream = digestJSON(s.bundle.version, adminData)
	input.revision = input.revisionFor(stateData)
	return input
}

func (in *storeInputs) revisionFor(state []byte) string { return digestJSON(in.upstream, state) }

func decodeAdministrator(b *bundle, data []byte) ([]definition, error) {
	var file administratorRules
	if err := decodeRules(data, &file); err != nil {
		return nil, err
	}
	if err := checkRuleList(file.Rules); err != nil {
		return nil, err
	}
	result := applyLayer(b, nil, file.Rules, SourceAdministrator, nil)
	if len(result.rejected) > 0 {
		return nil, result.rejected[0].err
	}
	return result.definitions, nil
}

func checkRuleList(rules []LocalRule) error {
	if rules == nil {
		return errMissingRules
	}
	if len(rules) > maxRules {
		return errRuleCount
	}
	return nil
}

// oldFileNotices refuses files of the previous format by name.
func oldFileNotices(admin, private bool) []Diagnostic {
	notices := make([]Diagnostic, 0)
	for _, old := range []struct {
		source Source
		found  bool
	}{{SourceAdministrator, admin}, {SourcePrivate, private}} {
		if !old.found {
			continue
		}
		reason := fmt.Sprintf("%s %s uses the previous private rule format. The scoped catalog leaves it "+
			"unchanged and ignores its rules.", old.source, oldStateName)
		notices = append(notices, Diagnostic{
			Source: old.source, Message: reason, reason: reason,
			Recovery: "Move catalog.json outside products.d for safekeeping. " +
				"Recreate the rules you need in rules.json (docs/LOCAL_RULES.md).",
		})
	}
	return notices
}

// failure returns the first layer that cannot be used as a whole.
func (in *storeInputs) failure() (Source, error) {
	if in.adminErr != nil {
		return SourceAdministrator, in.adminErr
	}
	return SourcePrivate, in.stateErr
}

// startup returns the catalog of the valid layers. Private rules never apply
// without the administrator rules that take precedence over them.
func (in *storeInputs) startup() Snapshot {
	source, err := in.failure()
	if err != nil {
		return Snapshot{
			Catalog: newCatalog(in.bundle, in.admin), Private: in.state.Rules, Revision: in.revision,
			CanRollback: in.state.Previous != nil, Diagnostics: append(in.notices, layerFailure(source, err)),
			OmittedLayer: source,
		}
	}
	private := applyLayer(in.bundle, in.admin, in.state.Rules, SourcePrivate, in.state.Rules)
	if rejected := private.rejected; len(rejected) > 0 {
		slog.Warn("Private rules rejected",
			"count", len(rejected), "first_cause", FailureReason(rejected[0].err))
	}
	return in.withPrivate(in.state.Rules, private)
}

// withPrivate activates the private entries that apply and reports the others.
func (in *storeInputs) withPrivate(rules []LocalRule, private layerResult) Snapshot {
	diagnostics := slices.Concat(in.notices, overrideNotices(private.definitions, SourcePrivate))
	for _, rejected := range private.rejected {
		diagnostics = append(diagnostics, Diagnostic{
			Source: SourcePrivate, Message: fmt.Sprintf("private rule rejected: %v", rejected.err),
			Recovery: "Revise or disable this rule.",
			reason:   RuleConflictMessage(rejected.err),
		})
	}
	return Snapshot{
		Catalog: newCatalog(in.bundle, private.definitions), Private: rules, Revision: in.revision,
		Diagnostics: diagnostics, CanRollback: in.state.Previous != nil,
	}
}

func layerFailure(source Source, cause error) Diagnostic {
	slog.Warn("Local rules rejected", "source", source, "cause", FailureReason(cause))
	recovery := "Correct the administrator rules, then reload or restart the server."
	if source == SourcePrivate {
		recovery = "Repair or restore the private rule directory and its file, then reload or restart the server."
	}
	if errors.Is(cause, errOldFile) {
		recovery = "Move the file away and write the rules you still need in the new format (docs/LOCAL_RULES.md)."
	}
	return Diagnostic{
		reason: RuleConflictMessage(cause), layer: true,
		Source: source, Message: fmt.Sprintf("%s rules rejected: %v", source, cause), Recovery: recovery,
	}
}

// candidate validates a rule set before it is saved. Entries that saved already
// had to leave out may stay, so that one of them does not block every other
// change, but the new set may not reject anything else.
func (in *storeInputs) candidate(rules, saved []LocalRule) (Snapshot, error) {
	if len(rules) > maxRules {
		return Snapshot{}, fmt.Errorf("%w: %w", ErrInvalidRules, errRuleCount)
	}
	known := applyLayer(in.bundle, in.admin, saved, SourcePrivate, saved).rejected
	private := applyLayer(in.bundle, in.admin, rules, SourcePrivate, saved)
	for _, rejected := range private.rejected {
		index := slices.IndexFunc(known, func(k rejectedRule) bool { return k.rule.Equal(&rejected.rule) })
		if index < 0 {
			return Snapshot{}, fmt.Errorf("%w: %w", ErrInvalidRules, rejected.err)
		}
		// Each known rejection excuses one entry: with a duplicated ID, a second
		// broken copy would otherwise replace the entry that is active.
		known = slices.Delete(known, index, index+1)
	}
	return in.withPrivate(rules, private), nil
}

// checkWrite reports a file that cannot be used before a changed revision,
// because a refreshed snapshot would not help then.
func (in *storeInputs) checkWrite(expected string) error {
	if source, err := in.failure(); err != nil {
		return fmt.Errorf("correct the unusable %s rules before writing: %w", source, err)
	}
	if expected != in.revision {
		return ErrStaleRevision
	}
	if in.state.Generation == math.MaxUint64 {
		return errGeneration
	}
	return nil
}

// overrideNotices names the bundled products that one layer replaces.
func overrideNotices(definitions []definition, source Source) []Diagnostic {
	notices := make([]Diagnostic, 0)
	for i := range definitions {
		if def := &definitions[i]; def.source == source && def.overrides != "" {
			notices = append(notices, Diagnostic{
				Source: source, Message: fmt.Sprintf("%s replaces the suggestions for %s", def.id, def.overrides),
			})
		}
	}
	return notices
}
