package discovery

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestHostSilentNeedsCompletedPrivilegedDiscovery(t *testing.T) {
	const address = "192.0.2.1"
	for _, tc := range []struct {
		name                   string
		up, down, total        int
		privileged, wantSilent bool
		hostTimedOut           bool
		runErr                 error
		warnings               []string
	}{
		{name: "reply", up: 1, total: 1, privileged: true},
		{name: "silent", down: 1, total: 1, privileged: true, wantSilent: true},
		{name: "no privileges", down: 1, total: 1},
		{name: "could not send", down: 1, total: 1, privileged: true, warnings: []string{"sendto failed"}},
		{name: "missing nmap", privileged: true, runErr: assert.AnError},
		{name: "timeout", privileged: true, runErr: nmap.ErrScanTimeout},
		{name: "host timeout", down: 1, total: 1, privileged: true, hostTimedOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := &Engine{rawSockets: rawSockets(tc.privileged), route: func(context.Context, string) error {
				return nil
			}}
			calls := 0
			run := func(ctx context.Context, _ string, _ ...nmap.Option) (*nmapexec.Report, []string, error) {
				calls++
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				assert.LessOrEqual(t, time.Until(deadline), presenceTimeout)
				result := &nmapexec.Report{}
				result.Stats.Finished.Exit = nmapExitSuccess
				result.Stats.Hosts.Up, result.Stats.Hosts.Down, result.Stats.Hosts.Total = tc.up, tc.down, tc.total
				if tc.hostTimedOut {
					result.Hosts = []nmap.Host{{TimedOut: true}}
				}
				return result, tc.warnings, tc.runErr
			}
			nmapexec.SetForTest(t, run)
			silent, err := engine.HostSilent(t.Context(), net.ParseIP(address))
			assert.ErrorIs(t, err, tc.runErr)
			assert.Equal(t, tc.wantSilent, silent)
			assert.Equal(t, 1, calls)
		})
	}
}

func TestHostSilentDoesNotProbeExcludedAddress(t *testing.T) {
	engine := &Engine{exclusions: staticExclusions("192.0.2.0/24")}
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		t.Fatal("discovery probed an excluded address")
		return nil, nil, nil
	})
	silent, err := engine.HostSilent(t.Context(), net.ParseIP("192.0.2.1"))
	require.NoError(t, err)
	assert.False(t, silent)
}
