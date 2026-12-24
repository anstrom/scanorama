package services

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/products"
)

func incompatiblePrivateRules(t *testing.T, dir string) []products.LocalRule {
	t.Helper()
	rules := make([]products.LocalRule, 0, 3)
	for _, id := range []string{"mill-heaters", "synology-dsm"} {
		rule := privateHostnameRule()
		rule.YAML = strings.Replace(rule.YAML, rule.ID, id, 1)
		rule.ID = "local-" + id
		rule.Override = &products.Override{TargetID: id, TargetVersion: "obsolete"}
		rules = append(rules, *rule)
	}
	incompatible := privateHostnameRule()
	incompatible.YAML = strings.Replace(incompatible.YAML, "schema_version: 1", "schema_version: 99", 1)
	rules = append(rules, *incompatible)
	data, err := json.Marshal(map[string]any{"format": 1, "generation": 1, "rules": rules})
	require.NoError(t, err)
	path := filepath.Join(dir, "products.d")
	require.NoError(t, os.Mkdir(path, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(path, "catalog.json"), data, 0o600))
	return rules
}

func TestPrivateCatalogRecoverRejectedLayer(t *testing.T) {
	dir := t.TempDir()
	rules := incompatiblePrivateRules(t, dir)
	service := openPrivateCatalogService(t, dir, &privateCatalogHostMock{})
	initial := service.List()
	require.Len(t, initial.Diagnostics, len(rules))
	suspend := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogDisableAll})
	require.Len(t, suspend.Changes, len(rules))
	require.Equal(t, rules, service.List().Rules)
	require.NoError(t, service.Confirm(t.Context(), "alice", suspend.Handle))
	service = openPrivateCatalogService(t, dir, &privateCatalogHostMock{})
	paused := service.List()
	require.Empty(t, paused.Diagnostics)
	require.True(t, paused.CanRollback)
	for i := range rules {
		rules[i].Disabled = true
		_, err := service.Preview(t.Context(), "alice", PrivateCatalogRequest{
			Revision: paused.Revision, Action: PrivateCatalogEnable, RuleID: rules[i].ID,
		})
		require.ErrorIs(t, err, products.ErrInvalidPrivateRules)
		invalid := rules[i]
		invalid.Disabled = false
		invalid.YAML += "\n# attempted rewrite\n"
		_, err = service.Preview(t.Context(), "alice", PrivateCatalogRequest{
			Revision: paused.Revision, Action: PrivateCatalogUpsert, Rule: &invalid,
		})
		require.ErrorIs(t, err, products.ErrInvalidPrivateRules)
	}
	require.Equal(t, rules, paused.Rules)
	rule := privateHostnameRule()
	fix := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogUpsert, Rule: rule})
	require.True(t, fix.Changes[0].After.Disabled)
	require.NoError(t, service.Confirm(t.Context(), "alice", fix.Handle))
	resume := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogEnable, RuleID: rule.ID})
	require.NoError(t, service.Confirm(t.Context(), "alice", resume.Handle))
	require.Equal(t, products.SourcePrivate, service.List().Entries[rule.ID].Source)
}

// A preview names the stored rules that still would not apply.
func TestPrivateCatalogPreviewReportsRejectedRules(t *testing.T) {
	dir := t.TempDir()
	rules := incompatiblePrivateRules(t, dir)
	service := openPrivateCatalogService(t, dir, &privateCatalogHostMock{})
	proposal := previewPrivateAction(t, service, PrivateCatalogRequest{
		Action: PrivateCatalogDisable, RuleID: rules[0].ID,
	})
	require.Len(t, proposal.Changes, 1)
	require.Len(t, proposal.Diagnostics, len(rules)-1)
	for i, rule := range rules[1:] {
		require.Contains(t, proposal.Diagnostics[i].SafeMessage(), rule.ID)
	}
}

func TestPrivateCatalogDisableAllInvalidRequest(t *testing.T) {
	service := openPrivateCatalogService(t, t.TempDir(), &privateCatalogHostMock{})
	for _, request := range []PrivateCatalogRequest{{}, {Rule: privateHostnameRule()}, {RuleID: "local-heater"}} {
		request.Action = PrivateCatalogDisableAll
		request.Revision = service.List().Revision
		_, err := service.Preview(t.Context(), "alice", request)
		require.ErrorIs(t, err, ErrInvalidPrivateCatalogAction)
	}
}

// A hand-edited file can hold an ID twice. Each entry is compared on its own.
func TestPrivateRuleChangesWithDuplicateID(t *testing.T) {
	first, second := *privateHostnameRule(), *privateHostnameRule()
	second.YAML += "# second copy\n"
	disabled := first
	disabled.Disabled = true
	changes := privateRuleChanges([]products.LocalRule{first, second}, []products.LocalRule{disabled, second})
	require.Equal(t, []PrivateCatalogRuleChange{{ID: first.ID, Before: &first, After: &disabled}}, changes)

	changes = privateRuleChanges([]products.LocalRule{first, second}, []products.LocalRule{second})
	require.Equal(t, []PrivateCatalogRuleChange{
		{ID: first.ID, Before: &first, After: &second}, {ID: first.ID, Before: &second},
	}, changes)
}
