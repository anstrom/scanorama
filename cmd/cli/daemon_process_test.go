package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

const (
	fakeDaemonEnv   = "SCANORAMA_TEST_FAKE_DAEMON"
	fakeDaemonHangs = "ignore-sigterm"

	testStopTimeout = 10 * time.Second
)

// canIdentify is false on systems where a running daemon cannot be told from
// other programs. The commands must then refuse to act on it.
const canIdentify = runtime.GOOS == "linux" || runtime.GOOS == "darwin"

// TestFakeDaemonProcess is not a test: startFakeDaemon runs it in a child
// process, which waits until its stdin closes.
func TestFakeDaemonProcess(t *testing.T) {
	if os.Getenv(fakeDaemonEnv) == "" {
		return // run directly; CI rejects skipped tests
	}
	if os.Getenv(fakeDaemonEnv) == fakeDaemonHangs {
		signal.Ignore(syscall.SIGTERM)
	}
	fmt.Println("ready")
	_, _ = os.Stdin.Read(make([]byte, 1))
}

// startFakeDaemon starts a child process with the command line of a scanorama
// daemon. Its mode is fakeDaemonHangs or anything else for one that stops on
// SIGTERM.
func startFakeDaemon(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFakeDaemonProcess$", "daemon", "start")
	cmd.Env = append(os.Environ(), fakeDaemonEnv+"="+mode)
	_, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	_, err = bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	return cmd
}

// startSleep starts a process that has nothing to do with scanorama.
func startSleep(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func writePIDFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "daemon.pid")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestDaemonStatus_Running(t *testing.T) {
	pid := strconv.Itoa(startFakeDaemon(t, "stops").Process.Pid)
	var out bytes.Buffer

	err := printDaemonStatus(&out, writePIDFile(t, pid))

	if !canIdentify {
		require.ErrorContains(t, err, "daemon status unknown")
		return
	}
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Status: Running")
	assert.Contains(t, out.String(), "PID: "+pid)
}

func TestDaemonStatus_NotRunning(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, printDaemonStatus(&out, filepath.Join(t.TempDir(), "missing.pid")))
	assert.Contains(t, out.String(), "Status: Not running")
	assert.Contains(t, out.String(), "(not found)")

	out.Reset()
	pid := strconv.Itoa(startSleep(t).Process.Pid)
	require.NoError(t, printDaemonStatus(&out, writePIDFile(t, pid)))
	assert.Contains(t, out.String(), "Status: Not running")
	assert.Contains(t, out.String(), "stale: PID "+pid)
}

// A PID file that cannot be used says nothing about the daemon.
func TestDaemonStatusAndStop_UnusablePIDFile(t *testing.T) {
	files := map[string]string{"invalid": writePIDFile(t, "not-a-pid")}
	if os.Getuid() != 0 { // root can read every file
		files["unreadable"] = writePIDFile(t, "42")
		require.NoError(t, os.Chmod(files["unreadable"], 0))
	}
	for name, path := range files {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			assert.ErrorContains(t, printDaemonStatus(&out, path), "daemon status unknown")
			assert.Error(t, stopDaemon(&out, path, testStopTimeout))
			assert.Empty(t, out.String())
		})
	}
}

func TestStopDaemon_StopsDaemon(t *testing.T) {
	cmd := startFakeDaemon(t, "stops")
	var out bytes.Buffer

	err := stopDaemon(&out, writePIDFile(t, strconv.Itoa(cmd.Process.Pid)), testStopTimeout)

	if !canIdentify {
		require.ErrorContains(t, err, "cannot tell whether process")
		assertStillRunning(t, cmd)
		return
	}
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Daemon stopped successfully")
	_ = cmd.Wait()
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.Equal(t, syscall.SIGTERM, status.Signal())
}

func TestStopDaemon_KillsDaemonAfterTimeout(t *testing.T) {
	cmd := startFakeDaemon(t, fakeDaemonHangs)
	var out bytes.Buffer

	require.NoError(t, stopDaemon(&out, writePIDFile(t, strconv.Itoa(cmd.Process.Pid)), 300*time.Millisecond))

	assert.Contains(t, out.String(), "Daemon force-stopped")
	_ = cmd.Wait()
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.Equal(t, syscall.SIGKILL, status.Signal())
}

func TestStopDaemon_NotRunning(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, stopDaemon(&out, filepath.Join(t.TempDir(), "missing.pid"), testStopTimeout))
	assert.Contains(t, out.String(), "Daemon is not running")
}

func TestStopDaemon_LeavesUnrelatedProcessAlone(t *testing.T) {
	cmd := startSleep(t)
	var out bytes.Buffer

	require.NoError(t, stopDaemon(&out, writePIDFile(t, strconv.Itoa(cmd.Process.Pid)), testStopTimeout))

	assert.Contains(t, out.String(), "Daemon is not running (stale PID file")
	assertStillRunning(t, cmd)
}

// assertStillRunning asserts that nothing has stopped the child process cmd.
func assertStillRunning(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	var status syscall.WaitStatus
	reaped, err := syscall.Wait4(cmd.Process.Pid, &status, syscall.WNOHANG, nil)
	require.NoError(t, err)
	assert.Zero(t, reaped, "the process must keep running")
}

func TestDaemonStopTimeout(t *testing.T) {
	tests := []struct {
		name       string
		configured time.Duration
		want       time.Duration
	}{
		{"low value may be newer than the running daemon", 2 * time.Second, 35 * time.Second},
		{"high value", time.Minute, 65 * time.Second},
		{"overflow", math.MaxInt64 - time.Second, math.MaxInt64},
	}
	for _, tt := range tests {
		cfg := config.Default()
		cfg.Daemon.ShutdownTimeout = tt.configured
		assert.Equal(t, tt.want, daemonStopTimeout(cfg), tt.name)
	}
	assert.Equal(t, 35*time.Second, daemonStopTimeout(nil), "no config")
}
