package services

import (
	"context"
	stderrors "errors"
	"sync"
	"testing"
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
	ids     []uuid.UUID
	listErr error
	failing map[uuid.UUID]bool
	block   chan struct{}
	started chan struct{}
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
	ids := newIDs(deviceTypeBackfillBatch + 3)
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
