package discovery

import (
	"context"
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// recordingObserver records what the engine reports.
type recordingObserver struct {
	mu       sync.Mutex
	started  []db.DiscoveryJob
	finished chan finishedCall
}

type finishedCall struct {
	job db.DiscoveryJob
	err error
}

func newRecordingObserver() *recordingObserver {
	return &recordingObserver{finished: make(chan finishedCall, 1)}
}

func (o *recordingObserver) DiscoveryStarted(job *db.DiscoveryJob) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.started = append(o.started, *job)
}

func (o *recordingObserver) DiscoveryFinished(job *db.DiscoveryJob, err error) {
	o.finished <- finishedCall{job: *job, err: err}
}

func (o *recordingObserver) waitFinished(t *testing.T) finishedCall {
	t.Helper()
	select {
	case c := <-o.finished:
		return c
	case <-time.After(10 * time.Second):
		t.Fatal("DiscoveryFinished was not called")
		return finishedCall{}
	}
}

// discoverWithFakeNmap runs Discover against a fake nmap that runs body and
// returns what the observer saw.
func discoverWithFakeNmap(t *testing.T, body string, replies ...string) (
	*recordingObserver, *db.DiscoveryJob, finishedCall,
) {
	t.Helper()
	database, mock := newMockDB(t)
	mock.MatchExpectationsInOrder(false)
	mock.ExpectExec(discoverJobInsert).WillReturnResult(sqlmock.NewResult(1, 1)) // created
	expectRunStart(mock)
	for _, ip := range replies {
		expectKnownHostSeen(mock, ip)
	}
	mock.ExpectExec(discoverJobInsert).WillReturnResult(sqlmock.NewResult(1, 1)) // finalized

	engine := NewEngine(database)
	engine.exclusions = staticExclusions() // no exclusions; keeps the lookup off the mock DB
	writeFakeNmap(t, body)
	obs := newRecordingObserver()
	engine.SetJobObserver(obs)

	job, err := engine.Discover(context.Background(), &Config{Network: "192.0.2.0/30", Method: methodPing})
	require.NoError(t, err)
	call := obs.waitFinished(t)
	assert.False(t, engine.Runs().Running(job.ID), "completed and failed runs must both unregister")
	assert.NoError(t, mock.ExpectationsWereMet(), "the final state is saved before DiscoveryFinished")
	return obs, job, call
}

func TestDiscover_ReportsStartAndCompletion(t *testing.T) {
	xml := `<?xml version="1.0"?><nmaprun>` +
		`<host><status state="up"/><address addr="192.0.2.1" addrtype="ipv4"/></host></nmaprun>`
	obs, job, call := discoverWithFakeNmap(t, "printf '%s' '"+xml+"'", "192.0.2.1")

	require.Len(t, obs.started, 1)
	assert.Equal(t, job.ID, obs.started[0].ID)
	assert.Equal(t, db.DiscoveryJobStatusRunning, obs.started[0].Status)

	require.NoError(t, call.err)
	assert.Equal(t, job.ID, call.job.ID)
	assert.Equal(t, db.DiscoveryJobStatusCompleted, call.job.Status)
	assert.Equal(t, 1, call.job.HostsDiscovered)
	assert.Equal(t, 1, call.job.HostsResponsive)
	assert.False(t, call.job.Remote)
}

func TestDiscover_ReportsFailure(t *testing.T) {
	obs, job, call := discoverWithFakeNmap(t, "exit 1")

	require.Len(t, obs.started, 1)
	require.Error(t, call.err)
	assert.Equal(t, job.ID, call.job.ID)
	assert.Equal(t, db.DiscoveryJobStatusFailed, call.job.Status)
	require.NotNil(t, call.job.ErrorMessage, "a failed run records why it failed")
	assert.Equal(t, call.err.Error(), *call.job.ErrorMessage)
}

func TestRunDiscovery_CancelledContextReportsError(t *testing.T) {
	engine, mock := newEngine(t) // no DB calls: a cancelled run is not saved
	obs := newRecordingObserver()
	engine.SetJobObserver(obs)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	job := &db.DiscoveryJob{Network: db.NetworkAddr{IPNet: mustParseCIDR("192.0.2.0/30")}, Status: "running"}
	engine.runDiscovery(engine.runs.start(ctx, job.ID), job, &Config{Method: methodPing})

	call := obs.waitFinished(t)
	assert.ErrorIs(t, call.err, context.Canceled)
	assert.Equal(t, db.DiscoveryJobStatusFailed, call.job.Status)
	assert.NoError(t, mock.ExpectationsWereMet())
}
