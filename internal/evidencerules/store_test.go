package evidencerules

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openTestStore(t *testing.T, workDir, adminDir string) *Store {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(workDir, localDirName), privateDirMode))
	store, err := openStore(syntheticBundle(t), workDir, adminDir)
	require.NoError(t, err)
	return store
}

func saveRules(t *testing.T, store *Store, rules ...LocalRule) {
	t.Helper()
	preview, err := store.Preview(store.Snapshot().Revision, rules)
	require.NoError(t, err)
	require.NoError(t, store.Save(preview))
}

func statePath(workDir string) string { return filepath.Join(workDir, localDirName, stateName) }

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	require.NoError(t, err)
	return data
}

func writeAdmin(t *testing.T, dir string, rules ...LocalRule) {
	t.Helper()
	data, err := json.Marshal(administratorRules{Format: StoreFormat, Rules: rules})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, stateName), data, 0o600))
}

// writeState stores a file as another version or an editor may have left it.
func writeState(t *testing.T, workDir string, state savedRules) {
	t.Helper()
	openTestStore(t, workDir, "")
	state.Format, state.Generation = StoreFormat, 1
	data, err := json.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(statePath(workDir), data, 0o600))
}

func source(c *Catalog, id string) Source {
	entry, _ := c.Product(id)
	return entry.Source
}

func messages(diagnostics []Diagnostic) []string {
	list := make([]string, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		list = append(list, diagnostic.SafeMessage())
	}
	return list
}

func TestStoreSaveRestartRestoreAndRollback(t *testing.T) {
	workDir := t.TempDir()
	store := openTestStore(t, workDir, "")
	baseline := store.Snapshot()
	rule := localProduct("local-test", "Private Appliance")
	proposed := []LocalRule{rule}
	preview, err := store.Preview(baseline.Revision, proposed)
	require.NoError(t, err)
	assert.Equal(t, rule.ID, suggestion(t, preview.Catalog(), "Private Appliance"))
	assert.Empty(t, suggestion(t, store.Snapshot().Catalog, "Private Appliance"))
	entries, err := os.ReadDir(filepath.Join(workDir, localDirName))
	require.NoError(t, err)
	assert.Empty(t, entries, "a preview writes nothing")
	assert.Equal(t, baseline.Revision, store.Snapshot().Revision)

	proposed[0].YAML = ""
	require.NoError(t, store.Save(preview))
	require.ErrorIs(t, store.Save(preview), ErrStaleRevision)
	saved := store.Snapshot()
	assert.Equal(t, SourcePrivate, source(saved.Catalog, rule.ID))
	assert.NotEqual(t, baseline.Catalog.RulesHash(), saved.Catalog.RulesHash())
	assert.True(t, saved.CanRollback)
	backup := readFile(t, statePath(workDir))
	for name, mode := range map[string]fs.FileMode{localDirName: 0o700, filepath.Join(localDirName, stateName): 0o600} {
		info, err := os.Stat(filepath.Join(workDir, name))
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm())
	}

	restarted := openTestStore(t, workDir, "")
	assert.Equal(t, saved.Revision, restarted.Snapshot().Revision)
	assert.Equal(t, rule.ID, suggestion(t, restarted.Snapshot().Catalog, "Private Appliance"))
	rollback, err := restarted.PreviewRollback(saved.Revision)
	require.NoError(t, err)
	require.NoError(t, restarted.Save(rollback))
	assert.Equal(t, baseline.Catalog.RulesHash(), restarted.Snapshot().Catalog.RulesHash())
	assert.NotEqual(t, baseline.Revision, restarted.Snapshot().Revision)
	_, err = restarted.PreviewRollback(saved.Revision)
	require.ErrorIs(t, err, ErrStaleRevision)

	restoredDir := t.TempDir()
	restored := openTestStore(t, restoredDir, "")
	_, err = restored.PreviewRollback(restored.Snapshot().Revision)
	require.ErrorIs(t, err, ErrNoPreviousRevision)
	require.NoError(t, os.WriteFile(statePath(restoredDir), backup, 0o600))
	require.NoError(t, restored.Reload())
	assert.Equal(t, rule.ID, suggestion(t, restored.Snapshot().Catalog, "Private Appliance"))
	require.Error(t, restored.Save(preview), "a preview belongs to its store")
}

const oldFile = `{"format":1,"generation":4,"rules":[{"id":"local-demo","yaml":"schema_version: 1\nkind: product\n` +
	`id: local-demo\nmanufacturer: Example\nname: Demo\nprovenance: Synthetic\n` +
	`rules: [{signal: http_title, operator: exact, pattern: Demo, strength: strong}]"}],"previous":[]}`

