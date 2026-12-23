package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/scanning"
)

// A scheduled scan must run its profile as an API scan would.
func TestProcessHostsViaQueue_AppliesProfileRunOptions(t *testing.T) {
	mgr, mock := newMockProfileManager(t)
	mock.ExpectQuery("SELECT").WithArgs("tuned").WillReturnRows(sqlmock.NewRows([]string{
		"id", "name", "description", "os_family", "os_pattern", "ports", "scan_type", "timing", "scripts",
		"options", "priority", "built_in", "created_at", "updated_at",
	}).AddRow(
		"tuned", "Tuned", "", pq.StringArray{}, pq.StringArray{}, "22,80", "syn", "polite",
		pq.StringArray{"http-title"}, []byte(`{"os_detection": true, "service_detection": true}`),
		0, false, time.Now(), time.Now(),
	))

	queue := scanning.NewScanQueue(1, 1)
	queue.Start(context.Background())
	t.Cleanup(queue.Stop)

	var got *scanning.ScanConfig
	s := NewScheduler(nil, nil, mgr).WithScanQueue(queue)
	s.scanRunner = func(_ context.Context, cfg *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		got = cfg
		return &scanning.ScanResult{}, nil
	}

	succeeded, failed := s.processHostsViaQueue(
		context.Background(), []*db.Host{hostWithIP("10.3.0.1")}, &ScanJobConfig{Name: "nightly", ProfileID: "tuned"})

	require.Equal(t, 1, succeeded)
	require.Zero(t, failed)
	require.NotNil(t, got)
	assert.Equal(t, []string{"http-title"}, got.Scripts)
	assert.True(t, got.ServiceDetection)
	assert.True(t, got.OSDetection)
	assert.Equal(t, "polite", got.Timing)
	assert.Equal(t, db.ScanSourceScheduled, got.Source)
	assert.GreaterOrEqual(t, got.TimeoutSec, timingToScanTimeout("polite"))
	assert.Nil(t, got.ScanID)
}
