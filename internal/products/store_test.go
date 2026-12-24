package products

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const builtinDSM = "synology-dsm"

func privateProduct(id, pattern string) LocalRule {
	return LocalRule{ID: id, YAML: "schema_version: 1\nkind: product\nid: " + id + "\n" +
		"name: Local product\nmanufacturer: Local\nprovenance: Site-specific rule.\n" +
		"rules:\n  - {signal: http_title, operator: exact, pattern: " + pattern + ", strength: strong}\n"}
}

func overrideDSM(t *testing.T, store *Store, pattern string) LocalRule {
	t.Helper()
	rule := privateProduct(builtinDSM, pattern)
	rule.ID = "local-dsm-override"
	rule.Override = &Override{TargetID: builtinDSM, TargetVersion: store.Snapshot().Entries[builtinDSM].Version}
	return rule
}

func openTestStore(t *testing.T, workDir, adminDir string) *Store {
	t.Helper()
	store, err := OpenStore(workDir, adminDir)
	require.NoError(t, err)
	return store
}

func saveTestRules(t *testing.T, store *Store, rules ...LocalRule) {
	t.Helper()
	preview, err := store.Preview(store.Snapshot().Revision, rules)
	require.NoError(t, err)
	require.NoError(t, store.Save(preview))
}

func readTestState(t *testing.T, workDir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(workDir, localDirName, stateName))
	require.NoError(t, err)
	return data
}

func TestStoreSaveRestartRestoreAndRollback(t *testing.T) {
	workDir := t.TempDir()
	store := openTestStore(t, workDir, "")
	baseline := store.Snapshot()
	rule := privateProduct("local-test", "Private Appliance")
	signals := Signals{"http_title": {"Private Appliance"}}
	proposed := []LocalRule{rule}
	preview, err := store.Preview(baseline.Revision, proposed)
	require.NoError(t, err)
	assert.Equal(t, rule.ID, preview.Catalog().Evaluate(signals).ProductID)
	assert.Empty(t, store.Snapshot().Catalog.Evaluate(signals).ProductID)
	_, err = os.Stat(filepath.Join(workDir, localDirName, stateName))
	require.ErrorIs(t, err, os.ErrNotExist)
	proposed[0].YAML = ""
	require.NoError(t, store.Save(preview))
	assert.ErrorIs(t, store.Save(preview), ErrStaleRevision)
	saved := store.Snapshot()
	assert.Equal(t, SourcePrivate, saved.Entries[rule.ID].Source)
	assert.NotEqual(t, baseline.Catalog.RulesHash(), saved.Catalog.RulesHash())
	assert.True(t, saved.CanRollback)
	backup := readTestState(t, workDir)
	for path, mode := range map[string]os.FileMode{localDirName: 0o700, filepath.Join(localDirName, stateName): 0o600} {
		info, err := os.Stat(filepath.Join(workDir, path))
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm())
	}

	restarted := openTestStore(t, workDir, "")
	assert.Equal(t, saved.Revision, restarted.Snapshot().Revision)
	assert.Equal(t, rule.ID, restarted.Snapshot().Catalog.Evaluate(signals).ProductID)
	require.NoError(t, restarted.Rollback(saved.Revision))
	assert.Equal(t, baseline.Catalog.RulesHash(), restarted.Snapshot().Catalog.RulesHash())
	assert.NotEqual(t, baseline.Revision, restarted.Snapshot().Revision)
	assert.ErrorIs(t, restarted.Rollback(saved.Revision), ErrStaleRevision)

	restoredDir := t.TempDir()
	restored := openTestStore(t, restoredDir, "")
	assert.Empty(t, restored.Snapshot().Catalog.Evaluate(signals).ProductID)
	require.NoError(t, os.WriteFile(filepath.Join(restoredDir, localDirName, stateName), backup, 0o600))
	require.NoError(t, restored.Reload())
	assert.Equal(t, rule.ID, restored.Snapshot().Catalog.Evaluate(signals).ProductID)
	assert.Equal(t, saved.Catalog.RulesHash(), restored.Snapshot().Catalog.RulesHash())
}