func TestOldFormatFilesAreRefusedAndKept(t *testing.T) {
	t.Run("old file name", func(t *testing.T) {
		work, admin := t.TempDir(), t.TempDir()
		openTestStore(t, work, admin)
		paths := []string{filepath.Join(work, localDirName, oldStateName), filepath.Join(admin, oldStateName)}
		for _, name := range paths {
			require.NoError(t, os.WriteFile(name, []byte(oldFile), 0o600))
		}
		store := openTestStore(t, work, admin)
		view := store.Snapshot()
		require.Len(t, view.Diagnostics, 2)
		for i, owner := range []Source{SourceAdministrator, SourcePrivate} {
			assert.Equal(t, owner, view.Diagnostics[i].Source)
			assert.Contains(t, view.Diagnostics[i].SafeMessage(), "previous private rule format")
			assert.Contains(t, view.Diagnostics[i].SafeMessage(), "unchanged")
			assert.Contains(t, view.Diagnostics[i].Recovery, "Move catalog.json outside products.d")
			assert.Contains(t, view.Diagnostics[i].Recovery, "rules.json")
			assert.Contains(t, view.Diagnostics[i].Recovery, "docs/LOCAL_RULES.md")
		}
		assert.Empty(t, view.Private)
		assert.Empty(t, suggestion(t, view.Catalog, "Demo"), "nothing is converted")

		// New rules work next to it, and no write touches it.
		saveRules(t, store, localProduct("local-new", "New"))
		rollback, err := store.PreviewRollback(store.Snapshot().Revision)
		require.NoError(t, err)
		require.NoError(t, store.Save(rollback))
		require.NoError(t, store.Reload())
		for _, name := range paths {
			assert.Equal(t, oldFile, string(readFile(t, name)))
		}

		for _, name := range paths {
			require.NoError(t, os.Remove(name))
		}
		require.NoError(t, store.Reload())
		assert.Empty(t, store.Snapshot().Diagnostics)
	})

	t.Run("old content in the current file", func(t *testing.T) {
		for _, content := range []string{oldFile, `{"generation":1,"rules":[]}`} {
			work := t.TempDir()
			openTestStore(t, work, "")
			require.NoError(t, os.WriteFile(statePath(work), []byte(content), 0o600))
			store := openTestStore(t, work, "")
			view := store.Snapshot()
			require.Len(t, view.Diagnostics, 1)
			assert.Contains(t, view.Diagnostics[0].SafeMessage(), "previous private rule format")
			assert.Contains(t, view.Diagnostics[0].Recovery, "docs/LOCAL_RULES.md")
			_, err := store.Preview(view.Revision, []LocalRule{localProduct("local-new", "New")})
			require.ErrorIs(t, err, errOldFile, "a write would replace it")
			_, err = store.PreviewRollback(view.Revision)
			require.ErrorIs(t, err, errOldFile)
			require.ErrorContains(t, store.Reload(), "previous private rule format")
			assert.Equal(t, content, string(readFile(t, statePath(work))))
		}
	})

	t.Run("old administrator content", func(t *testing.T) {
		work, admin := t.TempDir(), t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(admin, stateName), []byte(`{"rules":[]}`), 0o600))
		view := openTestStore(t, work, admin).Snapshot()
		require.Len(t, view.Diagnostics, 1)
		assert.Equal(t, SourceAdministrator, view.Diagnostics[0].Source)
		assert.Contains(t, view.Diagnostics[0].SafeMessage(), "previous private rule format")
	})

	t.Run("old definition", func(t *testing.T) {
		store := openTestStore(t, t.TempDir(), "")
		_, err := store.Preview(store.Snapshot().Revision, []LocalRule{{
			ID: "local-demo", YAML: "schema_version: 1\nkind: product\nid: local-demo\nname: Demo\n",
		}})
		require.ErrorIs(t, err, ErrInvalidRules)
		assert.Equal(t, "local-demo: "+errOldDefinition.Error(), RuleConflictMessage(err))
	})

	t.Run("newer file", func(t *testing.T) {
		work := t.TempDir()
		openTestStore(t, work, "")
		content := `{"format":4,"generation":1,"rules":[],"added_later":true}`
		require.NoError(t, os.WriteFile(statePath(work), []byte(content), 0o600))
		view := openTestStore(t, work, "").Snapshot()
		require.Len(t, view.Diagnostics, 1)
		assert.Equal(t, errNewerFile.Error(), view.Diagnostics[0].SafeMessage())
		assert.Equal(t, content, string(readFile(t, statePath(work))))
	})
}

