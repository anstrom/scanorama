package services

import (
	"bytes"
	"context"
	stderrors "errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// fakeReclassifyRepo records refreshed hosts. When block is set, every
// refresh waits for it to close (or for the context to end).
type fakeReclassifyRepo struct {
	listCalls int
	ids       []uuid.UUID
	batches   [][]uuid.UUID
	broken    bool
	busy      []uuid.UUID
	listErr   error
	kubeErr   error
	failing   map[uuid.UUID]bool
	block     chan struct{}
	started   chan struct{}
	// listNames serves the hosts a filter on a missing name is resolved from.
	listNames func(context.Context, *db.HostFilters) ([]*db.Host, error)

	mu        sync.Mutex
	filters   *db.HostFilters
	refreshed []uuid.UUID
}

func (f *fakeReclassifyRepo) ListReclassifiableHostIDs(
	_ context.Context, filters *db.HostFilters,
) ([]uuid.UUID, error) {
	f.filters = filters
	return f.ids, f.listErr
}

func (f *fakeReclassifyRepo) ListHostNames(ctx context.Context, filters *db.HostFilters) ([]*db.Host, error) {
	return f.listNames(ctx, filters)
}

func (f *fakeReclassifyRepo) RefreshDeviceType(ctx context.Context, id uuid.UUID) error {
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.failing[id] {
		return stderrors.New("db error")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshed = append(f.refreshed, id)
	return nil
}

func (f *fakeReclassifyRepo) refreshedIDs() []uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uuid.UUID(nil), f.refreshed...)
}

func TestDeviceTypeReclassifier_ReclassifiesEveryHostAcrossBatches(t *testing.T) {
	ids := newIDs(deviceTypeRefreshBatch + 3)
	repo := &fakeReclassifyRepo{ids: ids, failing: map[uuid.UUID]bool{ids[1]: true}}
	r := NewDeviceTypeReclassifier(repo, discardLogger())
	filters := &db.HostFilters{DeviceType: "camera"}

	n, err := r.Start(context.Background(), filters)
	require.NoError(t, err)
	assert.Equal(t, len(ids), n)
	want := append([]uuid.UUID{ids[0]}, ids[2:]...)
	require.Eventually(t, func() bool { return len(repo.refreshedIDs()) == len(want) },
		5*time.Second, time.Millisecond)
	r.Stop()

	assert.Same(t, filters, repo.filters)
	assert.Equal(t, want, repo.refreshedIDs(), "a failed host is skipped, the rest still run")
}

func TestDeviceTypeReclassifier_NothingToDo(t *testing.T) {
	r := NewDeviceTypeReclassifier(&fakeReclassifyRepo{}, discardLogger())
	n, err := r.Start(context.Background(), nil)
	require.NoError(t, err)
	assert.Zero(t, n)
	r.Stop()
}

func TestDeviceTypeReclassifier_ListError(t *testing.T) {
	r := NewDeviceTypeReclassifier(&fakeReclassifyRepo{listErr: stderrors.New("boom")}, discardLogger())
	_, err := r.Start(context.Background(), nil)
	require.Error(t, err)
	r.Stop()
}

func TestDeviceTypeReclassifier_OneRunAtATime(t *testing.T) {
	repo := &fakeReclassifyRepo{ids: newIDs(2), block: make(chan struct{}), started: make(chan struct{}, 1)}
	r := NewDeviceTypeReclassifier(repo, discardLogger())

	_, err := r.Start(context.Background(), nil)
	require.NoError(t, err)
	<-repo.started

	_, err = r.Start(context.Background(), nil)
	assert.True(t, errors.IsConflict(err), "a second run while one is in progress is a conflict")

	close(repo.block)
	r.Stop()
}

func TestDeviceTypeReclassifier_StopCancelsTheRun(t *testing.T) {
	repo := &fakeReclassifyRepo{ids: newIDs(5), block: make(chan struct{}), started: make(chan struct{}, 1)}
	r := NewDeviceTypeReclassifier(repo, discardLogger())

	_, err := r.Start(context.Background(), nil)
	require.NoError(t, err)
	<-repo.started

	r.Stop() // returns only once the run has given up
	assert.Empty(t, repo.refreshedIDs())

	_, err = r.Start(context.Background(), nil)
	assert.ErrorIs(t, err, ErrReclassifierStopped, "a stopped reclassifier does not start again")
}

func newIDs(n int) []uuid.UUID {
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = uuid.New()
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return ids
}

func (f *fakeReclassifyRepo) RefreshKubernetes(context.Context, time.Time) error { return f.kubeErr }

