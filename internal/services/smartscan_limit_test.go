package services

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// newBatchLimitService returns a service whose host repository lists n
// hosts that all need os_detection, counting the scans it creates.
func newBatchLimitService(n int, created *int) *SmartScanService {
	hosts := make([]*db.Host, n)
	for i := range hosts {
		hosts[i] = hostUp(fmt.Sprintf("10.0.%d.%d", i/250, i%250+1))
	}
	return &SmartScanService{
		hostRepo: &mockSmartHostRepo{
			listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
				return hosts, int64(len(hosts)), nil
			},
		},
		scanRepo: &mockSmartScanRepo{
			createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
				*created++
				return &db.Scan{ID: uuid.New()}, nil
			},
		},
		logger:         discardLogger(),
		hasOpenPortsFn: func(_ context.Context, _ uuid.UUID) (bool, error) { return false, nil },
		hasServicesFn:  func(_ context.Context, _ uuid.UUID) (bool, error) { return false, nil },
	}
}

func TestQueueBatch_LimitBounds(t *testing.T) {
	tests := []struct {
		name  string
		limit int
		want  int
	}{
		{"zero uses the default", 0, DefaultBatchLimit},
		{"negative uses the default", -1, DefaultBatchLimit},
		{"above the maximum is capped", MaxBatchLimit + 50, MaxBatchLimit},
		{"at the maximum", MaxBatchLimit, MaxBatchLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			created := 0
			svc := newBatchLimitService(MaxBatchLimit+100, &created)

			result, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: tt.limit})

			require.NoError(t, err)
			assert.Equal(t, tt.want, result.Queued)
			assert.Equal(t, tt.want, created)
		})
	}
}