func TestStoreOverrideRemovalAndAdminProtection(t *testing.T) {
	workDir, adminDir := t.TempDir(), t.TempDir()
	store := openTestStore(t, workDir, adminDir)
	embeddedHash := store.Snapshot().Catalog.RulesHash()
	rule := overrideDSM(t, store, "Private DSM")
	saveTestRules(t, store, rule)
	active := store.Snapshot()
	assert.Equal(t, SourcePrivate, active.Entries[builtinDSM].Source)
	require.Len(t, active.Diagnostics, 1)
	assert.Contains(t, active.Diagnostics[0].Message, "shadows embedded")
	assert.Equal(t, builtinDSM, active.Catalog.Evaluate(Signals{"http_title": {"Private DSM"}}).ProductID)
	saveTestRules(t, store)
	assert.Equal(t, embeddedHash, store.Snapshot().Catalog.RulesHash())
	assert.Equal(t, SourceEmbedded, store.Snapshot().Entries[builtinDSM].Source)

	admin := overrideDSM(t, store, "Administrator DSM")
	admin.ID = builtinDSM
	data, err := json.Marshal(adminCatalog{Rules: []LocalRule{admin}})
	require.NoError(t, err)
	preview, err := store.Preview(store.Snapshot().Revision, []LocalRule{rule})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(adminDir, stateName), data, 0o600))
	require.ErrorIs(t, store.Save(preview), ErrStaleRevision)
	require.NoError(t, store.Reload())
	assert.Equal(t, SourceAdmin, store.Snapshot().Entries[builtinDSM].Source)
	_, err = store.Preview(store.Snapshot().Revision, []LocalRule{rule})
	require.ErrorContains(t, err, "protected by administrator")
}

func TestStoreRecoversFromInvalidState(t *testing.T) {
	workDir := t.TempDir()
	store := openTestStore(t, workDir, "")
	saveTestRules(t, store, privateProduct("local-test", "Private Appliance"))
	state := readTestState(t, workDir)
	path := filepath.Join(workDir, localDirName, stateName)
	malformed := []byte("{broken")
	require.NoError(t, os.WriteFile(path, malformed, 0o600))
	before := store.Snapshot().Catalog
	require.ErrorContains(t, store.Reload(), "private catalog rejected")
	assert.Same(t, before, store.Snapshot().Catalog)
	assert.Equal(t, malformed, readTestState(t, workDir))
	restarted := openTestStore(t, workDir, "")
	assert.Equal(t, SourceEmbedded, restarted.Snapshot().Entries[builtinDSM].Source)
	assert.NotContains(t, restarted.Snapshot().Entries, "local-test")
	require.NotEmpty(t, restarted.Snapshot().Diagnostics[0].Recovery)
	require.NoError(t, os.WriteFile(path, state, 0o600))
	require.NoError(t, restarted.Reload())
	assert.Equal(t, SourcePrivate, restarted.Snapshot().Entries["local-test"].Source)
}

func TestStoreUpgradeConflictsKeepOriginal(t *testing.T) {
	for _, test := range []struct {
		name string
		rule LocalRule
		want string
	}{
		{"changed target", LocalRule{ID: "local-dsm", YAML: privateProduct(builtinDSM, "Private").YAML,
			Override: &Override{TargetID: builtinDSM, TargetVersion: "old-version"}}, "override target"},
		{"incompatible schema", LocalRule{ID: "local-test",
			YAML: strings.Replace(privateProduct("local-test", "Private").YAML, "version: 1", "version: 2", 1)},
			"unsupported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			workDir := t.TempDir()
			initial := openTestStore(t, workDir, "")
			previous := []LocalRule{privateProduct("local-recovered", "Recovery")}
			data, err := json.Marshal(savedCatalog{
				Format: storeFormat, Generation: 1, Rules: []LocalRule{test.rule}, Previous: &previous,
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(workDir, localDirName, stateName), data, 0o600))
			restarted := openTestStore(t, workDir, "")
			view := restarted.Snapshot()
			assert.Equal(t, initial.Snapshot().Catalog.RulesHash(), view.Catalog.RulesHash())
			require.Len(t, view.Diagnostics, 1)
			assert.Contains(t, view.Diagnostics[0].Message, test.want)
			assert.Contains(t, view.Diagnostics[0].SafeMessage(), test.rule.ID)
			assert.Contains(t, view.Diagnostics[0].SafeMessage(), test.want)
			assert.Equal(t, data, readTestState(t, workDir))
			require.NoError(t, restarted.Rollback(view.Revision))
			assert.Equal(t, SourcePrivate, restarted.Snapshot().Entries["local-recovered"].Source)
		})
	}
}

