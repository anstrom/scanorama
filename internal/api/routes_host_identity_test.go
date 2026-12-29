package api

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/services"
)

func TestLocalRulesOpenErrorHidesPath(t *testing.T) {
	var log bytes.Buffer
	cfg := createTestConfig()
	cfg.Daemon.WorkDir = t.TempDir()
	srv := &Server{config: cfg, logger: slog.New(slog.NewTextHandler(&log, nil))}
	get := srv.localRules(services.NewLocalRuleReader(nil, nil), func(work, _ string) (*evidencerules.Store, error) {
		return nil, &os.PathError{Op: "open", Path: work, Err: os.ErrPermission}
	})
	_, err := get()
	require.ErrorIs(t, err, os.ErrPermission)
	assert.Contains(t, log.String(), "permission denied")
	assert.NotContains(t, log.String(), cfg.Daemon.WorkDir)
}

const localSensorRule = `
product: {kind: hardware, id: local-lab-sensor, name: Lab sensor, vendor: Example Labs}
rules: [{signal: http_title, operator: exact, pattern: Sensor page}]`

func saveLocalRule(t *testing.T, workDir, id, yaml string) {
	t.Helper()
	store, err := evidencerules.OpenStore(workDir, "")
	require.NoError(t, err)
	preview, err := store.Preview(store.Snapshot().Revision, []evidencerules.LocalRule{{ID: id, YAML: yaml}})
	require.NoError(t, err)
	require.NoError(t, store.Save(preview))
}

// Rules that can't be read at the first request come back without a restart.
func TestLocalRulesRetryRejectedFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		workDir := filepath.Join(t.TempDir(), "work")
		cfg := createTestConfig()
		cfg.Daemon.WorkDir = workDir
		srv := &Server{config: cfg, logger: slog.New(slog.DiscardHandler)}
		get := srv.localRules(services.NewLocalRuleReader(nil, nil), evidencerules.OpenStore)
		known := func() bool {
			rules, err := get()
			require.NoError(t, err)
			catalog, err := rules.IdentityCatalog(t.Context())
			require.NoError(t, err)
			_, found := catalog.Products("local-lab-sensor")
			return found
		}
		_, err := get()
		require.Error(t, err, "there is no work directory")

		dir := filepath.Join(workDir, "products.d")
		require.NoError(t, os.Mkdir(workDir, 0o700))
		saveLocalRule(t, workDir, "local-lab-sensor", localSensorRule)
		file := filepath.Join(dir, "rules.json")
		valid, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(file, []byte("{"), 0o600))
		assert.False(t, known(), "the file is invalid")
		opened, err := get()
		require.NoError(t, err)

		time.Sleep(ruleRetryInterval)
		assert.False(t, known(), "it still is")
		require.NoError(t, os.WriteFile(file, valid, 0o600))
		assert.False(t, known(), "it was just read")
		time.Sleep(ruleRetryInterval)
		assert.True(t, known())

		// A valid file is not read again, and the store stays the one that saves use.
		require.NoError(t, os.WriteFile(file, []byte("{"), 0o600))
		time.Sleep(ruleRetryInterval)
		assert.True(t, known())
		again, err := get()
		require.NoError(t, err)
		assert.Same(t, opened, again)
	})
}