func TestAdministratorPrecedence(t *testing.T) {
	work, admin := t.TempDir(), t.TempDir()
	store := openTestStore(t, work, admin)
	private := overrideReader(t, "local-mine", "Mine")
	saveRules(t, store, private)
	active := store.Snapshot()
	assert.Equal(t, []string{"local-mine replaces the suggestions for acme-reader"}, messages(active.Diagnostics))
	assert.Equal(t, "local-mine", suggestion(t, active.Catalog, "Mine"))
	assert.Empty(t, suggestion(t, active.Catalog, "ReaderPlus"))
	stale, err := store.Preview(active.Revision, []LocalRule{private, localProduct("local-b", "B")})
	require.NoError(t, err)

	writeAdmin(t, admin, overrideReader(t, "local-site", "Site"), localProduct("local-shared", "Shared"))
	require.ErrorIs(t, store.Save(stale), ErrStaleRevision)
	require.NoError(t, store.Reload())
	view := store.Snapshot()
	assert.Equal(t, "local-site", suggestion(t, view.Catalog, "Site"))
	assert.Empty(t, suggestion(t, view.Catalog, "Mine"))
	assert.Equal(t, []LocalRule{private}, view.Private, "the private rule stays stored")
	assert.Contains(t, messages(view.Diagnostics),
		"local-mine: override target is protected by an administrator rule")

	for name, rule := range map[string]LocalRule{
		"override":       overrideReader(t, "local-other", "Other"),
		"ID":             localProduct("local-shared", "Mine"),
		"replaced entry": {ID: "local-more", YAML: targetYAML("acme-reader")},
	} {
		_, err := store.Preview(view.Revision, []LocalRule{private, rule})
		require.ErrorIs(t, err, ErrInvalidRules, name)
	}
	// Rules may still refer to what an administrator defines.
	saveRules(t, store, private, LocalRule{ID: "local-more", YAML: targetYAML("local-shared")})
	assert.Equal(t, "local-shared", suggestion(t, store.Snapshot().Catalog, "Target"))

	// An administrator rule for a product also protects it from an override.
	writeAdmin(t, admin, LocalRule{ID: "local-extra", YAML: targetYAML("acme-reader")})
	require.NoError(t, store.Reload())
	assert.Equal(t, "acme-reader", suggestion(t, store.Snapshot().Catalog, "ReaderPlus"))
	assert.Contains(t, messages(store.Snapshot().Diagnostics),
		"local-mine: override target is protected by an administrator rule")

	disabled := localProduct("local-off", "Off")
	disabled.Disabled = true
	writeAdmin(t, admin, disabled)
	require.ErrorContains(t, store.Reload(), "only private rules can be disabled")
}

func TestFailedReloadKeepsTheLastValidCatalog(t *testing.T) {
	work, admin := t.TempDir(), t.TempDir()
	writeAdmin(t, admin, localProduct("local-site", "Site"))
	store := openTestStore(t, work, admin)
	saveRules(t, store, localProduct("local-test", "Private Appliance"))
	private, administrator := statePath(work), filepath.Join(admin, stateName)
	for _, tc := range []struct{ name, path, data, want string }{
		{"private syntax", private, "{broken", "private rules rejected"},
		{"private without rules", private, `{"format":3,"generation":1}`, "rules array"},
		{"private null rules", private, `{"format":3,"generation":1,"rules":null}`, "rules array"},
		{"private without generation", private, `{"format":3,"rules":[]}`, "generation"},
		{"private unknown field", private, `{"format":3,"generation":1,"rules":[],"x":1}`, "unknown field"},
		{"private two documents", private, `{"format":3,"generation":1,"rules":[]} {}`, "rejected"},
		{"private null", private, `null`, "JSON object"},
		{"administrator syntax", administrator, "{broken", "administrator rules rejected"},
		{"administrator without rules", administrator, `{"format":3}`, "rules array"},
		{"administrator entry", administrator, `{"format":3,"rules":[{"id":"local-site","yaml":"rules: []"}]}`,
			"exactly one of"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, original := store.Snapshot(), readFile(t, tc.path)
			require.NoError(t, os.WriteFile(tc.path, []byte(tc.data), 0o600))
			require.ErrorContains(t, store.Reload(), tc.want)
			after := store.Snapshot()
			require.ErrorContains(t, store.Reload(), tc.want)
			assert.Len(t, store.Snapshot().Diagnostics, 1, "the same problem is reported once")
			require.Len(t, after.Diagnostics, 1)
			last := after.Diagnostics[0]
			after.Diagnostics = before.Diagnostics
			assert.Equal(t, before, after, "everything else describes the last valid state")
			assert.NotEmpty(t, last.Recovery)
			assert.NotEmpty(t, last.SafeMessage())
			assert.NotContains(t, last.SafeMessage(), work)
			_, err := store.Preview(after.Revision, nil)
			require.ErrorContains(t, err, "correct the unusable")
			_, err = store.PreviewRollback(after.Revision)
			require.ErrorContains(t, err, "correct the unusable")
			assert.Equal(t, tc.data, string(readFile(t, tc.path)))

			require.NoError(t, os.WriteFile(tc.path, original, 0o600))
			require.NoError(t, store.Reload())
			assert.Equal(t, before.Revision, store.Snapshot().Revision)
			assert.Empty(t, store.Snapshot().Diagnostics)
		})
	}

	// A restart cannot know the previous catalog, so it starts with valid layers.
	require.NoError(t, os.WriteFile(private, []byte("{broken"), 0o600))
	restarted := openTestStore(t, work, admin).Snapshot()
	assert.Equal(t, "local-site", suggestion(t, restarted.Catalog, "Site"))
	assert.Empty(t, suggestion(t, restarted.Catalog, "Private Appliance"))
	require.NoError(t, os.WriteFile(administrator, []byte("{broken"), 0o600))
	restarted = openTestStore(t, work, admin).Snapshot()
	assert.Empty(t, suggestion(t, restarted.Catalog, "Site"))
	assert.Equal(t, "acme-reader", suggestion(t, restarted.Catalog, "ReaderPlus"))
}

