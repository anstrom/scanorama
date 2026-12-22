package products

import (
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuleConflictRedaction(t *testing.T) {
	store := openTestStore(t, t.TempDir(), "")
	for _, id := range []string{"local-valid", "/secret/path"} {
		_, err := store.Preview(store.Snapshot().Revision, []LocalRule{{ID: id, YAML: "private-data: secret"}})
		require.ErrorIs(t, err, ErrInvalidPrivateRules)
		message := RuleConflictMessage(err)
		assert.NotEmpty(t, message)
		assert.NotContains(t, message, "secret")
		assert.NotContains(t, CatalogFailureReason(err), "secret")
		assert.NotContains(t, CatalogFailureReason(err), id)
		if id == "local-valid" {
			assert.Contains(t, message, id)
		}
	}
	err := &os.PathError{Path: "/secret/path", Op: "open", Err: syscall.EACCES}
	assert.Equal(t, "permission denied", CatalogFailureReason(err))
}

func TestCatalogDirectoryDiagnostics(t *testing.T) {
	work := t.TempDir()
	store := openTestStore(t, work, "")
	saveTestRules(t, store, privateProduct("local-kept", "Kept"))
	require.NoError(t, os.Chmod(store.dir, 0o750))
	_, err := OpenStore(work, "")
	require.ErrorIs(t, err, errPrivateDirMode)
	assert.Contains(t, CatalogFailureReason(err), "0700")
	assert.NotContains(t, CatalogFailureReason(err), work)

	require.NoError(t, os.Chmod(store.dir, privateDirMode))
	require.NoError(t, os.Rename(store.dir, store.dir+".backup"))
	require.ErrorIs(t, store.Reload(), os.ErrNotExist)
	view := store.Snapshot()
	require.Len(t, view.Diagnostics, 1)
	assert.NotContains(t, view.Diagnostics[0].SafeMessage(), work)
	assert.Equal(t, SourcePrivate, view.Entries["local-kept"].Source)
	assert.NoDirExists(t, store.dir)
}
