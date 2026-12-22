package products

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStoreDirectoryRecovery(t *testing.T) {
	work := t.TempDir()
	store := openTestStore(t, work, "")
	rule := privateProduct("local-appliance", "Private Appliance")
	saveTestRules(t, store, rule)
	saved := store.Snapshot()
	data := readTestState(t, work)
	preview, err := store.Preview(saved.Revision, []LocalRule{})
	require.NoError(t, err)

	dir := filepath.Join(work, localDirName)
	require.NoError(t, os.Chmod(dir, 0o750))
	_, err = OpenStore(work, "")
	require.ErrorIs(t, err, errPrivateDirMode)
	require.ErrorIs(t, store.Reload(), errPrivateDirMode)
	require.ErrorIs(t, store.Save(preview), errPrivateDirMode)
	require.Equal(t, data, readTestState(t, work))
	require.NoError(t, os.Chmod(dir, privateDirMode))

	moved := filepath.Join(work, "detached")
	require.NoError(t, os.Rename(dir, moved))
	require.ErrorIs(t, store.Reload(), os.ErrNotExist)
	require.ErrorIs(t, store.Save(preview), os.ErrNotExist)
	require.NoDirExists(t, dir)
	current := store.Snapshot()
	require.Equal(t, saved.Revision, current.Revision)
	require.Equal(t, SourcePrivate, current.Catalog.Source(rule.ID))
	require.Len(t, current.Diagnostics, 1)
	require.NotEmpty(t, current.Diagnostics[0].Recovery)

	require.NoError(t, os.Rename(moved, dir))
	require.NoError(t, store.Reload())
	require.Empty(t, store.Snapshot().Diagnostics)
	require.Equal(t, data, readTestState(t, work))
}
