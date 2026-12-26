package services

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestSmartBatchScheduledExclusion(t *testing.T) {
	host := hostUp("192.0.2.216")
	host.ExcludeScheduledScans = true
	svc := newTestService(false, false)
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return host, nil },
		batchSkipsFn: func(f db.HostFilters) ([]db.BatchSkip, error) {
			assert.True(t, f.ScheduledScan)
			return []db.BatchSkip{{HostID: host.ID}}, nil
		},
		listHostsFn: func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			assert.Equal(t, []uuid.UUID{host.ID}, f.ExcludeIDs, "apply the exclusion before limiting the batch")
			return []*db.Host{}, 0, nil
		},
	}
	svc.scanRepo = &mockSmartScanRepo{
		createScanFn: func(context.Context, db.CreateScanInput) (*db.Scan, error) {
			return &db.Scan{ID: uuid.New()}, nil
		},
	}

	ctx := context.Background()
	_, err := svc.QueueBatch(ctx, BatchFilter{Source: db.ScanSourceScheduled})
	require.NoError(t, err)
	filter := BatchFilter{HostIDs: []uuid.UUID{host.ID}, Source: db.ScanSourceScheduled}
	result, err := svc.QueueBatch(ctx, filter)
	require.NoError(t, err)
	assert.Zero(t, result.Queued)
	assert.Equal(t, 1, result.Excluded)
	require.Len(t, result.Details, 1)
	assert.Equal(t, reasonScheduledSkip, result.Details[0].Reason)

	filter.Source = db.ScanSourceAPI
	result, err = svc.QueueBatch(ctx, filter)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Queued)
	assert.Zero(t, result.Excluded)
}
