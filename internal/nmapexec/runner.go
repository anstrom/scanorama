package nmapexec

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"

	"github.com/Ullaakut/nmap/v3"
)

// RealNmapEnv is the environment variable with which tests opt in to
// running the real nmap. Set it to "1" only where a test needs nmap itself:
// a real nmap scans the network.
const RealNmapEnv = "SCANORAMA_TEST_REAL_NMAP"

// ErrDisabledInTests is returned by Run and RunBinary in a test binary
// that has neither set a Runner with SetForTest nor set RealNmapEnv to "1".
var ErrDisabledInTests = errors.New(
	"nmapexec: nmap does not run in tests; use SetForTest, or set " + RealNmapEnv + "=1")

// Runner runs nmap with the given options, as RunBinary does.
type Runner func(ctx context.Context, binary string, options ...nmap.Option) (*nmap.Run, []string, error)

// current is the Runner RunBinary calls. Discovery and scan goroutines can
// outlive the test that started them, so it is read and swapped atomically.
var current atomic.Pointer[Runner]

func init() {
	r := Runner(defaultRunner)
	current.Store(&r)
}

// defaultRunner executes nmap, unless this is a test binary that has not
// opted in to running it.
func defaultRunner(ctx context.Context, binary string, options ...nmap.Option) (*nmap.Run, []string, error) {
	if execDisabled() {
		return nil, nil, ErrDisabledInTests
	}
	return execNmap(ctx, binary, options...)
}

// execDisabled reports whether nmap must not be executed: in a test binary
// unless RealNmapEnv is "1".
func execDisabled() bool {
	return testing.Testing() && os.Getenv(RealNmapEnv) != "1"
}

// SetForTest makes Run and RunBinary call r until t and its cleanups finish;
// then the previous Runner is restored. The Runner is process-wide, so, like
// t.Setenv, SetForTest cannot be used in parallel tests.
func SetForTest(t testing.TB, r Runner) {
	t.Helper()
	if !testing.Testing() {
		panic("nmapexec: SetForTest called outside a test binary")
	}
	if r == nil {
		t.Fatal("nmapexec: SetForTest needs a non-nil Runner")
	}
	// Panics in a parallel test or one with parallel ancestors.
	t.Setenv(RealNmapEnv, os.Getenv(RealNmapEnv))
	prev := current.Swap(&r)
	t.Cleanup(func() { current.Store(prev) })
}

// BinaryRunner returns a Runner that executes binary in place of nmap,
// whichever binary the caller asked for. Tests use it with SetForTest to run
// a fake nmap script: unlike setting RealNmapEnv, it cannot let a goroutine
// left over from another test start the real nmap.
func BinaryRunner(binary string) Runner {
	return func(ctx context.Context, _ string, options ...nmap.Option) (*nmap.Run, []string, error) {
		return execNmap(ctx, binary, options...)
	}
}