// An unreadable file has no content that a revision could cover, so a write has
// to notice it by itself.
func TestUnreadableFileIsNotAMissingOne(t *testing.T) {
	work, admin := t.TempDir(), t.TempDir()
	store := openTestStore(t, work, admin)
	preview, err := store.Preview(store.Snapshot().Revision, nil)
	require.NoError(t, err)
	// A directory in place of the file fails to read for every user.
	require.NoError(t, os.Mkdir(filepath.Join(admin, stateName), 0o700))
	require.ErrorContains(t, store.Save(preview), "correct the unusable administrator rules")
	_, err = store.Preview(store.Snapshot().Revision, nil)
	require.ErrorContains(t, err, "correct the unusable administrator rules")
}

func TestInvalidEntriesAreRefused(t *testing.T) {
	store := openTestStore(t, t.TempDir(), "")
	valid := localProduct("local-test", "Test")
	entry := func(yaml string) LocalRule { return LocalRule{ID: valid.ID, YAML: yaml} }
	edit := func(old, replacement string) LocalRule {
		require.Contains(t, valid.YAML, old)
		return entry(strings.Replace(valid.YAML, old, replacement, 1))
	}
	rule := func(signal, operator, pattern string) LocalRule {
		return edit("signal: http_title, operator: exact, pattern: \"Test\"",
			fmt.Sprintf("signal: %s, operator: %s, pattern: '%s'", signal, operator, pattern))
	}
	outdated := overrideReader(t, "local-test", "Test")
	outdated.Override.TargetVersion = "old"
	otherKind := overrideReader(t, "local-test", "Test")
	otherKind.YAML = strings.Replace(otherKind.YAML, "kind: hardware", "kind: os", 1)
	missing := overrideReader(t, "local-test", "Test")
	missing.Override.TargetID = "nothing"
	localTarget := overrideReader(t, "local-test", "Test")
	localTarget.Override.TargetID = "local-other"
	withoutProduct := overrideReader(t, "local-test", "Test")
	withoutProduct.YAML = targetYAML("acme-reader")

	for name, tc := range map[string]struct {
		rule LocalRule
		want string
	}{
		"ID outside the namespace": {LocalRule{ID: "acme", YAML: productYAML("acme", "x")}, "local-"},
		"path as ID":               {LocalRule{ID: "../local-x", YAML: valid.YAML}, "local-"},
		"bundled product ID":       {entry(productYAML("acme-reader", "x")), "must be the ID"},
		"other product ID":         {entry(productYAML("local-other", "x")), "must be the ID"},
		"forged provenance":        {edit("  vendor", "  source: {provider: x}\n  vendor"), "cannot set source"},
		"bundled family":           {edit("  vendor", "  relations: {parent: acme}\n  vendor"), "relations"},
		"hardware OS":              {edit("  vendor", "  os_product: missing\n  vendor"), "os_product"},
		"weight":                   {edit("pattern:", "strength: strong, pattern:"), "invalid definition"},
		"device type points":       {entry(valid.YAML + "add: {server: 100}\n"), "invalid definition"},
		"schema":                   {edit("kind: hardware", "kind: gadget"), "invalid definition"},
		"numeric model":            {edit("  vendor", "  model: 123\n  vendor"), "invalid definition"},
		"two bodies":               {entry(valid.YAML + "target: acme\n"), "exactly one"},
		"no body":                  {entry("rules: []"), "exactly one"},
		"null product":             {entry("product: null"), "exactly one"},
		"target without rules":     {entry("target: acme"), "at least one rule"},
		"platform ID":              {entry(platformYAML("linkplay", "x", "")), "must be the ID"},
		"unknown target":           {entry(targetYAML("nothing")), "not available"},
		"unknown product":          {entry(platformYAML("local-test", "x", "nothing")), "not available"},
		"unknown signal":           {rule("uptime", "exact", "1"), "cannot identify"},
		"unknown token":            {rule("http_server", "exact", "nginx"), "normalized tokens"},
		"unstored body":            {rule("http_body", "exact", "x"), "not stored"},
		"bad expression":           {rule("http_title", "regex", "["), "invalid definition"},
		"match all":                {rule("http_title", "regex", ".*"), "invalid definition"},
		"blank pattern":            {rule("http_title", "contains", " "), "invalid definition"},
		"padded pattern":           {rule("http_title", "exact", " x"), "invalid definition"},
		"outdated override":        {outdated, "check its ID, kind and version"},
		"override of another kind": {otherKind, "check its ID, kind and version"},
		"override of nothing":      {missing, "check its ID, kind and version"},
		"override of a local":      {localTarget, "check its ID, kind and version"},
		"override without product": {withoutProduct, "own local product"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := store.Preview(store.Snapshot().Revision, []LocalRule{tc.rule})
			require.ErrorIs(t, err, ErrInvalidRules)
			assert.Contains(t, RuleConflictMessage(err), tc.want)
		})
	}
	for name, rules := range map[string][]LocalRule{
		"duplicate ID":  {valid, valid},
		"two overrides": {overrideReader(t, "local-a", "A"), overrideReader(t, "local-b", "B")},
		"overridden":    {overrideReader(t, "local-a", "A"), {ID: "local-b", YAML: targetYAML("acme-reader")}},
	} {
		_, err := store.Preview(store.Snapshot().Revision, rules)
		require.ErrorIs(t, err, ErrInvalidRules, name)
	}
	assert.Empty(t, store.Snapshot().Private)

	// A custom product needs no rule: an operator can still select it.
	custom := LocalRule{ID: "local-custom", YAML: "product: {kind: hardware, id: local-custom, name: Lab rig, " +
		"vendor: Example Labs, model: R2}"}
	saveRules(t, store, custom)
	stored, ok := store.Snapshot().Catalog.Product("local-custom")
	require.True(t, ok)
	assert.Equal(t, "R2", stored.Product.Model)
}

