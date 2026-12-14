package services

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBackfillRepo simulates the hosts table: unclassified holds host IDs
// whose device_type_source is NULL; a successful refresh removes the ID.
type fakeBackfillRepo struct {
	unclassified []uuid.UUID
	failing      map[uuid.UUID]bool
	listErr      error
	listCalls    int
}

func (f *fakeBackfillRepo) ListUnclassifiedHostIDs(_ context.Context, limit int) ([]uuid.UUID, error) {
	f.listCalls++
	if f.listErr != nil {
		return nil, f.listErr
	}
	n := min(limit, len(f.unclassified))
	out := make([]uuid.UUID, n)
	copy(out, f.unclassified[:n])
	return out, nil
}

func (f *fakeBackfillRepo) RefreshDeviceType(_ context.Context, id uuid.UUID) error {
	if f.failing[id] {
		return errors.New("db error")
	}
	for i, u := range f.unclassified {
		if u == id {
			f.unclassified = append(f.unclassified[:i], f.unclassified[i+1:]...)
			break
		}
	}
	return nil
}

func newIDs(n int) []uuid.UUID {
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = uuid.New()
	}
	return ids
}

func TestBackfillDeviceTypes_ClassifiesAcrossBatches(t *testing.T) {
	repo := &fakeBackfillRepo{unclassified: newIDs(deviceTypeBackfillBatch + 5)}

	n, err := BackfillDeviceTypes(context.Background(), repo, discardLogger())
	require.NoError(t, err)
	assert.Equal(t, deviceTypeBackfillBatch+5, n)
	assert.Empty(t, repo.unclassified)
	assert.Equal(t, 3, repo.listCalls, "two batches plus the empty one that ends the loop")
}

func TestBackfillDeviceTypes_NothingToDo(t *testing.T) {
	n, err := BackfillDeviceTypes(context.Background(), &fakeBackfillRepo{}, discardLogger())
	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestBackfillDeviceTypes_StopsWhenOnlyFailuresRemain(t *testing.T) {
	ids := newIDs(3)
	repo := &fakeBackfillRepo{
		unclassified: append([]uuid.UUID(nil), ids...),
		failing:      map[uuid.UUID]bool{ids[1]: true},
	}

	n, err := BackfillDeviceTypes(context.Background(), repo, discardLogger())
	require.Error(t, err, "a host that always fails must not loop forever")
	assert.Equal(t, 2, n)
	assert.Equal(t, []uuid.UUID{ids[1]}, repo.unclassified)
}

func TestBackfillDeviceTypes_ListError(t *testing.T) {
	repo := &fakeBackfillRepo{listErr: errors.New("db down")}
	_, err := BackfillDeviceTypes(context.Background(), repo, discardLogger())
	require.Error(t, err)
}

func TestBackfillDeviceTypes_StopsOnCancel(t *testing.T) {
	repo := &fakeBackfillRepo{unclassified: newIDs(3)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	n, err := BackfillDeviceTypes(ctx, repo, discardLogger())
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, n)
}
