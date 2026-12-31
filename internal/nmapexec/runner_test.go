package nmapexec

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetForTest_SwapsAndRestoresRunner(t *testing.T) {
	before := current.Load()
	want := &Report{Run: nmap.Run{Hosts: []nmap.Host{{Addresses: []nmap.Address{{Addr: "10.0.0.1"}}}}}}
	var gotBinary string
	var gotArgs []string

	t.Run("swapped", func(t *testing.T) {
		SetForTest(t, func(ctx context.Context, binary string, options ...nmap.Option) (*Report, []string, error) {
			gotBinary = binary
			scanner, err := nmap.NewScanner(append(options, nmap.WithBinaryPath("/bin/sh"))...)
			require.NoError(t, err)
			gotArgs = scanner.Args()
			return want, []string{"warning"}, nil
		})

		result, warnings, err := RunBinary(context.Background(), "/opt/nmap", nmap.WithTargets("10.0.0.1"))

		require.NoError(t, err)
		assert.Same(t, want, result)
		assert.Equal(t, []string{"warning"}, warnings)
		assert.Equal(t, "/opt/nmap", gotBinary)
		assert.Equal(t, []string{"10.0.0.1"}, gotArgs)
	})

	assert.Same(t, before, current.Load(), "the previous runner must be back after the test")
}

// fatalTB records Fatal and stops the caller with a panic instead of
// failing the real test.
type fatalTB struct {
	testing.TB
	fatal string
}

type stopped struct{}

func (f *fatalTB) Fatal(args ...any) {
	f.fatal = fmt.Sprint(args...)
	panic(stopped{})
}

func TestSetForTest_RejectsNilRunner(t *testing.T) {
	before := current.Load()
	tb := &fatalTB{TB: t}

	assert.PanicsWithValue(t, stopped{}, func() { SetForTest(tb, nil) })

	assert.Contains(t, tb.fatal, "non-nil Runner")
	assert.Same(t, before, current.Load(), "a nil Runner must not be installed")
}

func TestSetForTest_RefusesParallelTests(t *testing.T) {
	before := current.Load()
	t.Run("parallel", func(t *testing.T) {
		t.Parallel()
		assert.Panics(t, func() {
			SetForTest(t, func(context.Context, string, ...nmap.Option) (*Report, []string, error) {
				return nil, nil, nil
			})
		})
		assert.Same(t, before, current.Load(), "the runner must not change in a parallel test")
	})
}

func TestBinaryRunner_ExecutesGivenBinaryWhateverIsAsked(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-nmap")
	script := "#!/bin/sh\ncat <<'EOF'\n" + minimalXML + "EOF\n"
	require.NoError(t, os.WriteFile(binary, []byte(script), 0o755))
	SetForTest(t, BinaryRunner(binary))

	viaPath, _, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))
	require.NoError(t, err)
	require.Len(t, viaPath.Hosts, 1)

	viaBinary, _, err := RunBinary(context.Background(), "/nonexistent/nmap", nmap.WithTargets("127.0.0.1"))
	require.NoError(t, err)
	require.Len(t, viaBinary.Hosts, 1)
}

func TestRun_RefusesNmapInTestsByDefault(t *testing.T) {
	pidFile := installFakeNmap(t, `echo $$ > "$`+pidFileEnv+`"
cat <<'EOF'
`+minimalXML+`EOF
`)
	t.Setenv(RealNmapEnv, "")

	result, warnings, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))

	assert.ErrorIs(t, err, ErrDisabledInTests)
	assert.Nil(t, result)
	assert.Nil(t, warnings)
	_, statErr := os.Stat(pidFile)
	assert.True(t, os.IsNotExist(statErr), "nmap was executed without the opt-in")
}

func TestRunBinary_RefusesNmapInTestsByDefault(t *testing.T) {
	t.Setenv(RealNmapEnv, "0")

	_, _, err := RunBinary(context.Background(), "/nonexistent/nmap", nmap.WithTargets("127.0.0.1"))

	assert.ErrorIs(t, err, ErrDisabledInTests)
}

func TestExecDisabled(t *testing.T) {
	for _, tc := range []struct {
		value    string
		disabled bool
	}{
		{"", true},
		{"0", true},
		{"true", true},
		{"1", false},
	} {
		t.Run("env="+tc.value, func(t *testing.T) {
			t.Setenv(RealNmapEnv, tc.value)
			assert.Equal(t, tc.disabled, execDisabled())
		})
	}
}

func TestRun_OptInExecutesNmap(t *testing.T) {
	pidFile := installFakeNmap(t, `echo $$ > "$`+pidFileEnv+`"
cat <<'EOF'
`+minimalXML+`EOF
`)

	result, _, err := Run(context.Background(), nmap.WithTargets("127.0.0.1"))

	require.NoError(t, err)
	require.Len(t, result.Hosts, 1)
	_, statErr := os.Stat(pidFile)
	assert.NoError(t, statErr, "nmap was not executed with the opt-in")
}
