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
	require.NotEmpty(t, initial.Diagnostics)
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

func TestPrivateCatalogDisableAllInvalidRequest(t *testing.T) {
	service := openPrivateCatalogService(t, t.TempDir(), &privateCatalogHostMock{})
	for _, request := range []PrivateCatalogRequest{{}, {Rule: privateHostnameRule()}, {RuleID: "local-heater"}} {
		request.Action = PrivateCatalogDisableAll
		request.Revision = service.List().Revision
		_, err := service.Preview(t.Context(), "alice", request)
		require.ErrorIs(t, err, ErrInvalidPrivateCatalogAction)
	}
}
