package nmapexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	pidFileEnv   = "FAKE_NMAP_PIDFILE"
	argsFileEnv  = "FAKE_NMAP_ARGSFILE"
	waitTimeout  = 10 * time.Second
	pollInterval = 10 * time.Millisecond
)

// longRunningNmap records its PID and then blocks, like a slow sweep.
const longRunningNmap = `echo $$ > "$` + pidFileEnv + `"
exec sleep 300
`

const minimalXML = `<?xml version="1.0"?>
<nmaprun scanner="nmap" args="nmap -sn 127.0.0.1" start="1700000000" version="7.95">
<host><status state="up" reason="syn-ack"/><address addr="127.0.0.1" addrtype="ipv4"/></host>
<runstats><finished time="1700000001" elapsed="0.10" exit="success"/>` +
	`<hosts up="1" down="0" total="1"/></runstats>
</nmaprun>
`

// installFakeNmap puts an executable "nmap" shell script first in PATH, lets
// Run execute it, and returns a path the script can write its PID to.
func installFakeNmap(t *testing.T, body string) (pidFile string) {
	t.Helper()
	t.Setenv(RealNmapEnv, "1")
	dir := t.TempDir()
	script := "#!/bin/sh\n" + body
	require.NoError(t, os.WriteFile(filepath.Join(dir, binaryName), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	pidFile = filepath.Join(dir, "nmap.pid")
	t.Setenv(pidFileEnv, pidFile)
	return pidFile
}

// waitForPID waits until the fake nmap has written its PID.
func waitForPID(t *testing.T, pidFile string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil
	}, waitTimeout, pollInterval, "fake nmap never started")
	return pid
}

type runResult struct {
	result   *nmap.Run
	warnings []string
	err      error
}

// runAsync starts Run in the background.
func runAsync(ctx context.Context) <-chan runResult {
	ch := make(chan runResult, 1)
	go func() {
		r, w, err := Run(ctx, nmap.WithTargets("127.0.0.1"), nmap.WithPingScan())
		ch <- runResult{r, w, err}
	}()
	return ch
}

func awaitResult(t *testing.T, ch <-chan runResult) runResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(waitTimeout):
		t.Fatal("Run did not return after nmap was stopped")
		return runResult{}
	}
}

func TestRun_ParsesXMLAndPassesArgs(t *testing.T) {
	installFakeNmap(t, `printf '%s\n' "$@" > "$`+argsFileEnv+`"
cat <<'EOF'
`+minimalXML+`EOF
`)
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv(argsFileEnv, argsFile)

	result, warnings, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"), nmap.WithPingScan())

	require.NoError(t, err)
	assert.Empty(t, warnings)
	require.Len(t, result.Hosts, 1)
	assert.Equal(t, "127.0.0.1", result.Hosts[0].Addresses[0].Addr)
	assert.Equal(t, "up", result.Hosts[0].Status.State)

	args, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Equal(t, []string{"127.0.0.1", "-sn", "-oX", "-"}, strings.Fields(string(args)))
}

func TestRun_CancelKillsNmap(t *testing.T) {
	pidFile := installFakeNmap(t, longRunningNmap)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := runAsync(ctx)
	pid := waitForPID(t, pidFile)
	require.True(t, processAlive(pid), "fake nmap should be running")

	cancel()
	r := awaitResult(t, ch)

	assert.ErrorIs(t, r.err, nmap.ErrScanInterrupt)
	assert.False(t, processAlive(pid), "nmap must be dead once Run returns")
}

func TestRun_DeadlineKillsNmap(t *testing.T) {
	pidFile := installFakeNmap(t, longRunningNmap)
	// Long enough for /bin/sh to start and write its PID on a slow runner.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	r, _, err := Run(ctx, nmap.WithTargets("127.0.0.1"))

	assert.Nil(t, r)
	assert.ErrorIs(t, err, nmap.ErrScanTimeout)
	assert.False(t, processAlive(waitForPID(t, pidFile)), "nmap must be dead once Run returns")
}

