// Package services contains same-package unit tests for HostService.
package services

import (
	"context"
	"fmt"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
)

// ---------------------------------------------------------------------------
// Hand-rolled mock for hostRepository
// ---------------------------------------------------------------------------

type mockHostRepo struct {
	listHostsFn         func(ctx context.Context, filters *db.HostFilters, offset, limit int) ([]*db.Host, int64, error)
	listHostNamesFn     func(ctx context.Context, filters *db.HostFilters) ([]*db.Host, error)
	hostCoverageFn      func(ctx context.Context, filters *db.HostFilters) (*db.HostCoverage, error)
	coverageDetailsFn   func(ctx context.Context, ids []uuid.UUID) ([]db.HostCoverageDetail, error)
	listHostsByIDFn     func(ctx context.Context, ids []uuid.UUID) ([]*db.Host, error)
	createHostFn        func(ctx context.Context, input db.CreateHostInput) (*db.Host, error)
	getHostFn           func(ctx context.Context, id uuid.UUID) (*db.Host, error)
	updateHostFn        func(ctx context.Context, id uuid.UUID, input db.UpdateHostInput) (*db.Host, error)
	appendNotesFn       func(ctx context.Context, id uuid.UUID, text string) (*db.Host, error)
	updateCustomNameFn  func(ctx context.Context, id uuid.UUID, name *string) (*db.Host, error)
	setDeviceTypeFn     func(ctx context.Context, id uuid.UUID, t *devicetype.Type, reason string) (*db.Host, error)
	reclassifyFn        func(ctx context.Context, id uuid.UUID) error
	bulkSetTypeFn       func(ctx context.Context, ids []uuid.UUID, t *devicetype.Type, reason string) (int64, error)
	setOSFn             func(ctx context.Context, id uuid.UUID, os *db.ManualOS) (*db.Host, error)
	confirmOSFn         func(context.Context, uuid.UUID, db.SeenOS) (*db.Host, error)
	confirmDeviceTypeFn func(context.Context, uuid.UUID, devicetype.Type) (*db.Host, error)
	listHostIDsFn       func(ctx context.Context, filters *db.HostFilters, limit int) ([]uuid.UUID, error)
	bulkSetOSFn         func(ctx context.Context, ids []uuid.UUID, os *db.ManualOS) (int64, error)
	deleteHostFn        func(ctx context.Context, id uuid.UUID) error
	bulkDeleteHostsFn   func(ctx context.Context, ids []uuid.UUID) (int64, error)
	getHostScansFn      func(ctx context.Context, hostID uuid.UUID, offset, limit int) ([]*db.Scan, int64, error)
	getAllTagsFn        func(ctx context.Context) ([]string, error)
	updateHostTagsFn    func(ctx context.Context, id uuid.UUID, tags []string) error
	addHostTagsFn       func(ctx context.Context, id uuid.UUID, tags []string) error
	removeHostTagsFn    func(ctx context.Context, id uuid.UUID, tags []string) error
	bulkUpdateTagsFn    func(ctx context.Context, ids []uuid.UUID, tags []string, action string) (int64, error)
	getHostGroupsFn     func(ctx context.Context, hostID uuid.UUID) ([]db.HostGroupSummary, error)
	getHostNetworksFn   func(ctx context.Context, hostID uuid.UUID) ([]*db.Network, error)
	getIPHistoryFn      func(ctx context.Context, hostID uuid.UUID) ([]db.HostIPHistoryEntry, error)
	getMACConflictsFn   func(ctx context.Context, hostID uuid.UUID) ([]db.HostMACConflict, error)
	resolveConflictFn   func(ctx context.Context, hostID uuid.UUID, mac, action string) (
		*db.ResolveMACConflictResult, error)
	getDuplicatesFn func(ctx context.Context, hostID uuid.UUID) ([]db.HostDuplicateMatch, error)
	mergeHostsFn    func(ctx context.Context, targetID, sourceID uuid.UUID) (*db.MergeHostResult, error)
	dismissDupFn    func(ctx context.Context, hostID, otherID uuid.UUID) error
}

func (m *mockHostRepo) GetHostIPHistory(ctx context.Context, hostID uuid.UUID) ([]db.HostIPHistoryEntry, error) {
	if m.getIPHistoryFn == nil {
		return []db.HostIPHistoryEntry{}, nil
	}
	return m.getIPHistoryFn(ctx, hostID)
}

func (m *mockHostRepo) GetHostMACConflicts(ctx context.Context, hostID uuid.UUID) ([]db.HostMACConflict, error) {
	if m.getMACConflictsFn == nil {
		return []db.HostMACConflict{}, nil
	}
	return m.getMACConflictsFn(ctx, hostID)
}

func (m *mockHostRepo) ResolveHostMACConflict(
	ctx context.Context, hostID uuid.UUID, mac, action string,
) (*db.ResolveMACConflictResult, error) {
	return m.resolveConflictFn(ctx, hostID, mac, action)
}

func (m *mockHostRepo) GetHostDuplicates(ctx context.Context, hostID uuid.UUID) ([]db.HostDuplicateMatch, error) {
	if m.getDuplicatesFn == nil {
		return []db.HostDuplicateMatch{}, nil
	}
	return m.getDuplicatesFn(ctx, hostID)
}

func (m *mockHostRepo) MergeHosts(ctx context.Context, targetID, sourceID uuid.UUID) (*db.MergeHostResult, error) {
	return m.mergeHostsFn(ctx, targetID, sourceID)
}

