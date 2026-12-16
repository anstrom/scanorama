package scanning

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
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

// TestRunScanWithContext_CancelledAfterNmapStoresNothing covers a scan
// stopped just as nmap finished: its result is dropped rather than stored,
// so no results or post-scan hooks follow the stop.
func TestRunScanWithContext_CancelledAfterNmapStoresNothing(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	stopped := stderrors.New("stopped by user")
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		cancel(stopped) // the stop lands after nmap has produced its report
		return &nmap.Run{}, nil, nil
	})

	result, err := RunScanWithContext(ctx, fakeScanConfig(scanTypeConnect, 0), nil)

	require.Error(t, err)
	assert.Nil(t, result)
	assert.ErrorIs(t, err, stopped)
	assert.Contains(t, err.Error(), "scan cancelled before its results were stored")
}

// TestRunScanWithContext_DeadlineAfterNmapKeepsResult covers a scan whose own
// timeout expires just after nmap returned its full report: the report is
// kept, unlike a stop.
func TestRunScanWithContext_DeadlineAfterNmapKeepsResult(t *testing.T) {
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return &nmap.Run{}, nil, nil
	})
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	result, err := RunScanWithContext(expired, fakeScanConfig(scanTypeConnect, 0), nil)

	require.NoError(t, err)
	assert.NotNil(t, result)
}

// TestRunScanWithContext_CancelledRunIsNotAFailure covers nmap killed by a
// stop or shutdown: the error says the scan was cancelled rather than that
// nmap failed.
func TestRunScanWithContext_CancelledRunIsNotAFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		cancel()
		return nil, nil, nmap.ErrScanInterrupt
	})

	_, err := RunScanWithContext(ctx, fakeScanConfig(scanTypeConnect, 0), nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "scan cancelled")
	assert.True(t, errors.IsCode(err, errors.CodeScanFailed))
	assert.ErrorIs(t, err, nmap.ErrScanInterrupt)
}
