package discovery

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nmapArgs applies options to a bare scanner and returns the resulting
// command-line arguments, so tests do not need nmap installed.
func nmapArgs(options []nmap.Option) []string {
	s := &nmap.Scanner{}
	for _, opt := range options {
		opt(s)
	}
	return s.Args()
}

// hostTimeoutArg returns the host timeout argument, or an empty string if absent.
func hostTimeoutArg(args []string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--host-timeout" {
			return args[i+1]
		}
	}
	return ""
}

// timingArgs returns every -T<n> argument in args.
func timingArgs(args []string) []string {
	out := make([]string, 0, 1)
	for _, a := range args {
		if len(a) == 3 && a[:2] == "-T" {
			out = append(out, a)
		}
	}
	return out
}

func makeTargets(n int) []string {
	targets := make([]string, n)
	for i := range targets {
		targets[i] = fmt.Sprintf("10.0.%d.%d", i/256, i%256)
	}
	return targets
}

func TestBuildNmapLibraryOptions_TimingIndependentOfNetworkSize(t *testing.T) {
	engine := &Engine{}

	methods := []struct {
		method string
		timing string
	}{
		{methodPing, "-T4"},
		{methodICMP, "-T4"},
		{methodARP, "-T4"},
		{methodTCP, "-T3"},
	}
	// 1 target, a /24 and a /23 — the /23 is the case that produced -T2.
	targetCounts := []int{1, 254, 510}

	for _, m := range methods {
		for _, n := range targetCounts {
			t.Run(fmt.Sprintf("%s/%d targets", m.method, n), func(t *testing.T) {
				targets := makeTargets(n)
				timeout := engine.calculateDynamicTimeout(n, defaultTimeoutSeconds*time.Second)

				args := nmapArgs(engine.buildNmapLibraryOptions(targets, &Config{Method: m.method}, timeout, false))

				assert.Equal(t, []string{m.timing}, timingArgs(args))
				assert.Equal(t, "15s", hostTimeoutArg(args),
					"host timeout must not shrink with target count")
			})
		}
	}
}

func TestBuildNmapLibraryOptions_NeverPolite(t *testing.T) {
	engine := &Engine{}
	args := nmapArgs(engine.buildNmapLibraryOptions(makeTargets(510), &Config{Method: methodPing}, maxTimeout, false))

	assert.NotContains(t, args, "-T2")
	assert.NotContains(t, args, "-T1")
	assert.NotContains(t, args, "-T0")
}

func TestDiscoveryIgnoresStoredOSDetection(t *testing.T) {
	calls := argRecordingNmap(t)
	engine := &Engine{rawSockets: rawSockets(true)}
	var stored Config
	require.NoError(t, json.Unmarshal([]byte(`{"network":"2001:db8::1/128","method":"tcp","detect_os":true}`), &stored))
	_, err := engine.SweepReport(t.Context(), &stored, nil)
	require.NoError(t, err)
	args := readArgs(t, calls)
	assert.Contains(t, args, "-6")
	assert.NotContains(t, args, "-O")
}

func TestDiscoveryHostTimeout(t *testing.T) {
	tests := []struct {
		name string
		scan time.Duration
		want time.Duration
	}{
		{"default", maxTimeout, hostTimeout},
		{"capped by short scan timeout", 5 * time.Second, 5 * time.Second},
		{"zero scan timeout keeps default", 0, hostTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, discoveryHostTimeout(tt.scan))
		})
	}
}

// #1282: tcp_connect, the discovery API's old name for tcp, still sends the
// TCP SYN ping and is recorded as tcp.
func TestWithCanonicalMethod(t *testing.T) {
	in := &Config{Method: "tcp_connect"}
	out, err := withCanonicalMethod(in)
	require.NoError(t, err)

	assert.Equal(t, methodTCP, out.Method)
	assert.Equal(t, "tcp_connect", in.Method, "the caller's config is not modified")

	args := nmapArgs((&Engine{}).buildNmapLibraryOptions(makeTargets(1), out, maxTimeout, false))
	assert.Contains(t, strings.Join(args, " "), "-PS")

	out, err = withCanonicalMethod(&Config{})
	require.NoError(t, err)
	assert.Equal(t, methodTCP, out.Method)

	_, err = (&Engine{}).Discover(t.Context(), &Config{Network: "192.0.2.0/24", Method: "bogus"})
	require.ErrorContains(t, err, "invalid discovery method")
}

func TestBuildNmapLibraryOptions_ShortHostTimeout(t *testing.T) {
	options := (&Engine{}).buildNmapLibraryOptions(
		[]string{"192.0.2.1"}, &Config{Method: methodPing}, time.Microsecond, false)
	assert.Equal(t, "1ms", hostTimeoutArg(nmapArgs(options)))
}