func (m *mockHostRepo) DismissHostDuplicate(ctx context.Context, hostID, otherID uuid.UUID) error {
	return m.dismissDupFn(ctx, hostID, otherID)
}

func (m *mockHostRepo) GetHostNetworks(ctx context.Context, hostID uuid.UUID) ([]*db.Network, error) {
	if m.getHostNetworksFn == nil {
		return []*db.Network{}, nil
	}
	return m.getHostNetworksFn(ctx, hostID)
}

func (m *mockHostRepo) ListHosts(
	ctx context.Context, filters *db.HostFilters, offset, limit int,
) ([]*db.Host, int64, error) {
	return m.listHostsFn(ctx, filters, offset, limit)
}

func (m *mockHostRepo) ListHostNames(ctx context.Context, filters *db.HostFilters) ([]*db.Host, error) {
	return m.listHostNamesFn(ctx, filters)
}

func (m *mockHostRepo) HostCoverage(ctx context.Context, filters *db.HostFilters) (*db.HostCoverage, error) {
	return m.hostCoverageFn(ctx, filters)
}

func (m *mockHostRepo) HostCoverageDetails(
	ctx context.Context, ids []uuid.UUID,
) ([]db.HostCoverageDetail, error) {
	return m.coverageDetailsFn(ctx, ids)
}

func (m *mockHostRepo) ListHostsByID(ctx context.Context, ids []uuid.UUID) ([]*db.Host, error) {
	return m.listHostsByIDFn(ctx, ids)
}

func (m *mockHostRepo) CreateHost(ctx context.Context, input db.CreateHostInput) (*db.Host, error) {
	return m.createHostFn(ctx, input)
}

func (m *mockHostRepo) GetHost(ctx context.Context, id uuid.UUID) (*db.Host, error) {
	return m.getHostFn(ctx, id)
}

func (m *mockHostRepo) UpdateHost(ctx context.Context, id uuid.UUID, input db.UpdateHostInput) (*db.Host, error) {
	return m.updateHostFn(ctx, id, input)
}

func (m *mockHostRepo) SetManualDeviceType(
	ctx context.Context, id uuid.UUID, t *devicetype.Type, reason string,
) (*db.Host, error) {
	return m.setDeviceTypeFn(ctx, id, t, reason)
}

func (m *mockHostRepo) ReclassifyDeviceType(ctx context.Context, id uuid.UUID) error {
	return m.reclassifyFn(ctx, id)
}

func (m *mockHostRepo) BulkSetDeviceType(
	ctx context.Context, ids []uuid.UUID, t *devicetype.Type, reason string,
) (int64, error) {
	return m.bulkSetTypeFn(ctx, ids, t, reason)
}

func (m *mockHostRepo) SetManualOS(ctx context.Context, id uuid.UUID, os *db.ManualOS) (*db.Host, error) {
	return m.setOSFn(ctx, id, os)
}

func (m *mockHostRepo) ConfirmDeviceType(
	ctx context.Context, id uuid.UUID, seen devicetype.Type,
) (*db.Host, error) {
	return m.confirmDeviceTypeFn(ctx, id, seen)
}

func (m *mockHostRepo) ConfirmOS(ctx context.Context, id uuid.UUID, seen db.SeenOS) (*db.Host, error) {
	return m.confirmOSFn(ctx, id, seen)
}

func (m *mockHostRepo) BulkSetOS(ctx context.Context, ids []uuid.UUID, os *db.ManualOS) (int64, error) {
	return m.bulkSetOSFn(ctx, ids, os)
}

func (m *mockHostRepo) ListHostIDs(ctx context.Context, filters *db.HostFilters, limit int) ([]uuid.UUID, error) {
	return m.listHostIDsFn(ctx, filters, limit)
}

func (m *mockHostRepo) AppendNotes(ctx context.Context, id uuid.UUID, text string) (*db.Host, error) {
	return m.appendNotesFn(ctx, id, text)
}

func (m *mockHostRepo) UpdateCustomName(ctx context.Context, id uuid.UUID, name *string) (*db.Host, error) {
	if m.updateCustomNameFn == nil {
		return nil, nil
	}
	return m.updateCustomNameFn(ctx, id, name)
}

func (m *mockHostRepo) DeleteHost(ctx context.Context, id uuid.UUID) error {
	return m.deleteHostFn(ctx, id)
}

func (m *mockHostRepo) BulkDeleteHosts(ctx context.Context, ids []uuid.UUID) (int64, error) {
	if m.bulkDeleteHostsFn != nil {
		return m.bulkDeleteHostsFn(ctx, ids)
	}
	panic("mockHostRepo: BulkDeleteHosts called unexpectedly")
}

func (m *mockHostRepo) GetHostScans(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]*db.Scan, int64, error) {
	return m.getHostScansFn(ctx, hostID, offset, limit)
}

func (m *mockHostRepo) GetAllTags(ctx context.Context) ([]string, error) {
	if m.getAllTagsFn != nil {
		return m.getAllTagsFn(ctx)
	}
	return []string{}, nil
}

func (m *mockHostRepo) UpdateHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	if m.updateHostTagsFn != nil {
		return m.updateHostTagsFn(ctx, id, tags)
	}
	return nil
}

func (m *mockHostRepo) AddHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	if m.addHostTagsFn != nil {
		return m.addHostTagsFn(ctx, id, tags)
	}
	return nil
}

func (m *mockHostRepo) RemoveHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	if m.removeHostTagsFn != nil {
		return m.removeHostTagsFn(ctx, id, tags)
	}
	return nil
}

