//go:build linux

package nmapexec

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/Ullaakut/nmap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const helperEnv = "NMAPEXEC_TEST_HELPER"

// TestMain lets the test binary act as a stand-in scanorama process that
// runs nmap and is then SIGKILLed by the test.
func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		_, _, _ = Run(context.Background(), nmap.WithTargets("127.0.0.1"))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRun_NmapDiesWithKilledParent(t *testing.T) {
	pidFile := installFakeNmap(t, longRunningNmap)

	helper := exec.Command(os.Args[0], "-test.run=^$")
	helper.Env = append(os.Environ(), helperEnv+"=1")
	require.NoError(t, helper.Start())
	t.Cleanup(func() { _ = helper.Process.Kill(); _ = helper.Wait() })

	pid := waitForPID(t, pidFile)
	require.True(t, processAlive(pid), "fake nmap should be running")

	// SIGKILL: no deferred cleanup or shutdown code runs in the helper.
	require.NoError(t, helper.Process.Kill())
	_ = helper.Wait()

	assert.Eventually(t, func() bool { return !processAlive(pid) }, waitTimeout, pollInterval,
		"nmap kept running after its parent was SIGKILLed")
}