func TestHalt_KillsRunningNmapAndRefusesNewUntilResumed(t *testing.T) {
	pidFile := installFakeNmap(t, longRunningNmap)
	t.Cleanup(Resume)

	// A context that is never canceled, like the detached ones some
	// discovery and scan jobs run under.
	ch := runAsync(context.Background())
	pid := waitForPID(t, pidFile)

	haltCtx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	require.NoError(t, Halt(haltCtx))

	assert.False(t, processAlive(pid), "Halt must wait until nmap has exited")
	r := awaitResult(t, ch)
	assert.ErrorIs(t, r.err, ErrHalted)
	assert.ErrorIs(t, r.err, nmap.ErrScanInterrupt, "ErrHalted wraps ErrScanInterrupt")

	// While halted, Run must not start nmap at all.
	require.NoError(t, os.Remove(pidFile))
	_, _, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))
	assert.ErrorIs(t, err, ErrHalted)
	_, statErr := os.Stat(pidFile)
	assert.True(t, os.IsNotExist(statErr), "nmap was started during a Halt")

	Resume()

	ctx, cancelRun := context.WithCancel(context.Background())
	ch = runAsync(ctx)
	waitForPID(t, pidFile)
	cancelRun()
	assert.ErrorIs(t, awaitResult(t, ch).err, nmap.ErrScanInterrupt)
}

func TestHalt_WithNothingRunning(t *testing.T) {
	installFakeNmap(t, `cat <<'EOF'
`+minimalXML+`EOF
`)
	t.Cleanup(Resume)

	require.NoError(t, Halt(context.Background()))
	_, _, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))
	assert.ErrorIs(t, err, ErrHalted)

	Resume()
	_, _, err = Run(context.Background(), nmap.WithTargets("127.0.0.1"))
	assert.NoError(t, err)
}

func TestHalt_ReturnsErrorWhenContextEndsFirst(t *testing.T) {
	r := &registry{running: make(map[*process]struct{})}
	_, release, err := r.add(context.Background())
	require.NoError(t, err)
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = r.halt(ctx)

	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	_, _, err = r.add(context.Background())
	assert.ErrorIs(t, err, ErrHalted, "the halt holds even when waiting timed out")
}

func TestRun_StderrRequiresRoot(t *testing.T) {
	installFakeNmap(t, `echo "TCP/IP fingerprinting (for OS scan) requires root privileges." >&2
exit 1
`)
	_, warnings, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))

	assert.ErrorIs(t, err, nmap.ErrRequiresRoot)
	assert.Contains(t, warnings, "TCP/IP fingerprinting (for OS scan) requires root privileges.")
}

func TestRun_ExitStatusError(t *testing.T) {
	installFakeNmap(t, "exit 3\n")

	_, _, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))

	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 3, exitErr.ExitCode())
}

func TestRun_InterruptedExitStatus(t *testing.T) {
	installFakeNmap(t, "exit 130\n")

	_, _, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))

	assert.ErrorIs(t, err, nmap.ErrScanInterrupt)
}

func TestRun_UnparsableOutput(t *testing.T) {
	installFakeNmap(t, "echo '<nmaprun><host>'\n")

	_, warnings, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))

	assert.ErrorIs(t, err, nmap.ErrParseOutput)
	assert.NotEmpty(t, warnings)
}

func TestRun_XMLErrorMessage(t *testing.T) {
	installFakeNmap(t, `cat <<'EOF'
<nmaprun><runstats><finished errormsg="Error resolving name &quot;nope&quot;"/></runstats></nmaprun>
EOF
`)
	_, _, err := Run(context.Background(), nmap.WithTargets("nope"))

	assert.ErrorIs(t, err, nmap.ErrResolveName)
}

func TestRun_NmapNotInstalled(t *testing.T) {
	t.Setenv(RealNmapEnv, "1")
	t.Setenv("PATH", t.TempDir())

	_, _, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))

	assert.True(t, errors.Is(err, nmap.ErrNmapNotInstalled), "got %v", err)
}

func TestRunBinary_UsesGivenBinaryNotPATH(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "custom-nmap")
	script := "#!/bin/sh\ncat <<'EOF'\n" + minimalXML + "EOF\n"
	require.NoError(t, os.WriteFile(binary, []byte(script), 0o755))
	// /bin for cat; no nmap anywhere in PATH.
	t.Setenv("PATH", "/bin")
	t.Setenv(RealNmapEnv, "1")

	result, _, err := RunBinary(context.Background(), binary, nmap.WithTargets("127.0.0.1"))

	require.NoError(t, err)
	require.Len(t, result.Hosts, 1)
	assert.Equal(t, "127.0.0.1", result.Hosts[0].Addresses[0].Addr)
}
