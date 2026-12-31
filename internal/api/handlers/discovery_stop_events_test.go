package handlers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// discoveryRow is one discovery job's row, changed under the conditions the
// repository applies.
type discoveryRow struct {
	mu  sync.Mutex
	job db.DiscoveryJob
}

func (r *discoveryRow) store(t *testing.T) *mocks.MockDiscoveryStore {
	t.Helper()
	store := mocks.NewMockDiscoveryStore(gomock.NewController(t))
	store.EXPECT().GetDiscoveryJob(gomock.Any(), r.job.ID).AnyTimes().DoAndReturn(
		func(context.Context, uuid.UUID) (*db.DiscoveryJob, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			job := r.job
			return &job, nil
		})
	store.EXPECT().StartDiscoveryJob(gomock.Any(), r.job.ID).DoAndReturn(
		func(context.Context, uuid.UUID) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.job.Status = db.DiscoveryJobStatusRunning
			return nil
		})
	store.EXPECT().StopDiscoveryJob(gomock.Any(), r.job.ID, gomock.Any()).AnyTimes().DoAndReturn(
		func(_ context.Context, id uuid.UUID, reason string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.job.Status != db.DiscoveryJobStatusRunning {
				return apierrors.ErrNotFoundWithID("discovery job", id.String())
			}
			r.job.Status, r.job.ErrorMessage = db.DiscoveryJobStatusFailed, &reason
			return nil
		})
	store.EXPECT().UpdateDiscoveryJob(gomock.Any(), r.job.ID, gomock.Any()).AnyTimes().DoAndReturn(
		func(_ context.Context, _ uuid.UUID, in db.UpdateDiscoveryJobInput) (*db.DiscoveryJob, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.job.Status = *in.Status
			job := r.job
			return &job, nil
		})
	store.EXPECT().GetDiscoveryDiff(gomock.Any(), r.job.ID).AnyTimes().Return(discoveryDiff(0, 0, 0), nil)
	return store
}

// blockingJob holds the queue's only worker until release is closed.
type blockingJob struct{ release chan struct{} }

func (*blockingJob) ID() string     { return "blocker" }
func (*blockingJob) Type() string   { return "other" }
func (*blockingJob) Target() string { return "" }
func (j *blockingJob) Execute(context.Context) error {
	<-j.release
	return nil
}