func TestStoreAfterWiiMSampleRemoval(t *testing.T) {
	work := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(work, localDirName), privateDirMode))
	old := wiimSample(t)
	store, err := openStore(old, work, "")
	require.NoError(t, err)
	override := localProduct("local-wiim", "Sample Player")
	override.Override = &Override{TargetID: "wiim-pro", TargetVersion: old.entries["wiim-pro"].Version}
	other := localProduct("local-other", "Other Appliance")
	saveRules(t, store, override, other)
	require.Equal(t, override.ID, suggestion(t, store.Snapshot().Catalog, "Sample Player"))

	upgraded, err := OpenStore(work, "")
	require.NoError(t, err)
	require.NoError(t, upgraded.Reload())
	view := upgraded.Snapshot()
	assert.Contains(t, view.Private, override)
	assert.Contains(t, messages(view.Diagnostics),
		"local-wiim: override target unavailable or changed, check its ID, kind and version")
	assert.Empty(t, suggestion(t, view.Catalog, "Sample Player"))
	assert.Equal(t, other.ID, suggestion(t, view.Catalog, "Other Appliance"))
}

func TestStoreAppliesValidEntriesNextToRejectedOnes(t *testing.T) {
	good := localProduct("local-good", "Good Appliance")
	broken := LocalRule{ID: "local-broken", YAML: "rules: []"}
	obsolete := overrideReader(t, "local-old", "Old")
	obsolete.Override.TargetVersion = "old-version"
	dependent := LocalRule{ID: "local-dependent", YAML: targetYAML("local-broken")}
	stored := []LocalRule{broken, good, obsolete, dependent}
	previous := []LocalRule{broken, good}
	workDir := t.TempDir()
	writeState(t, workDir, savedRules{Rules: stored, Previous: &previous})
	store := openTestStore(t, workDir, "")
	for _, reload := range []bool{false, true} {
		if reload {
			require.NoError(t, store.Reload())
		}
		view := store.Snapshot()
		assert.Equal(t, stored, view.Private, "rejected entries stay stored")
		assert.Equal(t, good.ID, suggestion(t, view.Catalog, "Good Appliance"))
		assert.Equal(t, "acme-reader", suggestion(t, view.Catalog, "ReaderPlus"))
		require.Len(t, view.Diagnostics, 3)
		for i, id := range []string{broken.ID, obsolete.ID, dependent.ID} {
			assert.Contains(t, view.Diagnostics[i].SafeMessage(), id+": ")
			assert.NotEmpty(t, view.Diagnostics[i].Recovery)
		}
	}

	// Another entry can be saved, and the rejected ones disabled one at a time.
	added := localProduct("local-added", "Added")
	broken.Disabled = true
	saveRules(t, store, broken, good, obsolete, dependent, added)
	assert.Equal(t, added.ID, suggestion(t, store.Snapshot().Catalog, "Added"))
	assert.Len(t, store.Snapshot().Diagnostics, 2)

	// Turning a broken entry back on, or changing it, needs a valid definition.
	broken.Disabled = false
	_, err := store.Preview(store.Snapshot().Revision, []LocalRule{broken, good, obsolete, dependent, added})
	require.ErrorIs(t, err, ErrInvalidRules)
	broken.Disabled = true
	obsolete.YAML += "# edited\n"
	_, err = store.Preview(store.Snapshot().Revision, []LocalRule{broken, good, obsolete, dependent, added})
	require.ErrorIs(t, err, ErrInvalidRules)
	assert.Contains(t, RuleConflictMessage(err), obsolete.ID)

	// Rolling back restores the previous set with its rejected entry.
	rollbackDir := t.TempDir()
	writeState(t, rollbackDir, savedRules{Rules: []LocalRule{}, Previous: &previous})
	store = openTestStore(t, rollbackDir, "")
	preview, err := store.PreviewRollback(store.Snapshot().Revision)
	require.NoError(t, err)
	require.Len(t, preview.Diagnostics(), 1)
	require.NoError(t, store.Save(preview))
	assert.Equal(t, previous, store.Snapshot().Private)
}

