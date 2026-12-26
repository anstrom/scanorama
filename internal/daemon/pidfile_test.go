package daemon

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fakeDaemonEnv = "SCANORAMA_TEST_FAKE_DAEMON"

// canIdentify is false on systems where a running daemon cannot be told from
// other programs. The commands must then refuse to act on it.
const canIdentify = runtime.GOOS == "linux" || runtime.GOOS == "darwin"

// assertIsDaemon asserts that pid is identified as a daemon, or on systems
// that cannot do that, that the check fails.
func assertIsDaemon(t *testing.T, pid int) {
	t.Helper()
	running, err := IsDaemonProcess(pid)
	assert.Equal(t, canIdentify, running)
	if canIdentify {
		assert.NoError(t, err)
	} else {
		assert.ErrorContains(t, err, "cannot be identified on this system")
	}
}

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
	assertIsDaemon(t, startFakeDaemon(t))

	running, err := IsDaemonProcess(startSleep(t))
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

	assertIsDaemon(t, startFakeDaemonAs(t, renamed))
}

// The kernel knows the executable of a daemon that was started with a
// relative path and has changed its working directory since.
func TestIsDaemonProcess_RelativePath(t *testing.T) {
	self, err := os.Executable()
	require.NoError(t, err)
	t.Chdir(filepath.Dir(self))
	pid := startFakeDaemonAs(t, "./"+filepath.Base(self))
	t.Chdir(t.TempDir())

	assertIsDaemon(t, pid)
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

			assert.False(t, running)
			if canIdentify {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, "cannot be identified on this system")
			}
		})
	}
}

func TestIsDaemonStart(t *testing.T) {
	tests := []struct {
		args []string
		want bool
	}{
		{args: []string{"scanorama", "daemon", "start"}, want: true},
		{args: []string{"/usr/bin/scanorama", "--config", "c.yaml", "daemon", "start", "--port", "80"}, want: true},
		{args: []string{"scanorama", "daemon", "--pid-file", "p", "start"}, want: true},
		{args: []string{"scanorama", "daemon", "stop"}},
		{args: []string{"scanorama-old", "api"}},
		{args: []string{"daemon", "start"}},
		{args: nil},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, isDaemonStart(tt.args), "%q", tt.args)
	}
}

// The rules of every platform, whatever system the test runs on.
func TestProcessSource_IsDaemon(t *testing.T) {
	scanoramaBinary, err := os.Executable()
	require.NoError(t, err)
	otherProgram := filepath.Join(t.TempDir(), binaryName)
	require.NoError(t, os.WriteFile(otherProgram, []byte("#!/bin/sh\n"), 0o600))
	missing := filepath.Join(t.TempDir(), binaryName)
	errRead := errors.New("cannot be read")
	daemonArgs := []string{"/opt/scanorama", "daemon", "start"}
	renamedArgs := []string{"./netscan", "daemon", "start"}

	tests := []struct {
		name      string
		args      []string // nil: cannot be read
		exe       string   // empty: cannot be looked up
		trustName bool
		want      bool
		unknown   bool
	}{
		{name: "scanorama", args: daemonArgs, exe: scanoramaBinary, want: true},
		{name: "renamed", args: renamedArgs, exe: scanoramaBinary, want: true},
		{name: "other subcommand", args: []string{"scanorama", "api"}, exe: scanoramaBinary},
		{name: "exited", args: []string{}, exe: ""},
		{name: "other program named scanorama", args: daemonArgs, exe: otherProgram},
		{name: "other program, name trusted", args: daemonArgs, exe: otherProgram, trustName: true},
		{name: "name without executable", args: daemonArgs, unknown: true},
		{name: "name with deleted executable", args: daemonArgs, exe: missing, unknown: true},
		{name: "trusted name without executable", args: daemonArgs, trustName: true, want: true},
		{name: "trusted name with unreadable executable", args: daemonArgs, exe: missing, trustName: true, want: true},
		{name: "other name without executable", args: renamedArgs, trustName: true, unknown: true},
		{name: "scanorama with unreadable arguments", exe: scanoramaBinary, trustName: true, unknown: true},
		{name: "other program with unreadable arguments", exe: otherProgram},
		{name: "nothing readable", trustName: true, unknown: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := processSource{
				args: func(int) ([]string, error) {
					if tt.args == nil {
						return nil, errRead
					}
					return tt.args, nil
				},
				executable: func(int) (string, error) {
					if tt.exe == "" {
						return "", errRead
					}
					return tt.exe, nil
				},
				trustName: tt.trustName,
			}

			got, err := source.isDaemon(42)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.unknown, err != nil, "%v", err)
		})
	}
}

// Only Linux, where another user's executable cannot be looked up, may go by
// the name.
func TestHostProcesses_TrustNameOnlyOnLinux(t *testing.T) {
	assert.Equal(t, runtime.GOOS == "linux", hostProcesses.trustName)
}