// A discovery a user stops is announced as its row says, failed and stopped by
// user, never as completed, and the queue counts it as stopped, not failed
// (#2010).
func TestDiscoveryStop_EventsAgreeWithRow(t *testing.T) {
	const (
		stopNever = iota
		stopDuringRun
		stopBeforeRun
	)
	tests := []struct {
		name        string
		stop        int
		nmapErr     error
		wantUpdates []string
		wantStatus  string
		wantError   string
		wantStats   scanning.QueueStats
		wantRuns    int
	}{
		{
			name: "stopped during the run", stop: stopDuringRun,
			wantUpdates: []string{"running", "failed"}, wantStatus: "failed", wantError: "stopped by user",
			wantStats: scanning.QueueStats{TotalStopped: 1}, wantRuns: 1,
		},
		{
			name: "stopped before the run", stop: stopBeforeRun,
			wantUpdates: []string{"failed"}, wantStatus: "failed", wantError: "stopped by user",
			wantStats: scanning.QueueStats{TotalStopped: 1, TotalCompleted: 1},
		},
		{
			name:        "successful run",
			wantUpdates: []string{"running", "completed"}, wantStatus: "completed",
			wantStats: scanning.QueueStats{TotalCompleted: 1}, wantRuns: 1,
		},
		{
			name: "failed run", nmapErr: errors.New("nmap broke"),
			wantUpdates: []string{"running", "failed"}, wantStatus: "failed", wantError: "nmap scan failed: nmap broke",
			wantStats: scanning.QueueStats{TotalFailed: 1}, wantRuns: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			started := make(chan struct{})
			runs := 0
			nmapexec.SetForTest(t, func(
				ctx context.Context, _ string, _ ...nmap.Option,
			) (*nmapexec.Report, []string, error) {
				runs++
				close(started)
				if tt.stop == stopDuringRun {
					<-ctx.Done()
					return nil, nil, nmap.ErrScanInterrupt
				}
				if tt.nmapErr != nil {
					return nil, nil, tt.nmapErr
				}
				return &nmapexec.Report{
					Run: nmap.Run{Stats: nmap.Stats{Hosts: nmap.HostStats{Down: 1, Total: 1}}},
				}, nil, nil
			})

			_, network, err := net.ParseCIDR("192.0.2.0/30")
			require.NoError(t, err)
			row := &discoveryRow{job: db.DiscoveryJob{
				ID: uuid.New(), Network: db.NetworkAddr{IPNet: *network},
				Method: db.DiscoveryMethodPing, Status: db.DiscoveryJobStatusPending, CreatedAt: time.Now(),
			}}

			queue := scanning.NewScanQueue(1, 5)
			b := &recordingBroadcaster{}
			hooks := &recordingWebhooks{}
			queue.SetObserver(newSyncPublisher(b).WithWebhooks(hooks))
			queue.Start(context.Background())
			t.Cleanup(queue.Stop)

			h := NewDiscoveryHandler(row.store(t), createTestLogger(), nil).
				WithEngine(discovery.NewEngine(nil)).WithScanQueue(queue)
			router := mux.NewRouter()
			router.HandleFunc("/discovery/{id}/start", h.StartDiscovery).Methods("POST")
			router.HandleFunc("/discovery/{id}/stop", h.StopDiscovery).Methods("POST")
			post := func(action string) {
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest("POST", "/discovery/"+row.job.ID.String()+"/"+action, nil))
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			}

			blocker := &blockingJob{release: make(chan struct{})}
			if tt.stop == stopBeforeRun {
				require.NoError(t, queue.Submit(blocker))
			}
			post("start")
			switch tt.stop {
			case stopDuringRun:
				<-started
				post("stop")
			case stopBeforeRun:
				post("stop")
				close(blocker.release)
			}

			want := tt.wantStats.TotalCompleted + tt.wantStats.TotalFailed + tt.wantStats.TotalStopped
			require.Eventually(t, func() bool {
				s := queue.Stats()
				return s.TotalCompleted+s.TotalFailed+s.TotalStopped == want
			}, 5*time.Second, time.Millisecond)

			stats := queue.Stats()
			assert.Equal(t, tt.wantStats.TotalCompleted, stats.TotalCompleted, "completed")
			assert.Equal(t, tt.wantStats.TotalFailed, stats.TotalFailed, "failed")
			assert.Equal(t, tt.wantStats.TotalStopped, stats.TotalStopped, "stopped")
			assert.Equal(t, tt.wantRuns, runs, "nmap runs")

			statuses := make([]string, 0, len(b.discoveries))
			for _, u := range b.discoveries {
				statuses = append(statuses, u.Status)
			}
			require.Equal(t, tt.wantUpdates, statuses)
			last := b.discoveries[len(b.discoveries)-1]
			assert.Equal(t, tt.wantError, last.Error)

			require.Len(t, hooks.events, 1)
			assert.Equal(t, services.EventDiscoveryCompleted, hooks.events[0].Type)
			assert.Same(t, last, hooks.events[0].Payload)

			job, err := h.database.GetDiscoveryJob(context.Background(), row.job.ID)
			require.NoError(t, err)
			assert.Equal(t, tt.wantStatus, job.Status)
		})
	}
}