// Two entries can share an ID only in a hand-edited file. A broken copy cannot
// take the place of the entry that is active.
func TestStoreKeepsActiveEntryOverRejectedDuplicate(t *testing.T) {
	active := localProduct("local-twin", "Twin")
	broken := LocalRule{ID: active.ID, YAML: "rules: []"}
	workDir := t.TempDir()
	writeState(t, workDir, savedRules{Rules: []LocalRule{active, broken}})
	store := openTestStore(t, workDir, "")
	assert.Equal(t, active.ID, suggestion(t, store.Snapshot().Catalog, "Twin"))
	_, err := store.Preview(store.Snapshot().Revision, []LocalRule{broken, broken})
	require.ErrorIs(t, err, ErrInvalidRules)
	saveRules(t, store, active, broken, localProduct("local-added", "Added"))
	assert.Equal(t, active.ID, suggestion(t, store.Snapshot().Catalog, "Twin"))
}

func TestStoreUnchangedSaveKeepsRecoveryPoint(t *testing.T) {
	workDir := t.TempDir()
	store := openTestStore(t, workDir, "")
	first, second := localProduct("local-a", "A"), localProduct("local-b", "B")
	saveRules(t, store, first)
	saveRules(t, store, first, second)
	before, state := store.Snapshot(), readFile(t, statePath(workDir))
	saveRules(t, store, first, second)
	assert.Equal(t, state, readFile(t, statePath(workDir)))
	assert.Equal(t, before.Revision, store.Snapshot().Revision)
	preview, err := store.PreviewRollback(before.Revision)
	require.NoError(t, err)
	require.NoError(t, store.Save(preview))
	assert.Equal(t, []LocalRule{first}, store.Snapshot().Private)
}

