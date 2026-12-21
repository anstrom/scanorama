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
	"github.com/anstrom/scanorama/internal/errors"
)

func TestHostService_DHCPIdentityWrappers(t *testing.T) {
	hostID := uuid.New()
	otherID := uuid.New()

	repo := &mockHostRepo{
		getIPHistoryFn: func(_ context.Context, id uuid.UUID) ([]db.HostIPHistoryEntry, error) {
			assert.Equal(t, hostID, id)
			return []db.HostIPHistoryEntry{{HostID: id, IPAddress: "192.168.1.50", IsCurrent: true}}, nil
		},
		getMACConflictsFn: func(_ context.Context, id uuid.UUID) ([]db.HostMACConflict, error) {
			assert.Equal(t, hostID, id)
			return []db.HostMACConflict{{HostID: id, ReportedMAC: "11:22:33:44:55:66"}}, nil
		},
		getDuplicatesFn: func(_ context.Context, id uuid.UUID) ([]db.HostDuplicateMatch, error) {
			assert.Equal(t, hostID, id)
			return []db.HostDuplicateMatch{{HostID: otherID, IPAddress: "192.168.1.51"}}, nil
		},
		dismissDupFn: func(_ context.Context, a, b uuid.UUID) error {
			assert.Equal(t, hostID, a)
			assert.Equal(t, otherID, b)
			return nil
		},
	}
	svc := NewHostService(repo, slog.Default())

	hist, err := svc.GetHostIPHistory(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, hist, 1)

	conflicts, err := svc.GetHostMACConflicts(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)

	dups, err := svc.GetHostDuplicates(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, dups, 1)

	require.NoError(t, svc.DismissHostDuplicate(context.Background(), hostID, otherID))
}

func TestHostService_ResolveHostMACConflict_ReclassifiesTarget(t *testing.T) {
	hostID := uuid.New()
	newHostID := uuid.New()

	t.Run("same_host reclassifies incumbent", func(t *testing.T) {
		var reclassified uuid.UUID
		svc := NewHostService(&mockHostRepo{
			resolveConflictFn: func(_ context.Context, id uuid.UUID, mac, action string) (
				*db.ResolveMACConflictResult, error,
			) {
				assert.Equal(t, "aa:bb:cc:dd:ee:ff", mac)
				assert.Equal(t, db.MACConflictActionSameHost, action)
				return &db.ResolveMACConflictResult{Action: action, HostID: id}, nil
			},
			reclassifyFn: func(_ context.Context, id uuid.UUID) error {
				reclassified = id
				return nil
			},
		}, slog.Default())

		res, err := svc.ResolveHostMACConflict(
			context.Background(), hostID, "aa:bb:cc:dd:ee:ff", db.MACConflictActionSameHost)
		require.NoError(t, err)
		assert.Equal(t, hostID, res.HostID)
		assert.Equal(t, hostID, reclassified)
	})

	t.Run("new_host reclassifies created host and ignores reclassify error", func(t *testing.T) {
		var reclassified uuid.UUID
		svc := NewHostService(&mockHostRepo{
			resolveConflictFn: func(_ context.Context, id uuid.UUID, _, action string) (
				*db.ResolveMACConflictResult, error,
			) {
				return &db.ResolveMACConflictResult{Action: action, HostID: id, NewHostID: &newHostID}, nil
			},
			reclassifyFn: func(_ context.Context, id uuid.UUID) error {
				reclassified = id
				return fmt.Errorf("transient error")
			},
		}, slog.Default())

		res, err := svc.ResolveHostMACConflict(
			context.Background(), hostID, "11:22:33:44:55:66", db.MACConflictActionNewHost)
		require.NoError(t, err)
		require.NotNil(t, res.NewHostID)
		assert.Equal(t, newHostID, *res.NewHostID)
		assert.Equal(t, newHostID, reclassified)
	})

	t.Run("repo error propagates without reclassifying", func(t *testing.T) {
		reclassifyCalled := false
		svc := NewHostService(&mockHostRepo{
			resolveConflictFn: func(_ context.Context, _ uuid.UUID, _, _ string) (
				*db.ResolveMACConflictResult, error,
			) {
				return nil, errors.ErrNotFoundWithID("mac conflict", "11:22:33:44:55:66")
			},
			reclassifyFn: func(_ context.Context, _ uuid.UUID) error {
				reclassifyCalled = true
				return nil
			},
		}, slog.Default())

		_, err := svc.ResolveHostMACConflict(
			context.Background(), hostID, "11:22:33:44:55:66", db.MACConflictActionSameHost)
		require.Error(t, err)
		assert.False(t, reclassifyCalled)
	})
}

func TestHostService_MergeHosts_ReclassifiesTarget(t *testing.T) {
	targetID := uuid.New()
	sourceID := uuid.New()

	t.Run("success reclassifies target and ignores reclassify failure", func(t *testing.T) {
		var reclassified uuid.UUID
		svc := NewHostService(&mockHostRepo{
			mergeHostsFn: func(_ context.Context, target, source uuid.UUID) (*db.MergeHostResult, error) {
				return &db.MergeHostResult{TargetHostID: target, SourceHostID: source}, nil
			},
			reclassifyFn: func(_ context.Context, id uuid.UUID) error {
				reclassified = id
				return fmt.Errorf("best-effort failure")
			},
		}, slog.Default())

		res, err := svc.MergeHosts(context.Background(), targetID, sourceID)
		require.NoError(t, err)
		assert.Equal(t, targetID, res.TargetHostID)
		assert.Equal(t, targetID, reclassified)
	})

	t.Run("merge error propagates without reclassifying", func(t *testing.T) {
		reclassifyCalled := false
		svc := NewHostService(&mockHostRepo{
			mergeHostsFn: func(_ context.Context, _, _ uuid.UUID) (*db.MergeHostResult, error) {
				return nil, errors.ErrNotFoundWithID("host", sourceID.String())
			},
			reclassifyFn: func(_ context.Context, _ uuid.UUID) error {
				reclassifyCalled = true
				return nil
			},
		}, slog.Default())

		_, err := svc.MergeHosts(context.Background(), targetID, sourceID)
		require.Error(t, err)
		assert.False(t, reclassifyCalled)
	})
}
