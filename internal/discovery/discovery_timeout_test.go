package discovery

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/nmapexec"
)

// writeFakeNmap writes an executable shell script standing in for nmap and
// makes nmapexec run it in place of nmap until the test ends.
func writeFakeNmap(t *testing.T, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake nmap is a POSIX shell script")
	}
	path := filepath.Join(t.TempDir(), "nmap")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700))
	nmapexec.SetForTest(t, nmapexec.BinaryRunner(path))
}

func TestNmapDiscoveryWithTargets_EnforcesTimeout(t *testing.T) {
	// exec replaces the shell, so killing the process also closes stdout.
	writeFakeNmap(t, "exec sleep 30")
	engine := &Engine{}
	scanTimeout := 200 * time.Millisecond

	start := time.Now()
	// The parent context has no deadline: the timeout must come from the engine.
	result, err := engine.nmapDiscoveryWithTargets(context.Background(),
		[]string{"10.0.0.1"}, &Config{Method: methodPing}, scanTimeout)
	elapsed := time.Since(start)

	require.Error(t, err)
	assert.ErrorIs(t, err, nmap.ErrScanTimeout)
	assert.Contains(t, err.Error(), "timed out after 200ms")
	assert.Nil(t, result.hosts)
	assert.Less(t, elapsed, 10*time.Second, "nmap must be killed when the timeout expires")
}

func TestNmapDiscoveryWithTargets_CompletesWithinTimeout(t *testing.T) {
	xml := `<?xml version="1.0"?>` +
		`<nmaprun><host><status state="up"/><address addr="10.0.0.5" addrtype="ipv4"/></host>` +
		`<host><status state="down"/><address addr="10.0.0.6" addrtype="ipv4"/></host></nmaprun>`
	writeFakeNmap(t, "printf '%s' '"+xml+"'")
	engine := &Engine{}

	result, err := engine.nmapDiscoveryWithTargets(context.Background(),
		[]string{"10.0.0.5", "10.0.0.6"}, &Config{Method: methodPing}, 10*time.Second)

	require.NoError(t, err)
	require.Len(t, result.hosts, 1)
	assert.Equal(t, "10.0.0.5", result.hosts[0].IPAddress.String())
	assert.Equal(t, methodPing, result.hosts[0].Method)
}

func TestNmapDiscoveryWithTargets_ParentDeadlineReported(t *testing.T) {
	writeFakeNmap(t, "exec sleep 30")
	engine := &Engine{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err := engine.nmapDiscoveryWithTargets(ctx,
		[]string{"10.0.0.1"}, &Config{Method: methodPing}, time.Minute)

	require.Error(t, err)
	assert.ErrorIs(t, err, nmap.ErrScanTimeout)
	assert.Contains(t, err.Error(), "caller deadline exceeded")
	assert.NotContains(t, err.Error(), "timed out after 1m0s")
}
