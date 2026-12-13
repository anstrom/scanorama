package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

func TestSetLogFile_DaemonLogGoesToFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	f, err := os.Create(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	d := New(config.Default())
	d.SetLogFile(f)
	d.logger.Println("hello from the daemon")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "[daemon]")
	assert.Contains(t, string(data), "hello from the daemon")
	assert.Same(t, f, d.logFile, "fork hands the same file to the child as stdout/stderr")
}

func TestSetLogFile_NilKeepsStdout(t *testing.T) {
	d := New(config.Default())
	d.SetLogFile(nil)

	assert.Nil(t, d.logFile)
	assert.Equal(t, os.Stdout, d.logger.Writer())
}

func TestChildProcAttr_LogFileBecomesStdoutAndStderr(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "daemon.log"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	attr := childProcAttr(f)

	require.Len(t, attr.Files, 3)
	assert.Nil(t, attr.Files[0], "stdin stays closed")
	assert.Same(t, f, attr.Files[1])
	assert.Same(t, f, attr.Files[2])
	assert.Contains(t, attr.Env, daemonChildEnv+"=1", "the child must not fork again")
	require.NotNil(t, attr.Sys)
	assert.True(t, attr.Sys.Setsid, "the child gets its own session")
}

func TestChildProcAttr_NoLogFileDetachesAllOutput(t *testing.T) {
	attr := childProcAttr(nil)

	assert.Equal(t, []*os.File{nil, nil, nil}, attr.Files)
}

func TestWithLogHint(t *testing.T) {
	base := errors.New("daemon exited during startup (exit status 1)")

	f, err := os.Create(filepath.Join(t.TempDir(), "daemon.log"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	withFile := withLogHint(base, f)
	assert.ErrorIs(t, withFile, base)
	assert.Contains(t, withFile.Error(), "see "+f.Name())

	without := withLogHint(base, nil)
	assert.ErrorIs(t, without, base)
	assert.Contains(t, without.Error(), "start with --log-file")
}

func TestWaitForChildStartup_ChildExitWithinWindowFails(t *testing.T) {
	wait := func() (*os.ProcessState, error) { return nil, errors.New("exit status 1") }

	err := waitForChildStartup(wait, time.Second)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "daemon exited during startup")
	assert.Contains(t, err.Error(), "exit status 1")
}

func TestWaitForChildStartup_ChildStillRunningSucceeds(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	wait := func() (*os.ProcessState, error) {
		<-block
		return nil, nil
	}

	start := time.Now()
	err := waitForChildStartup(wait, 50*time.Millisecond)

	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 50*time.Millisecond)
}

func TestWaitForChildStartup_RealProcessExit(t *testing.T) {
	// A real child that fails at once, the way a daemon with a bad config does.
	exe, err := os.Executable()
	require.NoError(t, err)
	proc, err := os.StartProcess(exe, []string{exe, "-test.run=^$", "-test.bogus-flag"},
		&os.ProcAttr{Files: []*os.File{nil, nil, nil}})
	require.NoError(t, err)

	err = waitForChildStartup(proc.Wait, 5*time.Second)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "exit status")
}
