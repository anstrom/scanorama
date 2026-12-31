package scanning

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestLargeExclusionFileIsPrivateAndRemoved(t *testing.T) {
	cfg := fakeScanConfig(scanTypeConnect, 0)
	cfg.Targets = []string{"2001:db8:ffff::1"}
	const subnets = 64
	for subnet := range subnets {
		for address := range 256 {
			cfg.Exclusions = append(cfg.Exclusions, fmt.Sprintf("2001:db8:%x::%x/128", subnet, address))
		}
	}
	var path string
	nmapexec.SetForTest(t, func(
		ctx context.Context, _ string, opts ...nmap.Option,
	) (*nmapexec.Report, []string, error) {
		scanner, err := nmap.NewScanner(append(opts, nmap.WithBinaryPath("/bin/true"))...)
		require.NoError(t, err)
		args := scanner.Args()
		assert.NotContains(t, args, "--exclude")
		at := slices.Index(args, "--excludefile")
		require.NotEqual(t, -1, at)
		path = args[at+1]
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, cfg.Exclusions, strings.Fields(string(data)))
		return nil, nil, nmap.ErrScanInterrupt
	})
	_, err := RunScanWithContext(t.Context(), cfg, nil)
	require.ErrorIs(t, err, nmap.ErrScanInterrupt)
	assert.NoFileExists(t, path)
}
