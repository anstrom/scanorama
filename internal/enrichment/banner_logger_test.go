package enrichment

import (
	"bytes"
	"context"
	"io"
	"log"
	"log/slog"
	"net"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zmap/zgrab2"
)

// captureGlobalLog points Go's global logger at a buffer for the test.
func captureGlobalLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	orig := log.Writer()
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(orig) })
	return buf
}

// zgrab2's scanner Init discards the output of the global logger. Building a
// scanner must put the previous writer back.
func TestNewZGrabHTTPScanner_KeepsGlobalLogger(t *testing.T) {
	for _, useHTTPS := range []bool{false, true} {
		buf := captureGlobalLog(t)

		require.NotNil(t, newZGrabHTTPScanner(useHTTPS))

		assert.Same(t, buf, log.Writer())
		log.Print("standard logger")
		slog.Default().Warn("default slog logger")
		assert.Contains(t, buf.String(), "standard logger")
		assert.Contains(t, buf.String(), "default slog logger")
	}
}

// Building the scanners during package initialization must not leave the
// logger discarded for the rest of the process.
func TestZGrabHTTPScanners_GlobalLoggerNotDiscardedAtInit(t *testing.T) {
	assert.NotEqual(t, io.Discard, log.Writer())
}

// Banner grabs run concurrently and share the scanners. The dialer is pinned to
// another IP, so each scan runs up to the refused dial without network access.
// That lets this run under the race detector, unlike the tests that connect
// (see banner_zgrab2_test.go).
func TestZGrabHTTPScanner_ConcurrentScansShareScanner(t *testing.T) {
	buf := captureGlobalLog(t)
	target := net.ParseIP("192.0.2.1")
	pinned := net.ParseIP("192.0.2.2")

	var wg sync.WaitGroup
	for i := range 2 * bannerConcurrency {
		wg.Go(func() {
			scanner, dialGroup, err := zgrabHTTPScanner(t.Context(), pinned, i%2 == 0, nil)
			if !assert.NoError(t, err) {
				return
			}
			_, _, err = scanner.Scan(context.Background(), dialGroup, &zgrab2.ScanTarget{IP: target, Port: 80})
			assert.ErrorContains(t, err, errZGrabOffTargetDial.Error())
		})
	}
	wg.Wait()

	assert.Same(t, buf, log.Writer())
}