func (m *mockHostRepo) BulkUpdateTags(
	ctx context.Context, ids []uuid.UUID, tags []string, action string,
) (int64, error) {
	if m.bulkUpdateTagsFn != nil {
		return m.bulkUpdateTagsFn(ctx, ids, tags, action)
	}
	return 0, nil
}

func (m *mockHostRepo) GetHostGroups(ctx context.Context, hostID uuid.UUID) ([]db.HostGroupSummary, error) {
	if m.getHostGroupsFn != nil {
		return m.getHostGroupsFn(ctx, hostID)
	}
	return []db.HostGroupSummary{}, nil
}

// ---------------------------------------------------------------------------
// NewHostService
// ---------------------------------------------------------------------------

func TestNewHostService(t *testing.T) {
	repo := &mockHostRepo{}
	svc := NewHostService(repo, slog.Default())
	require.NotNil(t, svc)
}

// ---------------------------------------------------------------------------
// ListHosts
// ---------------------------------------------------------------------------

func TestListHosts_Delegates(t *testing.T) {
	ctx := context.Background()
	wantHosts := []*db.Host{{ID: uuid.New()}, {ID: uuid.New()}}
	wantTotal := int64(2)
	filters := &db.HostFilters{Status: db.HostStatusUp}

	var gotFilters *db.HostFilters
	var gotOffset, gotLimit int

	repo := &mockHostRepo{
		listHostsFn: func(ctx context.Context, f *db.HostFilters, offset, limit int) ([]*db.Host, int64, error) {
			gotFilters = f
			gotOffset = offset
			gotLimit = limit
			return wantHosts, wantTotal, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, total, err := svc.ListHosts(ctx, filters, 5, 25)

	require.NoError(t, err)
	assert.Equal(t, wantHosts, got)
	assert.Equal(t, wantTotal, total)
	assert.Equal(t, filters, gotFilters)
	assert.Equal(t, 5, gotOffset)
	assert.Equal(t, 25, gotLimit)
}

func TestListHosts_Error(t *testing.T) {
	ctx := context.Background()
	wantErr := fmt.Errorf("db connection lost")

	repo := &mockHostRepo{
		listHostsFn: func(ctx context.Context, f *db.HostFilters, offset, limit int) ([]*db.Host, int64, error) {
			return nil, 0, wantErr
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, total, err := svc.ListHosts(ctx, nil, 0, 10)

	require.Error(t, err)
	assert.Equal(t, wantErr, err)
	assert.Nil(t, got)
	assert.Zero(t, total)
}

// ---------------------------------------------------------------------------
// CreateHost
// ---------------------------------------------------------------------------

func TestCreateHost_EmptyIP_ValidationError(t *testing.T) {
	ctx := context.Background()

	// Repo must not be called — no function fields set; any accidental call panics.
	repo := &mockHostRepo{}
	svc := NewHostService(repo, slog.Default())

	got, err := svc.CreateHost(ctx, db.CreateHostInput{IPAddress: ""})

	require.Error(t, err)
	assert.Nil(t, got)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "expected CodeValidation, got %v", err)
}

func TestCreateHost_Valid_Delegates(t *testing.T) {
	ctx := context.Background()
	input := db.CreateHostInput{
		IPAddress: "10.0.0.1",
		Hostname:  "web-01",
		Status:    db.HostStatusUp,
	}
	want := &db.Host{ID: uuid.New()}

	var gotInput db.CreateHostInput
	repo := &mockHostRepo{
		createHostFn: func(ctx context.Context, in db.CreateHostInput) (*db.Host, error) {
			gotInput = in
			return want, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.CreateHost(ctx, input)

	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, input, gotInput)
}

// ---------------------------------------------------------------------------
// GetHost
// ---------------------------------------------------------------------------

func TestGetHost_Delegates(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	want := &db.Host{ID: id}

	var gotID uuid.UUID
	repo := &mockHostRepo{
		getHostFn: func(ctx context.Context, in uuid.UUID) (*db.Host, error) {
			gotID = in
			return want, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.GetHost(ctx, id)

	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, id, gotID)
}

// ---------------------------------------------------------------------------
// UpdateHost
// ---------------------------------------------------------------------------

func TestUpdateHost_Delegates(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	hostname := "updated-host"
	input := db.UpdateHostInput{Hostname: &hostname}
	want := &db.Host{ID: id}

	var gotID uuid.UUID
	var gotInput db.UpdateHostInput
	repo := &mockHostRepo{
		updateHostFn: func(ctx context.Context, in uuid.UUID, inp db.UpdateHostInput) (*db.Host, error) {
			gotID = in
			gotInput = inp
			return want, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.UpdateHost(ctx, id, input)

	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, id, gotID)
	assert.Equal(t, input, gotInput)
}

// ---------------------------------------------------------------------------
// DeleteHost
// ---------------------------------------------------------------------------

func TestDeleteHost_Delegates(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	called := false

	repo := &mockHostRepo{
		deleteHostFn: func(ctx context.Context, in uuid.UUID) error {
			called = true
			assert.Equal(t, id, in)
			return nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	err := svc.DeleteHost(ctx, id)

	require.NoError(t, err)
	assert.True(t, called, "expected DeleteHost to be called on the repository")
}

// ---------------------------------------------------------------------------
// GetHostScans
// ---------------------------------------------------------------------------

func TestGetHostScans_Delegates(t *testing.T) {
	ctx := context.Background()
	hostID := uuid.New()
	wantScans := []*db.Scan{{ID: uuid.New()}, {ID: uuid.New()}}
	wantTotal := int64(2)

	var gotHostID uuid.UUID
	var gotOffset, gotLimit int
	repo := &mockHostRepo{
		getHostScansFn: func(ctx context.Context, hID uuid.UUID, offset, limit int) ([]*db.Scan, int64, error) {
			gotHostID = hID
			gotOffset = offset
			gotLimit = limit
			return wantScans, wantTotal, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, total, err := svc.GetHostScans(ctx, hostID, 10, 50)

	require.NoError(t, err)
	assert.Equal(t, wantScans, got)
	assert.Equal(t, wantTotal, total)
	assert.Equal(t, hostID, gotHostID)
	assert.Equal(t, 10, gotOffset)
	assert.Equal(t, 50, gotLimit)
}

// ---------------------------------------------------------------------------
// ListTags
// ---------------------------------------------------------------------------

func TestListTags_ReturnsSortedTags(t *testing.T) {
	ctx := context.Background()
	want := []string{"web", "prod", "db"}

	repo := &mockHostRepo{
		getAllTagsFn: func(ctx context.Context) ([]string, error) {
			return want, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.ListTags(ctx)

	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestListTags_EmptyWhenNoTags(t *testing.T) {
	ctx := context.Background()

	repo := &mockHostRepo{
		getAllTagsFn: func(ctx context.Context) ([]string, error) {
			return []string{}, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.ListTags(ctx)

	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
}

func TestListTags_PropagatesError(t *testing.T) {
	ctx := context.Background()
	wantErr := fmt.Errorf("db error")

	repo := &mockHostRepo{
		getAllTagsFn: func(ctx context.Context) ([]string, error) {
			return nil, wantErr
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.ListTags(ctx)

	require.Error(t, err)
	assert.Equal(t, wantErr, err)
	assert.Nil(t, got)
}

// ---------------------------------------------------------------------------
// UpdateHostTags
// ---------------------------------------------------------------------------

func TestUpdateHostTags_PassesTagsAndID(t *testing.T) {
	ctx := context.Background()
	hostID := uuid.New()
	tags := []string{"prod", "web"}

	var gotID uuid.UUID
	var gotTags []string

	repo := &mockHostRepo{
		updateHostTagsFn: func(ctx context.Context, id uuid.UUID, ts []string) error {
			gotID = id
			gotTags = ts
			return nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	err := svc.UpdateHostTags(ctx, hostID, tags)

	require.NoError(t, err)
	assert.Equal(t, hostID, gotID)
	assert.Equal(t, tags, gotTags)
}

func TestUpdateHostTags_PropagatesNotFoundError(t *testing.T) {
	ctx := context.Background()
	wantErr := fmt.Errorf("host not found")

	repo := &mockHostRepo{
		updateHostTagsFn: func(ctx context.Context, id uuid.UUID, tags []string) error {
			return wantErr
		},
	}

	svc := NewHostService(repo, slog.Default())
	err := svc.UpdateHostTags(ctx, uuid.New(), []string{"prod"})

	assert.Equal(t, wantErr, err)
}

// ---------------------------------------------------------------------------
// AddHostTags
// ---------------------------------------------------------------------------

func TestAddHostTags_PassesCorrectArgs(t *testing.T) {
	ctx := context.Background()
	hostID := uuid.New()
	tags := []string{"staging", "api"}

	var gotID uuid.UUID
	var gotTags []string

	repo := &mockHostRepo{
		addHostTagsFn: func(ctx context.Context, id uuid.UUID, ts []string) error {
			gotID = id
			gotTags = ts
			return nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	err := svc.AddHostTags(ctx, hostID, tags)

	require.NoError(t, err)
	assert.Equal(t, hostID, gotID)
	assert.Equal(t, tags, gotTags)
}

// ---------------------------------------------------------------------------
// RemoveHostTags
// ---------------------------------------------------------------------------

func TestRemoveHostTags_PassesCorrectArgs(t *testing.T) {
	ctx := context.Background()
	hostID := uuid.New()
	tags := []string{"old-tag", "deprecated"}

	var gotID uuid.UUID
	var gotTags []string

	repo := &mockHostRepo{
		removeHostTagsFn: func(ctx context.Context, id uuid.UUID, ts []string) error {
			gotID = id
			gotTags = ts
			return nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	err := svc.RemoveHostTags(ctx, hostID, tags)

	require.NoError(t, err)
	assert.Equal(t, hostID, gotID)
	assert.Equal(t, tags, gotTags)
}

// ---------------------------------------------------------------------------
// BulkUpdateTags
// ---------------------------------------------------------------------------

func TestBulkUpdateTags_PassesActionAndIDs(t *testing.T) {
	ctx := context.Background()
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	tags := []string{"prod"}
	action := "add"

	var gotIDs []uuid.UUID
	var gotTags []string
	var gotAction string

	repo := &mockHostRepo{
		bulkUpdateTagsFn: func(ctx context.Context, is []uuid.UUID, ts []string, a string) (int64, error) {
			gotIDs = is
			gotTags = ts
			gotAction = a
			return 2, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	n, err := svc.BulkUpdateTags(ctx, ids, tags, action)

	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.Equal(t, ids, gotIDs)
	assert.Equal(t, tags, gotTags)
	assert.Equal(t, action, gotAction)
}

func TestBulkUpdateTags_PropagatesError(t *testing.T) {
	ctx := context.Background()
	wantErr := fmt.Errorf("bulk operation failed")

	repo := &mockHostRepo{
		bulkUpdateTagsFn: func(ctx context.Context, ids []uuid.UUID, tags []string, action string) (int64, error) {
			return 0, wantErr
		},
	}

	svc := NewHostService(repo, slog.Default())
	_, err := svc.BulkUpdateTags(ctx, []uuid.UUID{uuid.New()}, []string{"prod"}, "add")

	assert.Equal(t, wantErr, err)
}

// ---------------------------------------------------------------------------
// GetHostGroups
// ---------------------------------------------------------------------------

func TestGetHostGroups_ReturnsGroupSummaries(t *testing.T) {
	ctx := context.Background()
	hostID := uuid.New()
	id1 := uuid.New()
	id2 := uuid.New()
	want := []db.HostGroupSummary{
		{ID: id1, Name: "production"},
		{ID: id2, Name: "web-tier"},
	}

	repo := &mockHostRepo{
		getHostGroupsFn: func(ctx context.Context, hID uuid.UUID) ([]db.HostGroupSummary, error) {
			return want, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.GetHostGroups(ctx, hostID)

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, id1, got[0].ID)
	assert.Equal(t, "production", got[0].Name)
	assert.Equal(t, id2, got[1].ID)
	assert.Equal(t, "web-tier", got[1].Name)
}

func TestGetHostGroups_ReturnsEmptySliceForHostWithNoGroups(t *testing.T) {
	ctx := context.Background()

	repo := &mockHostRepo{
		getHostGroupsFn: func(ctx context.Context, hostID uuid.UUID) ([]db.HostGroupSummary, error) {
			return []db.HostGroupSummary{}, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.GetHostGroups(ctx, uuid.New())

	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
}

// ---------------------------------------------------------------------------
// GetHostNetworks
// ---------------------------------------------------------------------------

func TestGetHostNetworks_DelegatesToRepository(t *testing.T) {
	ctx := context.Background()
	hostID := uuid.New()
	netA := &db.Network{ID: uuid.New(), Name: "dmz"}
	netB := &db.Network{ID: uuid.New(), Name: "corp"}

	var gotHostID uuid.UUID
	repo := &mockHostRepo{
		getHostNetworksFn: func(_ context.Context, h uuid.UUID) ([]*db.Network, error) {
			gotHostID = h
			return []*db.Network{netA, netB}, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.GetHostNetworks(ctx, hostID)

	require.NoError(t, err)
	assert.Equal(t, hostID, gotHostID)
	require.Len(t, got, 2)
	assert.Equal(t, netA.ID, got[0].ID)
	assert.Equal(t, netB.ID, got[1].ID)
}

func TestGetHostNetworks_ReturnsEmptySliceForUnmatchedHost(t *testing.T) {
	ctx := context.Background()

	repo := &mockHostRepo{
		getHostNetworksFn: func(_ context.Context, _ uuid.UUID) ([]*db.Network, error) {
			return []*db.Network{}, nil
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.GetHostNetworks(ctx, uuid.New())

	require.NoError(t, err)
	assert.NotNil(t, got, "empty result must be [] not nil for JSON encoding")
	assert.Empty(t, got)
}

func TestGetHostNetworks_PropagatesRepositoryError(t *testing.T) {
	ctx := context.Background()

	repo := &mockHostRepo{
		getHostNetworksFn: func(_ context.Context, _ uuid.UUID) ([]*db.Network, error) {
			return nil, fmt.Errorf("db down")
		},
	}

	svc := NewHostService(repo, slog.Default())
	got, err := svc.GetHostNetworks(ctx, uuid.New())

	require.Error(t, err)
	assert.Nil(t, got)
}

func TestHostService_SetDeviceType(t *testing.T) {
	id := uuid.New()

	t.Run("sets a valid type", func(t *testing.T) {
		var got *devicetype.Type
		repo := &mockHostRepo{setDeviceTypeFn: func(
			_ context.Context, _ uuid.UUID, typ *devicetype.Type, _ string,
		) (*db.Host, error) {
			got = typ
			return &db.Host{ID: id}, nil
		}}
		typ := devicetype.Printer
		host, err := NewHostService(repo, slog.Default()).SetDeviceType(context.Background(), id, &typ, "")
		require.NoError(t, err)
		assert.Equal(t, id, host.ID)
		require.NotNil(t, got)
		assert.Equal(t, devicetype.Printer, *got)
	})

	t.Run("nil clears the override", func(t *testing.T) {
		called := false
		repo := &mockHostRepo{setDeviceTypeFn: func(
			_ context.Context, _ uuid.UUID, typ *devicetype.Type, _ string,
		) (*db.Host, error) {
			called = true
			assert.Nil(t, typ)
			return &db.Host{ID: id}, nil
		}}
		_, err := NewHostService(repo, slog.Default()).SetDeviceType(context.Background(), id, nil, "")
		require.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("passes the reason to the repo", func(t *testing.T) {
		var got string
		repo := &mockHostRepo{setDeviceTypeFn: func(
			_ context.Context, _ uuid.UUID, _ *devicetype.Type, reason string,
		) (*db.Host, error) {
			got = reason
			return &db.Host{ID: id}, nil
		}}
		typ := devicetype.TVMedia
		_, err := NewHostService(repo, slog.Default()).SetDeviceType(context.Background(), id, &typ, "AirPlay")
		require.NoError(t, err)
		assert.Equal(t, "AirPlay", got)
	})

	t.Run("rejects a reason without a type", func(t *testing.T) {
		repo := &mockHostRepo{}
		_, err := NewHostService(repo, slog.Default()).SetDeviceType(context.Background(), id, nil, "why")
		assert.True(t, errors.IsCode(err, errors.CodeValidation))
	})

	t.Run("rejects an unknown type without touching the repo", func(t *testing.T) {
		repo := &mockHostRepo{}
		typ := devicetype.Type("toaster")
		_, err := NewHostService(repo, slog.Default()).SetDeviceType(context.Background(), id, &typ, "")
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeValidation))
	})

	t.Run("passes through not found", func(t *testing.T) {
		repo := &mockHostRepo{setDeviceTypeFn: func(
			_ context.Context, _ uuid.UUID, _ *devicetype.Type, _ string,
		) (*db.Host, error) {
			return nil, errors.ErrNotFoundWithID("host", id.String())
		}}
		typ := devicetype.NAS
		_, err := NewHostService(repo, slog.Default()).SetDeviceType(context.Background(), id, &typ, "")
		assert.True(t, errors.IsNotFound(err))
	})
}

func TestHostService_ReclassifyDeviceType(t *testing.T) {
	id := uuid.New()

	t.Run("reclassifies and returns the updated host", func(t *testing.T) {
		calls := []string{}
		repo := &mockHostRepo{
			reclassifyFn: func(_ context.Context, got uuid.UUID) error {
				assert.Equal(t, id, got)
				calls = append(calls, "reclassify")
				return nil
			},
			getHostFn: func(_ context.Context, _ uuid.UUID) (*db.Host, error) {
				calls = append(calls, "get")
				return &db.Host{ID: id}, nil
			},
		}
		host, err := NewHostService(repo, slog.Default()).ReclassifyDeviceType(context.Background(), id)
		require.NoError(t, err)
		assert.Equal(t, id, host.ID)
		assert.Equal(t, []string{"reclassify", "get"}, calls)
	})

	t.Run("a manual type is a conflict and the host is not loaded", func(t *testing.T) {
		repo := &mockHostRepo{reclassifyFn: func(_ context.Context, _ uuid.UUID) error {
			return errors.ErrConflictWithReason("host", "manual")
		}}
		_, err := NewHostService(repo, slog.Default()).ReclassifyDeviceType(context.Background(), id)
		assert.True(t, errors.IsConflict(err))
	})
}

func TestHostService_BulkSetDeviceType(t *testing.T) {
	ids := []uuid.UUID{uuid.New(), uuid.New()}

	t.Run("passes a valid type through", func(t *testing.T) {
		repo := &mockHostRepo{bulkSetTypeFn: func(
			_ context.Context, got []uuid.UUID, typ *devicetype.Type, reason string,
		) (int64, error) {
			assert.Equal(t, "why", reason)
			assert.Equal(t, ids, got)
			require.NotNil(t, typ)
			assert.Equal(t, devicetype.Camera, *typ)
			return 2, nil
		}}
		typ := devicetype.Camera
		n, err := NewHostService(repo, slog.Default()).BulkSetDeviceType(context.Background(), ids, &typ, "why")
		require.NoError(t, err)
		assert.EqualValues(t, 2, n)
	})

	t.Run("nil means automatic", func(t *testing.T) {
		repo := &mockHostRepo{bulkSetTypeFn: func(
			_ context.Context, _ []uuid.UUID, typ *devicetype.Type, _ string,
		) (int64, error) {
			assert.Nil(t, typ)
			return 2, nil
		}}
		_, err := NewHostService(repo, slog.Default()).BulkSetDeviceType(context.Background(), ids, nil, "")
		require.NoError(t, err)
	})

	t.Run("rejects a reason without a type", func(t *testing.T) {
		_, err := NewHostService(&mockHostRepo{}, slog.Default()).BulkSetDeviceType(
			context.Background(), ids, nil, "why")
		assert.True(t, errors.IsCode(err, errors.CodeValidation))
	})

	t.Run("rejects an unknown type without touching the repo", func(t *testing.T) {
		typ := devicetype.Type("toaster")
		_, err := NewHostService(&mockHostRepo{}, slog.Default()).BulkSetDeviceType(context.Background(), ids, &typ, "")
		assert.True(t, errors.IsCode(err, errors.CodeValidation))
	})
}

func TestHostService_SetOS(t *testing.T) {
	id := uuid.New()

	t.Run("normalizes the family and trims the text", func(t *testing.T) {
		var got *db.ManualOS
		repo := &mockHostRepo{setOSFn: func(_ context.Context, _ uuid.UUID, os *db.ManualOS) (*db.Host, error) {
			got = os
			return &db.Host{ID: id}, nil
		}}
		_, err := NewHostService(repo, slog.Default()).SetOS(context.Background(), id,
			&db.ManualOS{Family: "ipados", Name: " Apple tvOS ", Version: " 17 "})
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, db.ManualOS{Family: "iOS", Name: "Apple tvOS", Version: "17"}, *got)
	})

	t.Run("nil hands the OS back to detection", func(t *testing.T) {
		called := false
		repo := &mockHostRepo{setOSFn: func(_ context.Context, _ uuid.UUID, os *db.ManualOS) (*db.Host, error) {
			called = true
			assert.Nil(t, os)
			return &db.Host{ID: id}, nil
		}}
		_, err := NewHostService(repo, slog.Default()).SetOS(context.Background(), id, nil)
		require.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("rejects an unknown family", func(t *testing.T) {
		_, err := NewHostService(&mockHostRepo{}, slog.Default()).SetOS(context.Background(), id,
			&db.ManualOS{Family: "Plan 9"})
		assert.True(t, errors.IsCode(err, errors.CodeValidation))
	})
}

func TestHostService_BulkSetOS(t *testing.T) {
	ids := []uuid.UUID{uuid.New()}
	repo := &mockHostRepo{bulkSetOSFn: func(_ context.Context, got []uuid.UUID, os *db.ManualOS) (int64, error) {
		assert.Equal(t, ids, got)
		assert.Equal(t, "BSD", os.Family)
		return 1, nil
	}}
	n, err := NewHostService(repo, slog.Default()).BulkSetOS(context.Background(), ids, &db.ManualOS{Family: "FreeBSD"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	_, err = NewHostService(&mockHostRepo{}, slog.Default()).BulkSetOS(context.Background(), ids,
		&db.ManualOS{Family: "toaster"})
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
}

func TestHostService_UpdateHost_OSIsAManualOverride(t *testing.T) {
	id := uuid.New()

	t.Run("the OS and notes go through one update", func(t *testing.T) {
		var updated *db.UpdateHostInput
		var setOS *db.ManualOS
		repo := &mockHostRepo{
			updateHostFn: func(_ context.Context, _ uuid.UUID, in db.UpdateHostInput) (*db.Host, error) {
				updated = &in
				setOS = in.OS
				return &db.Host{ID: id}, nil
			},
		}
		family, name, notes := "freebsd", "FreeBSD 14", "rack 3"
		_, err := NewHostService(repo, slog.Default()).UpdateHost(context.Background(), id,
			db.UpdateHostInput{OSFamily: &family, OSName: &name, Notes: &notes})
		require.NoError(t, err)
		require.NotNil(t, updated)
		assert.Nil(t, updated.OSFamily, "the OS does not go through the plain update")
		assert.Equal(t, &notes, updated.Notes)
		require.NotNil(t, setOS)
		assert.Equal(t, db.ManualOS{Family: "BSD", Name: "FreeBSD 14"}, *setOS,
			"the family is normalized and an omitted version is cleared")
	})

	t.Run("os alone clears nmap's name in one update", func(t *testing.T) {
		var setOS *db.ManualOS
		repo := &mockHostRepo{
			updateHostFn: func(_ context.Context, _ uuid.UUID, in db.UpdateHostInput) (*db.Host, error) {
				setOS = in.OS
				return &db.Host{ID: id}, nil
			},
		}
		family := "Windows"
		_, err := NewHostService(repo, slog.Default()).UpdateHost(context.Background(), id,
			db.UpdateHostInput{OSFamily: &family})
		require.NoError(t, err)
		assert.Equal(t, db.ManualOS{Family: "Windows"}, *setOS)
	})

	t.Run("os_version alone keeps the current family", func(t *testing.T) {
		var setOS *db.ManualOS
		current := "Linux"
		repo := &mockHostRepo{
			getHostFn: func(_ context.Context, _ uuid.UUID) (*db.Host, error) {
				return &db.Host{ID: id, OSFamily: &current}, nil
			},
			updateHostFn: func(_ context.Context, _ uuid.UUID, in db.UpdateHostInput) (*db.Host, error) {
				setOS = in.OS
				return &db.Host{ID: id}, nil
			},
		}
		name := "Debian 12"
		_, err := NewHostService(repo, slog.Default()).UpdateHost(context.Background(), id,
			db.UpdateHostInput{OSName: &name})
		require.NoError(t, err)
		assert.Equal(t, db.ManualOS{Family: "Linux", Name: "Debian 12"}, *setOS)
	})

	t.Run("version only keeps a named firmware platform", func(t *testing.T) {
		repo := &mockHostRepo{
			getHostFn: func(_ context.Context, _ uuid.UUID) (*db.Host, error) {
				return &db.Host{ID: id, OSName: new("DSM")}, nil
			},
			updateHostFn: func(_ context.Context, _ uuid.UUID, in db.UpdateHostInput) (*db.Host, error) {
				assert.Equal(t, &db.ManualOS{Name: "DSM", Version: "7.2"}, in.OS)
				return &db.Host{ID: id}, nil
			},
		}
		input := db.UpdateHostInput{OSVersion: new("7.2")}
		_, err := NewHostService(repo, slog.Default()).UpdateHost(t.Context(), id, input)
		require.NoError(t, err)
	})

	t.Run("os_version without any family is a validation error", func(t *testing.T) {
		repo := &mockHostRepo{getHostFn: func(_ context.Context, _ uuid.UUID) (*db.Host, error) {
			return &db.Host{ID: id}, nil
		}}
		name := "Debian 12"
		_, err := NewHostService(repo, slog.Default()).UpdateHost(context.Background(), id,
			db.UpdateHostInput{OSName: &name})
		assert.True(t, errors.IsCode(err, errors.CodeValidation))
	})

	t.Run("an unknown family is rejected", func(t *testing.T) {
		family := "Plan 9"
		_, err := NewHostService(&mockHostRepo{}, slog.Default()).UpdateHost(context.Background(), id,
			db.UpdateHostInput{OSFamily: &family})
		assert.True(t, errors.IsCode(err, errors.CodeValidation))
	})
}

func TestHostService_CreateHost_ValidatesOSFamily(t *testing.T) {
	var got db.CreateHostInput
	repo := &mockHostRepo{createHostFn: func(_ context.Context, in db.CreateHostInput) (*db.Host, error) {
		got = in
		return &db.Host{}, nil
	}}
	svc := NewHostService(repo, slog.Default())
	_, err := svc.CreateHost(context.Background(), db.CreateHostInput{IPAddress: "10.0.0.5", OSFamily: "mac os x"})
	require.NoError(t, err)
	assert.Equal(t, "macOS", got.OSFamily)

	_, err = svc.CreateHost(context.Background(), db.CreateHostInput{
		IPAddress: "10.0.0.5", OSFamily: " freebsd ", OSName: " FreeBSD ", OSVersion: " 14 "})
	require.NoError(t, err)
	assert.Equal(t, db.CreateHostInput{
		IPAddress: "10.0.0.5", OSFamily: "BSD", OSName: "FreeBSD", OSVersion: "14"}, got)

	for name, in := range map[string]db.CreateHostInput{
		"unknown family":           {OSFamily: "Plan 9"},
		"name without a family":    {OSName: "Debian"},
		"version without a family": {OSVersion: "12"},
	} {
		t.Run(name, func(t *testing.T) {
			in.IPAddress = "10.0.0.5"
			got = db.CreateHostInput{}
			_, err := svc.CreateHost(context.Background(), in)
			assert.True(t, errors.IsCode(err, errors.CodeValidation))
			assert.Empty(t, got, "nothing is stored")
		})
	}
}

func TestHostService_ListHostIDs(t *testing.T) {
	ids := []uuid.UUID{uuid.New()}
	filters := &db.HostFilters{Status: "up"}
	repo := &mockHostRepo{listHostIDsFn: func(_ context.Context, f *db.HostFilters, limit int) ([]uuid.UUID, error) {
		assert.Same(t, filters, f)
		assert.Equal(t, 10, limit)
		return ids, nil
	}}
	got, err := NewHostService(repo, slog.Default()).ListHostIDs(context.Background(), filters, 10)
	require.NoError(t, err)
	assert.Equal(t, ids, got)
}

func TestHostService_ConfirmOS(t *testing.T) {
	id := uuid.New()
	want := &db.Host{ID: id}
	seen := db.SeenOS{Family: "Linux", Name: "Linux 5.4", Version: "5.4"}
	repo := &mockHostRepo{confirmOSFn: func(_ context.Context, got uuid.UUID, gotOS db.SeenOS) (*db.Host, error) {
		assert.Equal(t, id, got)
		assert.Equal(t, seen, gotOS)
		return want, nil
	}}
	host, err := NewHostService(repo, slog.Default()).ConfirmOS(context.Background(), id, seen)
	require.NoError(t, err)
	assert.Same(t, want, host)

	_, err = NewHostService(repo, slog.Default()).ConfirmOS(context.Background(), id,
		db.SeenOS{Family: " linux ", Name: " Linux 5.4 ", Version: " 5.4 "})
	require.NoError(t, err)

	_, err = NewHostService(&mockHostRepo{}, slog.Default()).ConfirmOS(context.Background(), id,
		db.SeenOS{Family: "Plan 9", Name: "Plan 9"})
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
}

func TestHostService_ConfirmDeviceType(t *testing.T) {
	id := uuid.New()
	want := &db.Host{ID: id}
	repo := &mockHostRepo{confirmDeviceTypeFn: func(
		_ context.Context, got uuid.UUID, seen devicetype.Type,
	) (*db.Host, error) {
		assert.Equal(t, id, got)
		assert.Equal(t, devicetype.NAS, seen)
		return want, nil
	}}
	host, err := NewHostService(repo, slog.Default()).ConfirmDeviceType(context.Background(), id, devicetype.NAS)
	require.NoError(t, err)
	assert.Same(t, want, host)
}

func TestHostService_AppendNotes(t *testing.T) {
	id := uuid.New()
	for _, want := range []error{nil, errors.ErrNotFoundWithID("host", id.String())} {
		repo := &mockHostRepo{appendNotesFn: func(_ context.Context, got uuid.UUID, text string) (*db.Host, error) {
			assert.Equal(t, id, got)
			assert.Equal(t, "b", text)
			return &db.Host{ID: id}, want
		}}
		_, err := NewHostService(repo, slog.Default()).AppendNotes(context.Background(), id, "b")
		assert.Equal(t, want, err)
	}
}

// A notes conflict must stop the update before its OS is set.
func TestHostService_UpdateHost_NotesConflictKeepsTheOS(t *testing.T) {
	repo := &mockHostRepo{
		updateHostFn: func(_ context.Context, _ uuid.UUID, in db.UpdateHostInput) (*db.Host, error) {
			require.NotNil(t, in.ExpectedNotes)
			return nil, errors.ErrConflictWithReason("host", "its notes have changed")
		},
		setOSFn: func(context.Context, uuid.UUID, *db.ManualOS) (*db.Host, error) {
			t.Error("the OS was set")
			return nil, nil
		},
	}
	family, notes, expected := "Linux", "b", "a"
	_, err := NewHostService(repo, slog.Default()).UpdateHost(context.Background(), uuid.New(),
		db.UpdateHostInput{OSFamily: &family, Notes: &notes, ExpectedNotes: &expected})
	assert.True(t, errors.IsConflict(err))
}

func TestNormalizeFirmware(t *testing.T) {
	os := db.ManualOS{Name: " DSM ", Version: " 7.2 "}
	require.NoError(t, normalizeManualOS(&os))
	assert.Equal(t, db.ManualOS{Name: "DSM", Version: "7.2"}, os)
}
