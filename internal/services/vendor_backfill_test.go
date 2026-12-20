package services

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

type fakeVendorRepo struct {
	hosts     []db.HostMAC // hosts still missing a vendor, sorted by id
	vendors   map[uuid.UUID]string
	refreshed []uuid.UUID
	listErr   error
	setErr    map[uuid.UUID]bool
	raced     map[uuid.UUID]bool // vendor already set by someone else: 0 rows updated
}

func (f *fakeVendorRepo) ListHostsMissingVendor(_ context.Context, after uuid.UUID, limit int) ([]db.HostMAC, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]db.HostMAC, 0)
	for _, h := range f.hosts {
		if h.ID.String() > after.String() && len(out) < limit {
			out = append(out, h)
		}
	}
	return out, nil
}

func (f *fakeVendorRepo) SetVendorIfEmpty(_ context.Context, host db.HostMAC, v string) (bool, error) {
	id := host.ID
	if f.setErr[id] {
		return false, errors.New("db error")
	}
	if f.raced[id] || !slices.Contains(f.hosts, host) {
		return false, nil
	}
	f.vendors[id] = v
	return true, nil
}

func (f *fakeVendorRepo) RefreshDeviceType(_ context.Context, id uuid.UUID) error {
	f.refreshed = append(f.refreshed, id)
	return nil
}

func newVendorRepo(macs ...string) *fakeVendorRepo {
	f := &fakeVendorRepo{vendors: map[uuid.UUID]string{}, setErr: map[uuid.UUID]bool{}, raced: map[uuid.UUID]bool{}}
	for _, m := range macs {
		f.hosts = append(f.hosts, db.HostMAC{ID: uuid.New(), MAC: m})
	}
	sort.Slice(f.hosts, func(i, j int) bool { return f.hosts[i].ID.String() < f.hosts[j].ID.String() })
	return f
}

func lookupStub(mac string) string {
	switch mac {
	case "a":
		return "Vendor A"
	case "b":
		return "Randomized MAC"
	}
	return ""
}

func TestBackfillVendors_FillsAndSkips(t *testing.T) {
	f := newVendorRepo("a", "b", "unknown")
	n, err := BackfillVendors(context.Background(), f, lookupStub, slog.Default())
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Len(t, f.vendors, 2, "a MAC with no vendor is left alone")
	assert.Len(t, f.refreshed, 2, "the classifier re-runs for filled hosts only")
}

func TestBackfillVendors_UpdateFailureDoesNotStopRun(t *testing.T) {
	f := newVendorRepo("a", "a")
	f.setErr[f.hosts[0].ID] = true
	n, err := BackfillVendors(context.Background(), f, lookupStub, slog.Default())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

func TestBackfillVendors_ListErrorAndCancel(t *testing.T) {
	f := newVendorRepo("a")
	f.listErr = errors.New("boom")
	_, err := BackfillVendors(context.Background(), f, lookupStub, slog.Default())
	assert.Error(t, err)

	f = newVendorRepo("a")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = BackfillVendors(ctx, f, lookupStub, slog.Default())
	assert.ErrorIs(t, err, context.Canceled)
}

func TestBackfillVendors_RacedHostsAreNotCounted(t *testing.T) {
	f := newVendorRepo("a", "a")
	f.raced[f.hosts[0].ID] = true
	n, err := BackfillVendors(context.Background(), f, lookupStub, slog.Default())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Len(t, f.refreshed, 1, "no classifier re-run for a host this run did not update")
}

func TestBackfillVendors_MultipleBatches(t *testing.T) {
	macs := make([]string, vendorBackfillBatch*2+3)
	for i := range macs {
		macs[i] = "a"
	}
	f := newVendorRepo(macs...)
	n, err := BackfillVendors(context.Background(), f, lookupStub, slog.Default())
	require.NoError(t, err)
	assert.Equal(t, len(macs), n)
	assert.Len(t, f.vendors, len(macs))
}

func TestBackfillVendors_UnnamedHostsDoNotLoopForever(t *testing.T) {
	macs := make([]string, vendorBackfillBatch+5)
	for i := range macs {
		macs[i] = "unknown"
	}
	n, err := BackfillVendors(context.Background(), newVendorRepo(macs...), lookupStub, slog.Default())
	require.NoError(t, err)
	assert.Zero(t, n)
}
