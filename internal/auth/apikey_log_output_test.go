package auth

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/logging"
)

func TestUpdateLastUsed_LogsFailureAndLeavesStdoutAlone(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()
	mock.ExpectExec("UPDATE api_keys").WillReturnError(errors.New("connection reset"))

	out, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	require.NoError(t, err)
	var logs bytes.Buffer
	origStdout, origLogger := os.Stdout, logging.Default()
	t.Cleanup(func() {
		os.Stdout = origStdout
		logging.SetDefault(origLogger)
		_ = out.Close()
	})
	os.Stdout = out
	logging.SetDefault(&logging.Logger{Logger: slog.New(slog.NewTextHandler(&logs, nil))})

	repo.updateLastUsed("key-1")
	os.Stdout = origStdout

	_, err = out.Seek(0, io.SeekStart)
	require.NoError(t, err)
	stdout, err := io.ReadAll(out)
	require.NoError(t, err)
	assert.Empty(t, string(stdout))
	assert.Contains(t, logs.String(),
		`level=WARN msg="failed to update last_used_at for API key" key_id=key-1 error="connection reset"`)
	assert.NoError(t, mock.ExpectationsWereMet())
}
