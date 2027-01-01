package evidencerules

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func privateRoot(t *testing.T, workDir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(filepath.Join(workDir, localDirName))
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func fileNames(t *testing.T, workDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(workDir, localDirName))
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestSaveRefusesAnEarlierEdit(t *testing.T) {
	for name, change := range map[string]func(state string) error{
		"edited":  func(state string) error { return os.WriteFile(state, []byte(`{"format":3}`), 0o600) },
		"removed": os.Remove,
		"restored": func(state string) error {
			return os.WriteFile(state, []byte(`{"format":3,"generation":7,"rules":[]}`), 0o600)
		},
	} {
		work := t.TempDir()
		store := openTestStore(t, work, "")
		saveRules(t, store, localProduct("local-a", "A"))
		preview, err := store.Preview(store.Snapshot().Revision, nil)
		require.NoError(t, err)
		require.NoError(t, change(statePath(work)))
		edited, _ := os.ReadFile(statePath(work))
		require.Error(t, store.Save(preview), name)
		after, _ := os.ReadFile(statePath(work))
		assert.Equal(t, edited, after, name)
		assert.NotEmpty(t, suggestion(t, store.Snapshot().Catalog, "A"), "the last valid rules stay active")
	}
}

// A save that fails halfway leaves the old file and nothing else.
func TestFailedSaveLeavesNothingBehind(t *testing.T) {
	work := t.TempDir()
	store := openTestStore(t, work, "")
	saveRules(t, store, localProduct("local-a", "A"))
	assert.Equal(t, []string{lockName, stateName}, fileNames(t, work))
	require.NoError(t, os.Remove(statePath(work)))
	require.NoError(t, os.Mkdir(statePath(work), 0o700)) // cannot be replaced by a file
	committed, err := writePrivate(privateRoot(t, work), savedRules{Format: StoreFormat})
	require.ErrorContains(t, err, "activate private rules")
	assert.Nil(t, committed)
	assert.Equal(t, []string{lockName, stateName}, fileNames(t, work))
}

func TestLockFileCannotBeALink(t *testing.T) {
	for name, link := range map[string]func(string, string) error{"hard": os.Link, "symbolic": os.Symlink} {
		work := t.TempDir()
		store := openTestStore(t, work, "")
		preview, err := store.Preview(store.Snapshot().Revision, []LocalRule{localProduct("local-a", "A")})
		require.NoError(t, err)
		old, lock := filepath.Join(work, localDirName, oldStateName), filepath.Join(work, localDirName, lockName)
		require.NoError(t, os.WriteFile(old, []byte(oldFile), 0o600))
		require.NoError(t, link(old, lock))
		require.ErrorContains(t, store.Save(preview), lockName, name)
		assert.Equal(t, oldFile, string(readFile(t, old)))
		assert.NoFileExists(t, statePath(work))
		require.NoError(t, os.Remove(lock))
		require.NoError(t, store.Save(preview), name)
	}
}

// Even a file that cannot be written serves as a lock, so none is opened for it.
func TestExistingLockIsOpenedForReading(t *testing.T) {
	work := t.TempDir()
	openTestStore(t, work, "")
	root := privateRoot(t, work)
	for range 2 {
		lock, err := lockPrivate(root)
		require.NoError(t, err)
		_, err = lock.WriteString("x")
		require.ErrorIs(t, err, syscall.EBADF)
		require.NoError(t, lock.Close())
	}
}

func TestRuleFilesAreStrictAndBounded(t *testing.T) {
	entry := `{"id":"local-a","yaml":""}`
	many := strings.Repeat(entry+",", maxRules) + entry
	for name, tc := range map[string]struct {
		data string
		want error
	}{
		"repeated key":      {`{"format":3,"generation":1,"rules":[` + entry + `],"rules":[]}`, errKeys},
		"other case":        {`{"format":3,"generation":1,"rules":[],"Rules":[]}`, errKeys},
		"case of format":    {`{"format":1,"Format":3,"generation":1,"rules":[]}`, errKeys},
		"folded letter":     {`{"format":3,"generation":1,"ruleſ":[]}`, errKeys},
		"key of an entry":   {`{"format":3,"generation":1,"rules":[{"id":"local-a","ID":"local-b"}]}`, errKeys},
		"repeated override": {`{"format":3,"generation":1,"rules":[{"override":{},"override":null}]}`, errKeys},
		"too many rules":    {`{"format":3,"generation":1,"rules":[` + many + `]}`, errRuleCount},
		"too many previous": {`{"format":3,"generation":1,"rules":[],"previous":[` + many + `]}`, errRuleCount},
		"too large": {
			`{"format":3,"generation":1,"rules":[]}` + strings.Repeat(" ", maxFileBytes), errFileSize,
		},
	} {
		t.Run(name, func(t *testing.T) {
			work, admin := t.TempDir(), t.TempDir()
			store := openTestStore(t, work, admin)
			require.NoError(t, os.WriteFile(statePath(work), []byte(tc.data), 0o600))
			require.ErrorIs(t, store.Reload(), tc.want)
			assert.Contains(t, messages(store.Snapshot().Diagnostics), tc.want.Error())
			require.NoError(t, os.Remove(statePath(work)))
			if name == "too many previous" {
				return
			}
			data := strings.Replace(tc.data, `"generation":1,`, "", 1)
			require.NoError(t, os.WriteFile(filepath.Join(admin, stateName), []byte(data), 0o600))
			require.ErrorIs(t, store.Reload(), tc.want)
		})
	}

	store := openTestStore(t, t.TempDir(), "")
	_, err := store.Preview(store.Snapshot().Revision, make([]LocalRule, maxRules+1))
	require.ErrorIs(t, err, ErrInvalidRules)
	assert.Equal(t, errRuleCount.Error(), RuleConflictMessage(err))

	// Rules that fit alone may not fit together with the previous ones.
	padding := "#" + strings.Repeat("x", maxEntryBytes-300) + "\n"
	const count = maxFileBytes / maxEntryBytes * 3 / 4
	rules := make([]LocalRule, 0, count)
	for i := range count {
		rule := localProduct(fmt.Sprintf("local-%d", i), "A")
		rule.YAML += padding
		rules = append(rules, rule)
	}
	saveRules(t, store, rules...)
	preview, err := store.Preview(store.Snapshot().Revision, rules[1:])
	require.NoError(t, err)
	before := store.Snapshot()
	require.ErrorIs(t, store.Save(preview), errFileSize)
	assert.Equal(t, before, store.Snapshot())
}

func TestGenerationCannotOverflow(t *testing.T) {
	work := t.TempDir()
	openTestStore(t, work, "")
	content := fmt.Sprintf(`{"format":3,"generation":%d,"rules":[]}`, uint64(math.MaxUint64))
	require.NoError(t, os.WriteFile(statePath(work), []byte(content), 0o600))
	store := openTestStore(t, work, "")
	_, err := store.Preview(store.Snapshot().Revision, nil)
	require.ErrorIs(t, err, errGeneration)
	assert.Equal(t, content, string(readFile(t, statePath(work))))
}

func TestBrokenAdministratorLinksFailTheReload(t *testing.T) {
	for name, target := range map[string]string{"file": stateName, "directory": ""} {
		t.Run(name, func(t *testing.T) {
			work, admin := t.TempDir(), filepath.Join(t.TempDir(), "admin")
			require.NoError(t, os.Mkdir(admin, 0o700))
			writeAdmin(t, admin, localProduct("local-site", "Site"))
			store := openTestStore(t, work, admin)
			valid := store.Snapshot()
			broken := filepath.Join(admin, target)
			require.NoError(t, os.RemoveAll(broken))
			require.NoError(t, os.Symlink("missing", broken))
			require.ErrorIs(t, store.Reload(), errBrokenLink)
			assert.Same(t, valid.Catalog, store.Snapshot().Catalog)
			assert.Equal(t, []string{errBrokenLink.Error()}, messages(store.Snapshot().Diagnostics))

			// Without any file, there is no administrator layer.
			require.NoError(t, os.Remove(broken))
			require.NoError(t, store.Reload())
			assert.Empty(t, suggestion(t, store.Snapshot().Catalog, "Site"))
		})
	}
	_, err := openStore(syntheticBundle(t), t.TempDir(), filepath.Join(t.TempDir(), "absent"))
	require.NoError(t, err)
}

// Opening a named pipe would wait for a writer while the store is locked.
func TestAdministratorFileMustBeRegular(t *testing.T) {
	work, admin := t.TempDir(), t.TempDir()
	store := openTestStore(t, work, admin)
	state, pipe := filepath.Join(admin, stateName), filepath.Join(admin, "pipe")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	require.NoError(t, os.Symlink("pipe", state))
	require.ErrorIs(t, store.Reload(), errNotRegular)
	assert.Equal(t, []string{errNotRegular.Error()}, messages(store.Snapshot().Diagnostics))
	require.NoError(t, os.Remove(state))
	require.NoError(t, os.Rename(pipe, state))
	require.ErrorIs(t, store.Reload(), errNotRegular)
	require.NoError(t, os.Remove(state))

	writeAdmin(t, admin, localProduct("local-site", "Site"))
	require.NoError(t, os.Rename(state, filepath.Join(admin, "site.json")))
	require.NoError(t, os.Symlink("site.json", state))
	require.NoError(t, store.Reload())
	assert.Equal(t, "local-site", suggestion(t, store.Snapshot().Catalog, "Site"))
}