func TestStoreRevisionSerializesWriters(t *testing.T) {
	dir := t.TempDir()
	first, second := openTestStore(t, dir, ""), openTestStore(t, dir, "")
	one, err := first.Preview(first.Snapshot().Revision, []LocalRule{privateProduct("local-first", "First")})
	require.NoError(t, err)
	two, err := second.Preview(second.Snapshot().Revision, []LocalRule{privateProduct("local-second", "Second")})
	require.NoError(t, err)
	results := make(chan error, 2)
	var writers sync.WaitGroup
	writers.Go(func() { results <- first.Save(one) })
	writers.Go(func() { results <- second.Save(two) })
	writers.Wait()
	close(results)
	var successes int
	for err := range results {
		if err == nil {
			successes++
		} else {
			assert.ErrorIs(t, err, ErrStaleRevision)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Len(t, openTestStore(t, dir, "").Snapshot().Private, 1)
}

func TestStoreRejectsUnsafeAndConflictingRules(t *testing.T) {
	workDir, adminDir := t.TempDir(), t.TempDir()
	store := openTestStore(t, workDir, adminDir)
	local := privateProduct("local-test", "Private Product")
	_, err := store.Preview(store.Snapshot().Revision, []LocalRule{local, local})
	require.ErrorContains(t, err, "duplicate local rule ID")
	badID := local
	badID.ID = "../local-test"
	_, err = store.Preview(store.Snapshot().Revision, []LocalRule{badID})
	require.ErrorContains(t, err, "namespace")
	admin, err := json.Marshal(adminCatalog{Rules: []LocalRule{local}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(adminDir, stateName), admin, 0o600))
	require.NoError(t, store.Reload())
	_, err = store.Preview(store.Snapshot().Revision, []LocalRule{local})
	require.ErrorContains(t, err, "collides with an administrator")

	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(target, []byte("untouched"), 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(workDir, localDirName, stateName)))
	require.ErrorContains(t, store.Reload(), "regular file")
	_, err = store.Preview(store.Snapshot().Revision, nil)
	require.ErrorContains(t, err, "restore the unreadable private catalog")
	data, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "untouched", string(data))
}

func TestStoreStartupAdminCollisionPreservesPrivateRules(t *testing.T) {
	workDir, adminDir := t.TempDir(), t.TempDir()
	store := openTestStore(t, workDir, adminDir)
	local := privateProduct("local-test", "Private Product")
	saveTestRules(t, store, local)
	backup := readTestState(t, workDir)
	admin := privateProduct("local-test", "Administrator Product")
	data, err := json.Marshal(adminCatalog{Rules: []LocalRule{admin}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(adminDir, stateName), data, 0o600))
	restarted := openTestStore(t, workDir, adminDir)
	view := restarted.Snapshot()
	assert.Equal(t, SourceAdmin, view.Entries[local.ID].Source)
	assert.Equal(t, []LocalRule{local}, view.Private)
	require.Len(t, view.Diagnostics, 1)
	assert.Contains(t, view.Diagnostics[0].Message, "collides with an administrator")
	assert.Equal(t, backup, readTestState(t, workDir))
}