func TestStoreRevisionSerializesWriters(t *testing.T) {
	dir := t.TempDir()
	results := make(chan error, 2)
	var writers sync.WaitGroup
	previews := make([]*Preview, 0, 2)
	for _, id := range []string{"local-first", "local-second"} {
		store := openTestStore(t, dir, "")
		preview, err := store.Preview(store.Snapshot().Revision, []LocalRule{localProduct(id, id)})
		require.NoError(t, err)
		previews = append(previews, preview)
	}
	for _, preview := range previews {
		writers.Go(func() { results <- preview.store.Save(preview) })
	}
	writers.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else {
			require.ErrorIs(t, err, ErrStaleRevision)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Len(t, openTestStore(t, dir, "").Snapshot().Private, 1)
}

func TestStoreProtectsItsDirectory(t *testing.T) {
	work := t.TempDir()
	store := openTestStore(t, work, "")
	saveRules(t, store, localProduct("local-kept", "Kept"))
	data := readFile(t, statePath(work))
	preview, err := store.Preview(store.Snapshot().Revision, nil)
	require.NoError(t, err)
	dir := filepath.Join(work, localDirName)

	require.NoError(t, os.Chmod(dir, 0o750))
	_, err = openStore(syntheticBundle(t), work, "")
	require.ErrorIs(t, err, errPrivateDirMode)
	require.ErrorIs(t, store.Reload(), errPrivateDirMode)
	require.ErrorIs(t, store.Save(preview), errPrivateDirMode)
	require.NoError(t, os.Chmod(dir, privateDirMode))

	moved := filepath.Join(work, "detached")
	require.NoError(t, os.Rename(dir, moved))
	require.ErrorIs(t, store.Reload(), os.ErrNotExist)
	require.ErrorIs(t, store.Save(preview), os.ErrNotExist)
	require.NoDirExists(t, dir)
	view := store.Snapshot()
	assert.Equal(t, "local-kept", suggestion(t, view.Catalog, "Kept"))
	require.Len(t, view.Diagnostics, 1)
	assert.NotContains(t, view.Diagnostics[0].SafeMessage(), work)
	require.NoError(t, os.Rename(moved, dir))
	require.NoError(t, store.Reload())
	assert.Equal(t, data, readFile(t, statePath(work)))

	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(target, []byte("untouched"), 0o600))
	require.NoError(t, os.Remove(statePath(work)))
	require.NoError(t, os.Symlink(target, statePath(work)))
	require.ErrorContains(t, store.Reload(), "regular file")
	_, err = store.Preview(store.Snapshot().Revision, nil)
	require.ErrorContains(t, err, "correct the unusable private rules")
	assert.Equal(t, "untouched", string(readFile(t, target)))

	_, err = openStore(syntheticBundle(t), "", "")
	require.Error(t, err)
	_, err = openStore(syntheticBundle(t), work, dir)
	require.ErrorContains(t, err, "distinct")
}

func TestDiagnosticsDoNotQuoteEntries(t *testing.T) {
	store := openTestStore(t, t.TempDir(), "")
	for _, id := range []string{"local-valid", "/secret/path"} {
		_, err := store.Preview(store.Snapshot().Revision, []LocalRule{{ID: id, YAML: "private-data: secret"}})
		require.ErrorIs(t, err, ErrInvalidRules)
		assert.NotEmpty(t, RuleConflictMessage(err))
		assert.NotContains(t, RuleConflictMessage(err), "secret")
		assert.NotContains(t, FailureReason(err), "secret")
	}
	assert.Empty(t, RuleConflictMessage(fs.ErrInvalid))
	assert.Equal(t, "permission denied",
		FailureReason(&os.PathError{Path: "/secret/path", Op: "open", Err: syscall.EACCES}))
	assert.NotContains(t, FailureReason(fmt.Errorf("secret")), "secret")
}

func TestStoreDefersDirectoryUntilSave(t *testing.T) {
	work := t.TempDir()
	store, err := openStore(syntheticBundle(t), work, "")
	require.NoError(t, err)
	require.NoError(t, store.Reload())
	preview, err := store.Preview(store.Snapshot().Revision, []LocalRule{localProduct("local-a", "A")})
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(work, localDirName))
	revision, err := store.SaveRevision(preview)
	require.NoError(t, err)
	assert.Equal(t, store.Snapshot().Revision, revision)
	assert.NotEqual(t, preview.revision, revision)
	assert.FileExists(t, statePath(work))
}

func TestStoreRequiresWorkDirectory(t *testing.T) {
	work := filepath.Join(t.TempDir(), "absent")
	_, err := openStore(syntheticBundle(t), work, "")
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.NoDirExists(t, work)
}

