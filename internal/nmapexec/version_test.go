package nmapexec

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// debianVersionOutput is `nmap --version` from Ubuntu 24.04's package.
const debianVersionOutput = `Nmap version 7.94SVN ( https://nmap.org )
Platform: x86_64-pc-linux-gnu
Compiled with: liblua-5.4.6 openssl-3.0.13 libssh2-1.11.0 libz-1.3 libpcre2-10.42 libpcap-1.10.4 nmap-libdnet-1.12 ipv6
Compiled without:
Available nsock engines: epoll poll select
`

// macVersionOutput is `nmap --version` from a Homebrew build.
const macVersionOutput = `Nmap version 7.993 ( https://nmap.org )
Platform: arm-apple-darwin25.6.0
Compiled with: liblua-5.4.7 openssl-3.6.0 libssh2-1.11.1 libz-1.2.12 nmap-libpcap-1.10.5 ipv6
Compiled without:
Available nsock engines: kqueue poll select
`

func TestParseVersionOutput(t *testing.T) {
	tests := []struct {
		name     string
		out      string
		want     Info
		wantFail bool
	}{
		{
			name: "debian snapshot",
			out:  debianVersionOutput,
			want: Info{
				Version:  "7.94SVN",
				Platform: "x86_64-pc-linux-gnu",
				CompiledWith: "liblua-5.4.6 openssl-3.0.13 libssh2-1.11.0 libz-1.3 libpcre2-10.42 " +
					"libpcap-1.10.4 nmap-libdnet-1.12 ipv6",
			},
		},
		{
			name: "homebrew release",
			out:  macVersionOutput,
			want: Info{
				Version:      "7.993",
				Platform:     "arm-apple-darwin25.6.0",
				CompiledWith: "liblua-5.4.7 openssl-3.6.0 libssh2-1.11.1 libz-1.2.12 nmap-libpcap-1.10.5 ipv6",
			},
		},
		{
			name: "version line only",
			out:  "Nmap version 7.95 ( https://nmap.org )\n",
			want: Info{Version: "7.95"},
		},
		{name: "no version line", out: "command not found\n", wantFail: true},
		{name: "empty", out: "", wantFail: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseVersionOutput([]byte(tt.out))
			if tt.wantFail {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in   string
		want Version
		ok   bool
	}{
		{"7.94SVN", Version{Major: 7, Fraction: "94", Suffix: "SVN"}, true},
		{"7.993", Version{Major: 7, Fraction: "993"}, true},
		{" 7.95 ", Version{Major: 7, Fraction: "95"}, true},
		{"7.95BETA1", Version{Major: 7, Fraction: "95", Suffix: "BETA1"}, true},
		{"custom-build", Version{}, false},
		{"7", Version{}, false},
		{"7.", Version{}, false},
		{"", Version{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, ok := ParseVersion(tt.in)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestVersionLess_ReleaseOrder(t *testing.T) {
	// nmap releases, oldest first. 7.991 follows 7.99: the digits after the
	// dot are a decimal fraction, not an integer.
	releases := []string{"6.47", "7.80", "7.90", "7.94", "7.95", "7.98", "7.99", "7.991", "7.992", "7.993"}
	for i := range releases {
		for j := range releases {
			a, ok := ParseVersion(releases[i])
			require.True(t, ok)
			b, ok := ParseVersion(releases[j])
			require.True(t, ok)
			assert.Equal(t, i < j, a.Less(b), "%s < %s", releases[i], releases[j])
		}
	}
}

func TestOutdated(t *testing.T) {
	tests := []struct {
		version, minimum string
		want             bool
	}{
		{"7.94SVN", "7.95", true},
		{"7.94", "7.95", true},
		{"7.95", "7.95", false},
		{"7.95SVN", "7.95", false},
		{"7.993", "7.95", false},
		{"7.99", "7.991", true},
		{"8.00", "7.95", false},
		{"custom-build", "7.95", false},
		{"7.94", "not-a-version", false},
	}
	for _, tt := range tests {
		t.Run(tt.version+"_vs_"+tt.minimum, func(t *testing.T) {
			assert.Equal(t, tt.want, Outdated(tt.version, tt.minimum))
		})
	}
}

// resetDetectCache empties Detect's cache now and after the test.
func resetDetectCache(t *testing.T) {
	t.Helper()
	reset := func() {
		detectCache.mu.Lock()
		detectCache.at, detectCache.info, detectCache.err = time.Time{}, Info{}, nil
		detectCache.mu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

func TestDetect_DisabledInTests(t *testing.T) {
	resetDetectCache(t)
	t.Setenv(RealNmapEnv, "")
	_, err := Detect(context.Background())
	require.ErrorIs(t, err, ErrDisabledInTests)
}

func TestDetect_FakeNmap(t *testing.T) {
	resetDetectCache(t)
	installFakeNmap(t, "cat <<'EOF'\n"+debianVersionOutput+"EOF\n")

	info, err := Detect(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "7.94SVN", info.Version)
	assert.Equal(t, "x86_64-pc-linux-gnu", info.Platform)
	assert.Equal(t, binaryName, filepath.Base(info.Path))
}

func TestDetect_CachesResult(t *testing.T) {
	resetDetectCache(t)
	installFakeNmap(t, "echo 'Nmap version 7.94SVN ( https://nmap.org )'\n")
	first, err := Detect(context.Background())
	require.NoError(t, err)

	// Replace the fake with a newer version: the cached answer still holds.
	script := "#!/bin/sh\necho 'Nmap version 7.993 ( https://nmap.org )'\n"
	require.NoError(t, os.WriteFile(first.Path, []byte(script), 0o755))
	second, err := Detect(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "7.94SVN", second.Version)
}

func TestDetect_NotFound(t *testing.T) {
	resetDetectCache(t)
	t.Setenv(RealNmapEnv, "1")
	t.Setenv("PATH", t.TempDir())
	_, err := Detect(context.Background())
	require.ErrorIs(t, err, ErrNmapNotFound)
}

func TestDetect_FailingBinary(t *testing.T) {
	resetDetectCache(t)
	installFakeNmap(t, "echo 'broken' >&2\nexit 2\n")
	info, err := Detect(context.Background())
	require.Error(t, err)
	assert.NotEmpty(t, info.Path, "the path of the binary that failed is still reported")
}

func TestDetect_CanceledRunIsNotCached(t *testing.T) {
	resetDetectCache(t)
	installFakeNmap(t, "echo 'Nmap version 7.95 ( https://nmap.org )'\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Detect(ctx)
	require.Error(t, err)

	info, err := Detect(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "7.95", info.Version)
}