func TestStoreRequiresExplicitRulesArray(t *testing.T) {
	for _, tc := range []struct{ name, data string }{
		{"private missing", `{"format":1,"generation":1}`},
		{"private null", `{"format":1,"generation":1,"rules":null}`},
		{"admin missing", `{}`},
		{"admin null", `{"rules":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work, admin := t.TempDir(), t.TempDir()
			store := openTestStore(t, work, admin)
			saveTestRules(t, store, privateProduct("local-test", "Private"))
			before := store.Snapshot()
			dir := filepath.Join(work, localDirName)
			empty := `{"format":1,"generation":2,"rules":[]}`
			if strings.HasPrefix(tc.name, "admin") {
				dir, empty = admin, `{"rules":[]}`
			}
			path := filepath.Join(dir, stateName)
			require.NoError(t, os.WriteFile(path, []byte(tc.data), 0o600))
			require.ErrorContains(t, store.Reload(), "rules")
			after := store.Snapshot()
			assert.Same(t, before.Catalog, after.Catalog)
			_, err := store.Preview(after.Revision, nil)
			require.ErrorContains(t, err, "rules")
			require.Error(t, store.Rollback(after.Revision))
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.data, string(data))
			require.NoError(t, os.WriteFile(path, []byte(empty), 0o600))
			require.NoError(t, store.Reload())
		})
	}
}

func privatePlatform(id, pattern string) LocalRule {
	return LocalRule{
		ID: id,
		YAML: fmt.Sprintf(`schema_version: 1
kind: platform
id: %s
name: Private %s
provenance: Local platform observation
rules:
  - {signal: hostname, operator: prefix, pattern: %q, strength: strong}
`, id, id, pattern),
	}
}

func TestStorePrivatePlatformRules(t *testing.T) {
	store := openTestStore(t, t.TempDir(), "")
	platform := privatePlatform("local-overkiz", "gateway-")
	saveTestRules(t, store, platform)

	eval := store.Snapshot().Catalog.Evaluate(Signals{"hostname": {"gateway-2026-6918-8097"}})
	assert.Empty(t, eval.ProductID)
	assert.Empty(t, eval.ProductCandidates)
	require.Len(t, eval.PlatformMatches, 1)
	assert.Equal(t, "local-overkiz", eval.PlatformMatches[0].ID)

	// Embedded catalog stays isolated from private platform rules.
	embedded, err := LoadEmbedded()
	require.NoError(t, err)
	assert.Empty(t, embedded.Evaluate(Signals{"hostname": {"gateway-2026-6918-8097"}}).PlatformMatches)

	// A platform ID conflicting with a built-in without an explicit override fails.
	conflict := LocalRule{
		ID: "local-linkplay",
		YAML: `schema_version: 1
kind: platform
id: linkplay
name: Conflicting Linkplay
provenance: Local test
rules:
  - {signal: hostname, operator: prefix, pattern: linkplay-, strength: moderate}
`,
	}
	_, err = store.Preview(store.Snapshot().Revision, []LocalRule{conflict})
	require.ErrorIs(t, err, ErrInvalidPrivateRules)

	// A private product may reference a private platform via platforms:.
	product := LocalRule{
		ID: "local-tahoma",
		YAML: `schema_version: 1
kind: product
id: local-tahoma
manufacturer: Somfy
name: TaHoma
platforms: [local-overkiz]
provenance: Local test
`,
	}
	saveTestRules(t, store, platform, product)
	assert.Equal(t, SourcePrivate, store.Snapshot().Catalog.Source("local-overkiz"))
	assert.Equal(t, SourcePrivate, store.Snapshot().Catalog.Source("local-tahoma"))

	// Disabling a private platform while an active product references it is rejected.
	disabledPlatform := platform
	disabledPlatform.Disabled = true
	_, err = store.Preview(store.Snapshot().Revision, []LocalRule{disabledPlatform, product})
	require.ErrorIs(t, err, ErrInvalidPrivateRules)
}

func privateSignalProduct(signal, operator, pattern string) LocalRule {
	rule := privateProduct("local-signal", fmt.Sprintf("'%s'", pattern))
	rule.YAML = strings.Replace(rule.YAML, "signal: http_title, operator: exact",
		"signal: "+signal+", operator: "+operator, 1)
	return rule
}

func TestStorePrivateNormalizedSignals(t *testing.T) {
	store := openTestStore(t, t.TempDir(), "")
	revision := store.Snapshot().Revision
	for _, signal := range []string{tlsProduct, httpServer} {
		for _, operator := range []string{"exact", "prefix", "contains", "regex"} {
			t.Run("rejects "+signal+" "+operator, func(t *testing.T) {
				_, err := store.Preview(revision, []LocalRule{privateSignalProduct(signal, operator, "nginx")})
				require.ErrorIs(t, err, ErrInvalidPrivateRules)
				assert.Equal(t, "local-signal: "+errUnmatchableSignal.Error(), RuleConflictMessage(err))
			})
		}
		t.Run("accepts "+signal, func(t *testing.T) {
			_, err := store.Preview(revision, []LocalRule{privateSignalProduct(signal, "exact", "linkplay")})
			require.NoError(t, err)
		})
	}
	for _, signal := range []string{"hostname", "http_title"} {
		t.Run("ignores "+signal, func(t *testing.T) {
			_, err := store.Preview(revision, []LocalRule{privateSignalProduct(signal, "exact", "nginx")})
			require.NoError(t, err)
		})
	}
	t.Run("rejects one unmatchable rule among valid ones", func(t *testing.T) {
		rule := privateSignalProduct(httpServer, "exact", "linkplay")
		rule.YAML += "  - {signal: tls_product, operator: exact, pattern: nginx, strength: strong}\n"
		_, err := store.Preview(revision, []LocalRule{rule})
		require.ErrorIs(t, err, errUnmatchableSignal)
	})
}

// A rule saved before the check existed must remain recoverable.
func TestStoreDisablesStoredUnmatchableRule(t *testing.T) {
	workDir := t.TempDir()
	openTestStore(t, workDir, "")
	rule := privateSignalProduct(httpServer, "exact", "nginx")
	data, err := json.Marshal(savedCatalog{Format: storeFormat, Generation: 1, Rules: []LocalRule{rule}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, localDirName, stateName), data, 0o600))
	store := openTestStore(t, workDir, "")
	require.Len(t, store.Snapshot().Diagnostics, 1)
	assert.Contains(t, store.Snapshot().Diagnostics[0].SafeMessage(), errUnmatchableSignal.Error())
	rule.Disabled = true
	saveTestRules(t, store, rule)
	assert.Empty(t, store.Snapshot().Diagnostics)
	rule.Disabled = false
	_, err = store.Preview(store.Snapshot().Revision, []LocalRule{rule})
	require.ErrorIs(t, err, errUnmatchableSignal)
}

// storedState writes a saved catalog as an older version may have left it.
func storedState(t *testing.T, workDir string, state savedCatalog) {
	t.Helper()
	openTestStore(t, workDir, "")
	state.Format, state.Generation = storeFormat, 1
	data, err := json.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, localDirName, stateName), data, 0o600))
}

func TestStoreAppliesValidRulesNextToRejectedOnes(t *testing.T) {
	good := privateProduct("local-good", "Good Appliance")
	unmatchable := privateSignalProduct(httpServer, "exact", "nginx")
	obsolete := LocalRule{ID: "local-dsm", YAML: privateProduct(builtinDSM, "Private").YAML,
		Override: &Override{TargetID: builtinDSM, TargetVersion: "old-version"}}
	workDir := t.TempDir()
	previous := []LocalRule{unmatchable, good}
	stored := []LocalRule{unmatchable, good, obsolete}
	storedState(t, workDir, savedCatalog{Rules: stored, Previous: &previous})
	store := openTestStore(t, workDir, "")
	for _, reload := range []bool{false, true} {
		if reload {
			require.NoError(t, store.Reload())
		}
		view := store.Snapshot()
		assert.Equal(t, stored, view.Private, "rejected rules stay stored")
		assert.Equal(t, SourcePrivate, view.Entries[good.ID].Source)
		assert.Equal(t, SourceEmbedded, view.Entries[builtinDSM].Source)
		assert.NotContains(t, view.Entries, unmatchable.ID)
		assert.Equal(t, good.ID, view.Catalog.Evaluate(Signals{"http_title": {"Good Appliance"}}).ProductID)
		require.Len(t, view.Diagnostics, 2)
		for i, id := range []string{unmatchable.ID, obsolete.ID} {
			assert.Contains(t, view.Diagnostics[i].SafeMessage(), id+": ")
			assert.NotEmpty(t, view.Diagnostics[i].Recovery)
		}
	}

	// Another rule can be saved, and the rejected ones disabled one at a time.
	added := privateProduct("local-added", "Added Appliance")
	saveTestRules(t, store, unmatchable, good, obsolete, added)
	assert.Equal(t, SourcePrivate, store.Snapshot().Entries[added.ID].Source)
	assert.Len(t, store.Snapshot().Diagnostics, 2)
	unmatchable.Disabled = true
	saveTestRules(t, store, unmatchable, good, obsolete, added)
	require.Len(t, store.Snapshot().Diagnostics, 1)
	assert.Contains(t, store.Snapshot().Diagnostics[0].SafeMessage(), obsolete.ID)

	// Turning a broken rule back on, or changing it, needs a valid definition.
	unmatchable.Disabled = false
	_, err := store.Preview(store.Snapshot().Revision, []LocalRule{unmatchable, good, obsolete, added})
	require.ErrorIs(t, err, errUnmatchableSignal)
	unmatchable.Disabled = true
	obsolete.YAML += "# edited\n"
	_, err = store.Preview(store.Snapshot().Revision, []LocalRule{unmatchable, good, obsolete, added})
	require.ErrorIs(t, err, ErrInvalidPrivateRules)
	assert.Contains(t, RuleConflictMessage(err), obsolete.ID)
}

// The previous revision may hold the rejected rule too, or be the only one that does.
func TestStoreRollbackKeepsRejectedRules(t *testing.T) {
	good := privateProduct("local-good", "Good Appliance")
	unmatchable := privateSignalProduct(httpServer, "exact", "nginx")
	previous := []LocalRule{unmatchable, good}
	for name, current := range map[string][]LocalRule{
		"in both revisions":        {unmatchable},
		"in the previous revision": {},
	} {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			storedState(t, workDir, savedCatalog{Rules: current, Previous: &previous})
			store := openTestStore(t, workDir, "")
			preview, err := store.PreviewRollback(store.Snapshot().Revision)
			require.NoError(t, err)
			require.Len(t, preview.Diagnostics(), 1)
			assert.Contains(t, preview.Diagnostics()[0].SafeMessage(), unmatchable.ID)
			require.NoError(t, store.Save(preview))
			for _, view := range []Snapshot{store.Snapshot(), openTestStore(t, workDir, "").Snapshot()} {
				assert.Equal(t, previous, view.Private)
				assert.Equal(t, SourcePrivate, view.Entries[good.ID].Source)
				require.Len(t, view.Diagnostics, 1)
				assert.Contains(t, view.Diagnostics[0].SafeMessage(), unmatchable.ID)
			}
		})
	}
}

// A rejected platform takes the products that name it along, and nothing else.
func TestStoreRejectsRulesWithUnavailablePlatform(t *testing.T) {
	platform := privatePlatform("local-stack", "stack-")
	platform.YAML = strings.Replace(platform.YAML, "schema_version: 1", "schema_version: 99", 1)
	onPlatform := func(rule LocalRule) LocalRule {
		rule.YAML += "platforms: [local-stack]\n"
		return rule
	}
	dependent := onPlatform(privateProduct("local-dependent", "Dependent"))
	good := privateProduct("local-good", "Good Appliance")
	workDir := t.TempDir()
	override := onPlatform(overrideDSM(t, openTestStore(t, workDir, ""), "Private DSM"))
	storedState(t, workDir, savedCatalog{Rules: []LocalRule{dependent, platform, override, good}})
	store := openTestStore(t, workDir, "")
	view := store.Snapshot()
	assert.Equal(t, SourcePrivate, view.Entries[good.ID].Source)
	assert.Equal(t, SourceEmbedded, view.Entries[builtinDSM].Source, "the replaced definition is back")
	assert.NotContains(t, view.Entries, dependent.ID)
	messages := make([]string, 0, len(view.Diagnostics))
	for _, diagnostic := range view.Diagnostics {
		messages = append(messages, diagnostic.SafeMessage())
	}
	assert.Equal(t, []string{
		"local-stack: unsupported schema_version",
		"local-dependent: references a platform that is not available",
		"local-dsm-override: references a platform that is not available",
	}, messages)

	// Repairing the platform brings all of them back.
	saveTestRules(t, store, dependent, privatePlatform("local-stack", "stack-"), override, good)
	view = store.Snapshot()
	for _, id := range []string{"local-stack", dependent.ID, builtinDSM, good.ID} {
		assert.Equal(t, SourcePrivate, view.Entries[id].Source, id)
	}
	require.Len(t, view.Diagnostics, 1)
	assert.Contains(t, view.Diagnostics[0].Message, "shadows embedded")
}

// Two entries can share an ID only in a hand-edited file. Each rejected entry
// excuses one rejection, so a broken copy cannot take the place of the rule
// that is active.
func TestStoreKeepsActiveRuleOverRejectedDuplicate(t *testing.T) {
	active := privateProduct("local-twin", "Twin Appliance")
	broken := active
	broken.YAML = strings.Replace(broken.YAML, "schema_version: 1", "schema_version: 99", 1)
	workDir := t.TempDir()
	storedState(t, workDir, savedCatalog{Rules: []LocalRule{active, broken}})
	store := openTestStore(t, workDir, "")
	view := store.Snapshot()
	require.Equal(t, SourcePrivate, view.Entries[active.ID].Source)
	require.Len(t, view.Diagnostics, 1)

	_, err := store.Preview(view.Revision, []LocalRule{broken, broken})
	require.ErrorIs(t, err, ErrInvalidPrivateRules)

	// The rejected copy still does not block other changes.
	added := privateProduct("local-added", "Added Appliance")
	saveTestRules(t, store, active, broken, added)
	assert.Equal(t, SourcePrivate, store.Snapshot().Entries[active.ID].Source)
	assert.Equal(t, SourcePrivate, store.Snapshot().Entries[added.ID].Source)
}

func TestStoreUnchangedSaveKeepsRecoveryPoint(t *testing.T) {
	good := privateProduct("local-good", "Good Appliance")
	for name, rule := range map[string]LocalRule{
		"valid rule":    privateProduct("local-other", "Other Appliance"),
		"rejected rule": privateSignalProduct(httpServer, "exact", "nginx"),
	} {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			previous := []LocalRule{good}
			storedState(t, workDir, savedCatalog{Rules: []LocalRule{good, rule}, Previous: &previous})
			store := openTestStore(t, workDir, "")
			before, state := store.Snapshot(), readTestState(t, workDir)

			saveTestRules(t, store, good, rule)
			assert.Equal(t, state, readTestState(t, workDir))
			assert.Equal(t, before.Revision, store.Snapshot().Revision)
			assert.Equal(t, before.Diagnostics, store.Snapshot().Diagnostics)
			require.True(t, store.Snapshot().CanRollback)

			require.NoError(t, store.Rollback(store.Snapshot().Revision))
			assert.Equal(t, previous, store.Snapshot().Private)
		})
	}
}