func TestStoreRetainsRulesAfterDirectoryRemoval(t *testing.T) {
	work := t.TempDir()
	writeState(t, work, savedRules{Rules: []LocalRule{localProduct("local-a", "A")}})
	store, err := openStore(syntheticBundle(t), work, "")
	require.NoError(t, err)
	before := store.Snapshot()
	preview, err := store.Preview(before.Revision, nil)
	require.NoError(t, err)
	dir := filepath.Join(work, localDirName)
	require.NoError(t, os.Rename(dir, filepath.Join(work, "detached")))
	require.ErrorIs(t, store.Reload(), os.ErrNotExist)
	assert.Same(t, before.Catalog, store.Snapshot().Catalog)
	assert.Equal(t, "local-a", suggestion(t, store.Snapshot().Catalog, "A"))
	require.ErrorIs(t, store.Save(preview), os.ErrNotExist)
	assert.NoDirExists(t, dir)
}

func TestStoreRejectsAdministratorAlias(t *testing.T) {
	work := t.TempDir()
	admin := filepath.Join(t.TempDir(), "admin")
	store := openTestStore(t, work, admin)
	before := store.Snapshot()
	preview, err := store.Preview(before.Revision, []LocalRule{localProduct("local-a", "A")})
	require.NoError(t, err)
	require.NoError(t, os.Symlink(filepath.Join(work, localDirName), admin))
	_, err = openStore(syntheticBundle(t), work, admin)
	require.ErrorIs(t, err, errSameDirectory)
	require.ErrorIs(t, store.Reload(), errSameDirectory)
	assert.Same(t, before.Catalog, store.Snapshot().Catalog)
	assert.Equal(t, []string{errSameDirectory.Error()}, messages(store.Snapshot().Diagnostics))
	assert.Equal(t, errSameDirectory.Error(), FailureReason(fmt.Errorf("private path: %w", errSameDirectory)))
	_, err = store.Preview(before.Revision, nil)
	require.ErrorIs(t, err, errSameDirectory)
	require.ErrorIs(t, store.Save(preview), errSameDirectory)
	assert.Empty(t, fileNames(t, work))
}

func TestStoreRejectsAliasBeforeCreation(t *testing.T) {
	for _, stage := range []string{"open", "before save", "dangling link before save"} {
		t.Run(stage, func(t *testing.T) {
			work := t.TempDir()
			parent := filepath.Join(t.TempDir(), "alias")
			admin := filepath.Join(parent, localDirName)
			if stage == "open" {
				require.NoError(t, os.Symlink(work, parent))
				_, err := openStore(syntheticBundle(t), work, admin)
				assert.ErrorIs(t, err, errSameDirectory)
			} else {
				store, err := openStore(syntheticBundle(t), work, admin)
				require.NoError(t, err)
				preview, err := store.Preview(store.Snapshot().Revision, []LocalRule{localProduct("local-a", "A")})
				require.NoError(t, err)
				if stage == "before save" {
					require.NoError(t, os.Symlink(work, parent))
					assert.ErrorIs(t, store.Save(preview), errSameDirectory)
				} else {
					require.NoError(t, os.Mkdir(parent, privateDirMode))
					require.NoError(t, os.Symlink(filepath.Join(work, localDirName), admin))
					assert.ErrorIs(t, store.Save(preview), errBrokenLink)
				}
			}
			files, err := os.ReadDir(work)
			require.NoError(t, err)
			assert.Empty(t, files)
		})
	}
}

func TestOpenStoreUsesTheBundledRules(t *testing.T) {
	store, err := OpenStore(t.TempDir(), "")
	require.NoError(t, err)
	bundled, err := LoadBundled()
	require.NoError(t, err)
	assert.Equal(t, bundled.RulesHash(), store.Snapshot().Catalog.RulesHash())
	assert.Equal(t, bundled.Products(), store.Snapshot().Catalog.Products())
}

func TestFormatTwoRemainsUnchanged(t *testing.T) {
	work := t.TempDir()
	openTestStore(t, work, "")
	path := filepath.Join(work, localDirName, stateName)
	old := []byte(`{"format":2,"generation":1,"rules":[]}`)
	require.NoError(t, os.WriteFile(path, old, 0o600))
	store := openTestStore(t, work, "")
	view := store.Snapshot()
	require.Len(t, view.Diagnostics, 1)
	assert.Contains(t, view.Diagnostics[0].SafeMessage(), "previous private rule format")
	_, err := store.Preview(view.Revision, []LocalRule{localProduct("local-new", "New")})
	require.ErrorIs(t, err, errOldFile)
	assert.Equal(t, old, readFile(t, path))
}
