package scanning

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// fakeReport is a script part that prints an nmap report which counts total
// scanned hosts and lists the given ones as up.
func fakeReport(total int, up ...string) string {
	var hosts strings.Builder
	for _, ip := range up {
		hosts.WriteString(`<host><status state="up" reason="syn-ack"/><address addr="` + ip +
			`" addrtype="ipv4"/></host>`)
	}
	return fmt.Sprintf("cat <<'EOF'\n<nmaprun version=\"7.95\">%s<runstats>"+
		`<finished time="1" exit="success"/><hosts up="%d" down="%d" total="%d"/></runstats></nmaprun>`+
		"\nEOF\n", hosts.String(), len(up), total-len(up), total)
}

// The error is what the scan record stores, so it must name the targets.
func TestRunScanWithContext_EveryTargetRejected(t *testing.T) {
	installFakeNmap(t, `cat >&2 <<'EOF'
Failed to resolve "nosuch.example".
Warning: Hostname v6.example resolves, but not to any IPv4 address
WARNING: No targets were specified, so 0 hosts scanned.
EOF
`+fakeReport(0))
	config := fakeScanConfig(scanTypeConnect, 0)
	config.Targets = []string{"nosuch.example", "v6.example"}

	result, err := RunScanWithContext(context.Background(), config, nil)

	assert.Nil(t, result)
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeScanFailed), "got %v", err)
	assert.Contains(t, err.Error(), "nosuch.example (host name does not resolve)")
	assert.Contains(t, err.Error(), "v6.example (host name has no IPv4 address)")
}

func TestRunScanWithContext_NoHostsUpCompletes(t *testing.T) {
	installFakeNmap(t, fakeReport(1))

	result, err := RunScanWithContext(context.Background(), fakeScanConfig(scanTypeConnect, 0), nil)

	require.NoError(t, err)
	assert.Empty(t, result.Hosts)
	assert.Zero(t, result.SkippedTargets.Total)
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
		return oneDownHost(), nil, nil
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

func TestIPv6ValidationBoundsQuotedTarget(t *testing.T) {
	target := "2001:db8::/" + strings.Repeat("1", 4096)
	err := ValidateTargetFamilies(target)
	require.ErrorContains(t, err, "IPv6 targets are not supported")
	require.Less(t, len(err.Error()), 300)
}

func TestScanRejectsIPv6BeforeNmap(t *testing.T) {
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		t.Fatal("unexpected nmap call")
		return nil, nil, nil
	})
	cfg := fakeScanConfig(scanTypeConnect, 0)
	for _, target := range []string{
		"2001:db8::1", "[2001:db8::1]", "2001:db8::/64", "::ffff:192.0.2.1", "[2001:db8::1]/128",
	} {
		cfg.Targets = []string{"192.0.2.1", target}
		_, err := RunScanWithContext(t.Context(), cfg, nil)
		require.ErrorContains(t, err, "IPv6 targets are not supported")
		require.ErrorContains(t, err, target)
		_, err = RunReport(t.Context(), cfg)
		require.ErrorContains(t, err, target)
	}
	cfg.Targets = []string{"192.0.2.1", "192.0.2.0/24", "192.0.2.5-10", "host.example"}
	cfg.Exclusions = []string{"2001:db8::1"}
	require.NoError(t, cfg.Validate())
}

func TestScanRejectsZeroTargets(t *testing.T) {
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return &nmap.Run{}, []string{"WARNING: No targets were specified, so 0 hosts scanned."}, nil
	})
	cfg := fakeScanConfig(scanTypeConnect, 0)
	_, err := RunScanWithContext(t.Context(), cfg, nil)
	require.ErrorContains(t, err, "nmap scanned no targets")
	_, err = RunReport(t.Context(), cfg)
	require.ErrorContains(t, err, "nmap scanned no targets")
	report := []byte(`<nmaprun><runstats><hosts total="0"/></runstats></nmaprun>`)
	_, err = PrepareImport(t.Context(), nil, cfg, report, "")
	require.ErrorContains(t, err, "nmap scanned no targets")
}

func oneDownHost() *nmap.Run {
	run := &nmap.Run{}
	run.Stats.Hosts.Total = 1
	run.Stats.Hosts.Down = 1
	return run
}