// The update follows the job's row for whatever ended it, and a deleted job is
// not announced at all. The row can change before a run sees its cancellation.
func TestActivityPublisher_DiscoveryFollowsRow(t *testing.T) {
	reason := db.DiscoveryStoppedByUser
	tests := []struct {
		name       string
		row        *db.DiscoveryJob
		rowErr     error
		runErr     error
		wantStatus string // empty: nothing is announced
		wantError  string
	}{
		{
			name:       "stopped row, run completed",
			row:        &db.DiscoveryJob{Status: db.DiscoveryJobStatusFailed, ErrorMessage: &reason},
			wantStatus: "failed", wantError: "stopped by user",
		},
		{
			name:       "stopped row, run failed",
			row:        &db.DiscoveryJob{Status: db.DiscoveryJobStatusFailed, ErrorMessage: &reason},
			runErr:     errDiscoveryEnded,
			wantStatus: "failed", wantError: "stopped by user",
		},
		{
			name:       "completed row, stop came too late",
			row:        &db.DiscoveryJob{Status: db.DiscoveryJobStatusCompleted, HostsDiscovered: 3},
			runErr:     errDiscoveryStoppedByUser,
			wantStatus: "completed",
		},
		{
			name:       "unreadable row after a stop",
			rowErr:     errors.New("db down"),
			runErr:     errDiscoveryStoppedByUser,
			wantStatus: "failed", wantError: "stopped by user",
		},
		{name: "deleted job", rowErr: apierrors.ErrNotFoundWithID("discovery job", "x"), runErr: errDiscoveryEnded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := mocks.NewMockDiscoveryStore(gomock.NewController(t))
			store.EXPECT().GetDiscoveryJob(gomock.Any(), activityDiscID).Return(tt.row, tt.rowErr)
			store.EXPECT().GetDiscoveryDiff(gomock.Any(), activityDiscID).AnyTimes().
				Return(discoveryDiff(0, 0, 0), nil)

			b := &recordingBroadcaster{}
			hooks := &recordingWebhooks{}
			newSyncPublisher(b).WithWebhooks(hooks).
				JobFinished(newActivityDiscoveryJob(store, 0), tt.runErr)

			if tt.wantStatus == "" {
				assert.Empty(t, b.discoveries)
				assert.Empty(t, hooks.events)
				return
			}
			require.Len(t, b.discoveries, 1)
			require.Len(t, hooks.events, 1)
			assert.Equal(t, tt.wantStatus, b.discoveries[0].Status)
			assert.Equal(t, tt.wantError, b.discoveries[0].Error)
			if tt.row != nil {
				assert.Equal(t, tt.row.HostsDiscovered, b.discoveries[0].HostsFound)
			}
		})
	}
}

// A stop that ends the row while the run is finishing, before it cancels the
// run, is not overwritten and not counted as a failure.
func TestDiscoveryJobExecute_RowEndedWhileFinishing(t *testing.T) {
	notRunning := apierrors.ErrNotFoundWithID("discovery job", "x")
	for _, tt := range []struct {
		name    string
		nmapErr error
	}{
		{name: "successful run"},
		{name: "failed run", nmapErr: errors.New("nmap broke")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
				return &nmapexec.Report{
					Run: nmap.Run{Stats: nmap.Stats{Hosts: nmap.HostStats{Down: 1, Total: 1}}},
				}, nil, tt.nmapErr
			})
			store := mocks.NewMockDiscoveryStore(gomock.NewController(t))
			if tt.nmapErr != nil {
				store.EXPECT().StopDiscoveryJob(gomock.Any(), gomock.Any(), gomock.Any()).Return(notRunning)
			} else {
				store.EXPECT().UpdateDiscoveryJob(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, _ uuid.UUID, in db.UpdateDiscoveryJobInput) (*db.DiscoveryJob, error) {
						assert.True(t, in.OnlyIfRunning)
						return nil, notRunning
					})
			}
			job := &discoveryJob{
				jobID: uuid.New(), network: "192.0.2.0/30", method: db.DiscoveryMethodPing,
				engine: discovery.NewEngine(nil), database: store, logger: createTestLogger(),
				cancelCtx: context.Background(), cleanup: func() {},
			}

			assert.ErrorIs(t, job.Execute(context.Background()), scanning.ErrScanStopped)
		})
	}
}
