package scanning

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestMixedFamilyScanAndReport(t *testing.T) {
	installFakeNmap(t, `
case " $* " in
  *" -6 "*)
    case " $* " in *" 192.0.2."*) exit 1;; esac
    case " $* " in *" --exclude 2001:db8::2/128 "*) ;; *) exit 2;; esac
    `+strings.Replace(fakeReport(1, "2001:db8::1"), `time="1"`, `time="1" elapsed="0.25"`, 1)+`
    ;;
  *)
    case " $* " in *" 2001:db8:"*) exit 1;; esac
    case " $* " in *" --exclude 192.0.2.2/32 "*) ;; *) exit 2;; esac
    `+strings.Replace(fakeReport(1, "192.0.2.1"), `time="1"`, `time="1" elapsed="0.25"`, 1)+`
    ;;
esac
`)
	cfg := fakeScanConfig(scanTypeConnect, 0)
	cfg.Targets = []string{"192.0.2.1", "2001:db8::1"}
	cfg.Exclusions = []string{"192.0.2.2/32", "2001:db8::2/128"}

	result, err := RunScanWithContext(t.Context(), cfg, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, result.Stats.Total)

	report, err := RunReport(t.Context(), cfg)
	require.NoError(t, err)
	imported, err := ParseReport(report)
	require.NoError(t, err)
	assert.Equal(t, 2, imported.Stats.Total)
	require.Len(t, imported.Hosts, 2)
	assert.Equal(t, 500*time.Millisecond, imported.Duration)
}

func TestMixedFamilyScanReportsPartialFailure(t *testing.T) {
	installFakeNmap(t, `
case " $* " in
  *" -6 "*) `+fakeReport(0)+`;;
  *) `+fakeReport(1, "192.0.2.1")+`;;
esac
`)
	cfg := fakeScanConfig(scanTypeConnect, 0)
	cfg.Targets = []string{"192.0.2.1", "2001:db8::1"}
	result, err := RunScanWithContext(t.Context(), cfg, nil)
	require.ErrorContains(t, err, "IPv4 finished: 1 hosts. IPv6 failed: nmap scanned no targets")
	require.NotNil(t, result)
	require.Len(t, result.Hosts, 1)
	assert.Equal(t, "192.0.2.1", result.Hosts[0].Address)
	assert.Equal(t, 1, result.Stats.Total)
	assert.ErrorIs(t, result.Error, err)

	report, err := RunReport(t.Context(), cfg)
	require.ErrorContains(t, err, "IPv4 finished: 1 hosts. IPv6 failed: nmap scanned no targets")
	require.NotEmpty(t, report)
	parsed, err := ParseReport(report)
	require.NoError(t, err)
	assert.Equal(t, 1, parsed.Stats.Total)
	require.ErrorContains(t, parsed.Error, "IPv6 failed")
}

func TestMixedFamilyScanSharesDeadline(t *testing.T) {
	var deadline time.Time
	calls := 0
	nmapexec.SetForTest(t, func(ctx context.Context, _ string, _ ...nmap.Option) (*nmapexec.Report, []string, error) {
		calls++
		gotDeadline, ok := ctx.Deadline()
		require.True(t, ok)
		if calls == 1 {
			deadline = gotDeadline
			return oneDownHost(), nil, nil
		}
		assert.Equal(t, deadline, gotDeadline)
		<-ctx.Done()
		return nil, nil, nmap.ErrScanTimeout
	})
	cfg := fakeScanConfig(scanTypeConnect, 1)
	cfg.Targets = []string{"192.0.2.1", "2001:db8::1"}

	result, err := RunScanWithContext(t.Context(), cfg, nil)
	require.ErrorContains(t, err, "IPv6 failed: nmap scan timed out")
	assert.True(t, errors.IsCode(err, errors.CodeTimeout))
	assert.Equal(t, 2, calls)
	require.NotNil(t, result)
	assert.Equal(t, 1, result.Stats.Total)
}

func TestMixedFamilyScanStopsBeforeSecondRun(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	calls := 0
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		calls++
		stop()
		return oneDownHost(), nil, nil
	})
	cfg := fakeScanConfig(scanTypeConnect, 0)
	cfg.Targets = []string{"192.0.2.1", "2001:db8::1"}

	result, err := RunScanWithContext(ctx, cfg, nil)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, calls)
	assert.Nil(t, result)
}

func TestMixedFamilyFullyExcludedRange(t *testing.T) {
	installFakeNmap(t, `
case " $* " in
  *" -6 "*) exit 1;;
  *) `+fakeReport(1)+`;;
esac
`)
	cfg := fakeScanConfig(scanTypeConnect, 0)
	cfg.Targets = []string{"192.0.2.1", "2001:db8::/127"}
	cfg.Exclusions = []string{"2001:db8::/128", "2001:db8::1/128"}
	result, err := RunScanWithContext(t.Context(), cfg, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Stats.Total)
}

func TestIsTargetAddressAcceptsAlternateIPv6Spelling(t *testing.T) {
	host := &nmap.Host{Addresses: []nmap.Address{{Addr: "2001:db8::1"}}}
	assert.True(t, isTargetAddress(host, "2001:db8:0:0:0:0:0:1"))
	assert.False(t, isTargetAddress(host, "2001:db8::2"))
}

func TestExcludeDropsCoveredOctetRange(t *testing.T) {
	cfg := &ScanConfig{Targets: []string{"192.0.2.1-2", "2001:db8::1"},
		Exclusions: []string{"192.0.2.1", "192.0.2.2"}}
	assert.Equal(t, 1, cfg.Exclude(nil))
	assert.Equal(t, []string{"2001:db8::1"}, cfg.Targets)
}
