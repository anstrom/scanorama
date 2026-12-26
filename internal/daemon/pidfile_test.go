package daemon

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fakeDaemonEnv = "SCANORAMA_TEST_FAKE_DAEMON"

// TestFakeDaemonProcess is not a test: startFakeDaemon runs it in a child
// process, which waits until its stdin closes.
func TestFakeDaemonProcess(t *testing.T) {
	if os.Getenv(fakeDaemonEnv) == "" {
		return // run directly; CI rejects skipped tests
	}
	fmt.Println("ready")
	_, _ = os.Stdin.Read(make([]byte, 1))
}

// startFakeDaemon starts a child process with the command line of a scanorama
// daemon and returns its PID.
func startFakeDaemon(t *testing.T) int {
	t.Helper()
	return startFakeDaemonAs(t, os.Args[0])
}

// startFakeDaemonAs is startFakeDaemon with the test binary at path.
func startFakeDaemonAs(t *testing.T, path string) int {
	t.Helper()
	cmd := exec.Command(path, "-test.run=^TestFakeDaemonProcess$", "daemon", "--verbose", "start")
	cmd.Env = append(os.Environ(), fakeDaemonEnv+"=1")
	_, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	_, err = bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	return cmd.Process.Pid
}

// startSleep starts a process that has nothing to do with scanorama.
func startSleep(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

func TestReadPIDFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.pid")

	_, err := ReadPIDFile(path)
	require.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, os.WriteFile(path, []byte(" 42\n"), 0o600))
	pid, err := ReadPIDFile(path)
	require.NoError(t, err)
	assert.Equal(t, 42, pid)

	// Signals to 0 and to negative PIDs go to whole process groups.
	for _, content := range []string{"", "not-a-pid", "0", "-1", "12 34", "4294967338"} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		_, err := ReadPIDFile(path)
		assert.ErrorIs(t, err, ErrInvalidPIDFile, "content %q", content)
	}
}

func TestReadPIDFile_UnreadableIsNotMissing(t *testing.T) {
	path := unreadablePIDFile(t)

	_, err := ReadPIDFile(path)
	require.ErrorIs(t, err, os.ErrPermission)
	assert.NotErrorIs(t, err, os.ErrNotExist)

	assert.ErrorIs(t, CheckNotRunning(path), os.ErrPermission)
}

func unreadablePIDFile(t *testing.T) string {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root can read every file")
	}
	path := filepath.Join(t.TempDir(), "daemon.pid")
	require.NoError(t, os.WriteFile(path, []byte("42"), 0o000))
	return path
}

func TestIsDaemonProcess(t *testing.T) {
	running, err := IsDaemonProcess(startFakeDaemon(t))
	require.NoError(t, err)
	assert.True(t, running)

	running, err = IsDaemonProcess(startSleep(t))
	require.NoError(t, err)
	assert.False(t, running)
}

// A daemon that has exited is stopped even before its parent reaps it.
func TestIsDaemonProcess_Exited(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$", "daemon", "start")
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	_, _ = bufio.NewReader(stdout).ReadString(0) // until the process exits

	assert.Eventually(t, func() bool {
		running, err := IsDaemonProcess(cmd.Process.Pid)
		return err == nil && !running
	}, 5*time.Second, 10*time.Millisecond, "exited, not reaped")

	_ = cmd.Wait()
	running, err := IsDaemonProcess(cmd.Process.Pid)
	require.NoError(t, err)
	assert.False(t, running, "reaped")
}

// A restarted container gives the new daemon the PID the old file names.
func TestCheckNotRunning_OwnPIDIsStale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.pid")
	require.NoError(t, os.WriteFile(path, []byte(itoa(os.Getpid())), 0o600))

	assert.NoError(t, CheckNotRunning(path))
}

// A daemon keeps its identity when its binary was renamed.
func TestIsDaemonProcess_RenamedBinary(t *testing.T) {
	self, err := os.Executable()
	require.NoError(t, err)
	renamed := filepath.Join(t.TempDir(), "netscan-old")
	require.NoError(t, os.Symlink(self, renamed))

	running, err := IsDaemonProcess(startFakeDaemonAs(t, renamed))

	require.NoError(t, err)
	assert.True(t, running)
}

// Neither the arguments nor the name of another program make it scanorama.
func TestIsDaemonProcess_OtherProgram(t *testing.T) {
	for _, name := range []string{"sh", binaryName} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", "echo ready; read -r _", "daemon", "start")
			cmd.Args[0] = name
			_, err := cmd.StdinPipe()
			require.NoError(t, err)
			stdout, err := cmd.StdoutPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
			_, err = bufio.NewReader(stdout).ReadString('\n')
			require.NoError(t, err)

			running, err := IsDaemonProcess(cmd.Process.Pid)

			require.NoError(t, err)
			assert.False(t, running)
		})
	}
}

func TestIsDaemonCommand(t *testing.T) {
	const noSuchPID = math.MaxInt32 // its executable cannot be read
	tests := []struct {
		args    []string
		want    bool
		unknown bool
	}{
		{args: []string{"scanorama", "daemon", "start"}, want: true},
		{args: []string{"/usr/bin/scanorama", "--config", "c.yaml", "daemon", "start", "--port", "80"}, want: true},
		{args: []string{"scanorama", "daemon", "--pid-file", "p", "start"}, want: true},
		{args: []string{"./scanorama-old", "daemon", "start"}, unknown: true},
		{args: []string{"scanorama", "daemon", "stop"}},
		{args: []string{"scanorama-old", "api"}},
		{args: []string{"daemon", "start"}},
		{args: nil},
	}
	for _, tt := range tests {
		got, err := isDaemonCommand(noSuchPID, tt.args)
		assert.Equal(t, tt.want, got, "%q", tt.args)
		assert.Equal(t, tt.unknown, err != nil, "%q: %v", tt.args, err)
	}
}
