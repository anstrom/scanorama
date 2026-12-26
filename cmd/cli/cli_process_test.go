package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// cliProcessEnv marks a child process that is to act as the scanorama binary.
const cliProcessEnv = "SCANORAMA_TEST_CLI_PROCESS"

// TestCLIProcess is not a test: runCLI runs it in a child process, which runs
// the command line after "--" the way the scanorama binary does, so that
// commands that exit can be tested.
func TestCLIProcess(t *testing.T) {
	if os.Getenv(cliProcessEnv) == "" {
		return // run directly; CI rejects skipped tests
	}
	os.Args = append([]string{appName}, os.Args[slices.Index(os.Args, "--")+1:]...)
	Execute()
	os.Exit(0)
}

// cliResult is what a command line run by runCLI did.
type cliResult struct {
	stdout string
	stderr string
	code   int
}

// cliTimeout ends a command line that stays running, such as a server command
// that was meant to be refused.
const cliTimeout = time.Minute

// runCLI runs scanorama with args in dir, using the API at serverURL.
func runCLI(t *testing.T, dir, serverURL string, args ...string) cliResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), cliTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestCLIProcess$", "--"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), cliProcessEnv+"=1",
		serverURLEnv+"="+serverURL, "SCANORAMA_API_KEY=test-key")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	require.NoError(t, ctx.Err(), "the command did not end; stderr: %s", stderr.String())
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		require.NoError(t, err)
	}
	return cliResult{stdout: stdout.String(), stderr: stderr.String(), code: cmd.ProcessState.ExitCode()}
}

// fakeDatabaseDir returns a directory whose config.yaml names a database that
// drops every connection, and the count of connections made to it. A command
// run there cannot get as far as starting a server.
func fakeDatabaseDir(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	connections := &atomic.Int32{}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			_ = conn.Close()
		}
	}()

	dir := t.TempDir()
	config := fmt.Sprintf(`database:
  host: 127.0.0.1
  port: %d
  username: u
  database: d
  ssl_mode: disable
api:
  host: 127.0.0.1
  port: 7391
daemon:
  pid_file: %s
`, listener.Addr().(*net.TCPAddr).Port, filepath.Join(dir, "daemon.pid"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(config), 0o600))
	return dir, connections
}
