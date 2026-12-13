package daemon

import (
	"bytes"
	"log"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

// lockedBuffer is a goroutine-safe log sink.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A SIGHUP before Start has finished initializing must not reload: it would
// race initAPIServer (and could build a server without a database).
func TestSIGHUP_DuringStartup_IsIgnored(t *testing.T) {
	var logs lockedBuffer
	d := newTestDaemon(t)
	d.logger = log.New(&logs, "", 0)
	d.config = config.Default()
	d.setupSignalHandlers()
	t.Cleanup(d.cleanup)

	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGHUP))

	assert.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "during startup - configuration reload skipped")
	}, startStopWait, 10*time.Millisecond)
	assert.NotContains(t, logs.String(), "Starting configuration reload")
}
