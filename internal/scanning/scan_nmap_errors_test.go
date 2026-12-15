package scanning

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// installFakeNmap makes nmapexec run an executable shell script in place of
// nmap until the test ends.
func installFakeNmap(t *testing.T, body string) {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "nmap")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\n"+body), 0o755))
	nmapexec.SetForTest(t, nmapexec.BinaryRunner(binary))
}

func fakeScanConfig(scanType string, timeoutSec int) *ScanConfig {
	return &ScanConfig{
		Targets:    []string{"127.0.0.1"},
		Ports:      "80",
		ScanType:   scanType,
		TimeoutSec: timeoutSec,
	}
}

// RunScanWithContext matches on the text of nmap's errors; these pin that
// the errors nmapexec returns still produce the right codes and messages.
func TestRunScanWithContext_NmapPrivilegeError(t *testing.T) {
	installFakeNmap(t, "echo 'You requested a scan type which requires root privileges.' >&2\nexit 1\n")
	config := fakeScanConfig(scanTypeSYN, 0)

	_, err := RunScanWithContext(context.Background(), config, nil)

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeScanFailed), "got %v", err)
	assert.Contains(t, err.Error(), privilegeErrorMessage(config))
}

func TestRunScanWithContext_NmapTimeout(t *testing.T) {
	installFakeNmap(t, "exec sleep 300\n")
	config := fakeScanConfig(scanTypeConnect, 1)

	_, err := RunScanWithContext(context.Background(), config, nil)

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeTimeout), "got %v", err)
}

func TestRunScanWithContext_NmapFailure(t *testing.T) {
	installFakeNmap(t, "exit 2\n")
	config := fakeScanConfig(scanTypeConnect, 0)

	_, err := RunScanWithContext(context.Background(), config, nil)

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeScanFailed), "got %v", err)
	assert.Contains(t, err.Error(), "scanner execution failed")
}