func (f *fakeReclassifyRepo) ListInferableHostIDs(context.Context) ([]uuid.UUID, error) {
	f.listCalls++
	return f.ids, f.listErr
}

func (f *fakeReclassifyRepo) DeviceTypeRefreshBroken(context.Context, error) bool { return f.broken }

func (f *fakeReclassifyRepo) RefreshDeviceTypes(_ context.Context, ids []uuid.UUID, _ func() time.Time) (
	int, []uuid.UUID, error,
) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, slices.Clone(ids))
	for _, id := range ids {
		if f.failing[id] {
			return 0, nil, stderrors.New("cannot refresh")
		}
	}
	busy := f.busy
	f.busy = nil
	for _, id := range ids {
		if !slices.Contains(busy, id) {
			f.refreshed = append(f.refreshed, id)
		}
	}
	return len(ids) - len(busy), busy, nil
}

func TestDeviceTypeRefresh_FailingHostsDoNotBlockLaterOnes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ids := newIDs(201)
		repo := &fakeReclassifyRepo{ids: ids, failing: map[uuid.UUID]bool{}}
		for _, id := range ids[:200] {
			repo.failing[id] = true
		}
		var log bytes.Buffer
		r := NewDeviceTypeReclassifier(repo, slog.New(slog.NewTextHandler(&log, nil)))
		start := time.Now()
		require.NoError(t, r.RefreshAll(t.Context()))
		assert.Equal(t, ids[200:], repo.refreshed)
		assert.Equal(t, 200, strings.Count(log.String(), "failed for host"))
		assert.Equal(t, 2*deviceTypeRefreshPause, time.Since(start))
		for _, batch := range repo.batches {
			assert.LessOrEqual(t, len(batch), 100)
		}
	})
}

func TestDeviceTypeRefresh_KubernetesFailure(t *testing.T) {
	repo := &fakeReclassifyRepo{ids: newIDs(2), kubeErr: stderrors.New("snapshot failed")}
	var log bytes.Buffer
	r := NewDeviceTypeReclassifier(repo, slog.New(slog.NewTextHandler(&log, nil)))
	require.NoError(t, r.RefreshAll(t.Context()))
	assert.Equal(t, repo.ids, repo.refreshed)
	assert.Contains(t, log.String(), "snapshot failed")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, r.RefreshAll(ctx), context.Canceled)
	assert.Equal(t, 1, repo.listCalls)
}

func TestDeviceTypeRefresh_ResumesAfterDatabaseFailure(t *testing.T) {
	ids := newIDs(5)
	repo := &fakeReclassifyRepo{ids: ids, failing: map[uuid.UUID]bool{ids[1]: true}, broken: true}
	r := NewDeviceTypeReclassifier(repo, discardLogger())
	require.Error(t, r.RefreshAll(t.Context()))
	assert.Equal(t, ids[:1], repo.refreshed)
	repo.failing = nil
	require.NoError(t, r.RefreshAll(t.Context()))
	assert.Equal(t, slices.Concat(ids[2:], ids[:2]), repo.batches[len(repo.batches)-1])
}

func TestDeviceTypeRefresh_RetriesBusyHostsOnce(t *testing.T) {
	ids := newIDs(5)
	repo := &fakeReclassifyRepo{ids: ids, busy: ids[:1]}
	require.NoError(t, NewDeviceTypeReclassifier(repo, discardLogger()).RefreshAll(t.Context()))
	assert.Equal(t, [][]uuid.UUID{ids, ids[:1]}, repo.batches)
	assert.ElementsMatch(t, ids, repo.refreshed)
}

func TestDeviceTypeRefresh_Canceled(t *testing.T) {
	ids := newIDs(2)
	repo := &fakeReclassifyRepo{ids: ids, failing: map[uuid.UUID]bool{ids[0]: true}}
	r := NewDeviceTypeReclassifier(repo, discardLogger())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.Run(ctx)
	assert.Zero(t, repo.listCalls)

	pass := deviceTypePass{DeviceTypeReclassifier: r}
	require.ErrorIs(t, pass.refreshBatch(ctx, ids), context.Canceled)
	assert.Equal(t, [][]uuid.UUID{ids}, repo.batches, "no per-host retries after cancellation")
}

func TestDeviceTypeRefresh_Run(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := &fakeReclassifyRepo{ids: newIDs(1)}
		r := NewDeviceTypeReclassifier(repo, discardLogger())
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.Run(ctx)
		}()
		synctest.Wait()
		assert.Len(t, repo.refreshedIDs(), 1)
		<-time.After(time.Hour)
		synctest.Wait()
		assert.Len(t, repo.refreshedIDs(), 2)
		cancel()
		<-done
	})
}
