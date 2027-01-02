package scanning

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// hookWaitTimeout bounds how long a test waits for the post-scan hook.
const hookWaitTimeout = 2 * time.Second

// recordPostScanHook registers a post-scan hook that sends the host IDs of
// each call that match on the returned channel, and clears it when the test
// ends. Other tests in this package leave enrichment goroutines behind that
// call the hook for their own hosts, so calls that do not match are dropped.
func recordPostScanHook(t *testing.T, match func(hostIDs []uuid.UUID) bool) <-chan []uuid.UUID {
	t.Helper()
	calls := make(chan []uuid.UUID, 1)
	SetPostScanHook(func(_ *db.DB, hostIDs []uuid.UUID, _ *uuid.UUID) {
		if match(hostIDs) {
			calls <- hostIDs
		}
	})
	t.Cleanup(func() { SetPostScanHook(nil) })
	return calls
}

// TestEnrichThenReEvaluate_WaitsForAllEnrichment checks that the hosts are
// re-evaluated only once every enrichment task has finished (#1292).
func TestEnrichThenReEvaluate_WaitsForAllEnrichment(t *testing.T) {
	hostIDs := []uuid.UUID{uuid.New(), uuid.New()}
	calls := recordPostScanHook(t, func(got []uuid.UUID) bool { return len(got) > 0 && got[0] == hostIDs[0] })

	release := make(chan struct{})
	var mu sync.Mutex
	finished := 0
	task := func() {
		<-release
		mu.Lock()
		finished++
		mu.Unlock()
	}
	quick := func() {
		mu.Lock()
		finished++
		mu.Unlock()
	}

	done := make(chan struct{})
	go func() {
		enrichThenReEvaluate(nil, hostIDs, nil, func() []uuid.UUID { return nil }, quick, task, task)
		close(done)
	}()

	select {
	case <-calls:
		t.Fatal("hook ran before enrichment finished")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	select {
	case got := <-calls:
		assert.Equal(t, hostIDs, got)
	case <-time.After(hookWaitTimeout):
		t.Fatal("hook not called after enrichment finished")
	}
	<-done

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 3, finished)
}

// TestEnrichThenReEvaluate_NoHostsNoHook checks that a scan that stored no
// hosts runs its enrichment but calls no hook.
func TestEnrichThenReEvaluate_NoHostsNoHook(t *testing.T) {
	calls := recordPostScanHook(t, func(got []uuid.UUID) bool { return len(got) == 0 })
	ran := false

	enrichThenReEvaluate(nil, nil, nil, func() []uuid.UUID { ran = true; return nil })

	assert.True(t, ran)
	select {
	case got := <-calls:
		require.Failf(t, "unexpected hook call", "host IDs: %v", got)
	default:
	}
}

// TestEnrichThenReEvaluate_NoHookRegistered checks that enrichment completes
// without a registered hook.
func TestEnrichThenReEvaluate_NoHookRegistered(t *testing.T) {
	SetPostScanHook(nil)
	ran := false

	enrichThenReEvaluate(nil, []uuid.UUID{uuid.New()}, nil, func() []uuid.UUID { ran = true; return nil })

	assert.True(t, ran)
}
