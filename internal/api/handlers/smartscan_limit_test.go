package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/services"
)

func TestSmartScan_TriggerBatch_RejectsLimitOutOfRange(t *testing.T) {
	for _, limit := range []int{0, -1, services.MaxBatchLimit + 1} {
		body, err := json.Marshal(map[string]any{"limit": limit})
		require.NoError(t, err)
		// The mock has no queueBatchFn: reaching the service would panic.
		w := routeSmartScan(newSmartScanHandler(&mockSmartScanServicer{}),
			"POST", "/api/v1/smart-scan/trigger-batch", body)

		assert.Equal(t, http.StatusBadRequest, w.Code, "limit %d", limit)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Contains(t, raw["message"], "limit must be between 1 and 500", "limit %d", limit)
	}
}

func TestSmartScan_TriggerBatch_LimitPassedThrough(t *testing.T) {
	for _, limit := range []int{1, services.MaxBatchLimit} {
		var got int
		svc := &mockSmartScanServicer{
			queueBatchFn: func(_ context.Context, f services.BatchFilter) (*services.BatchResult, error) {
				got = f.Limit
				return &services.BatchResult{Details: []services.BatchDetailEntry{}}, nil
			},
		}
		body, err := json.Marshal(map[string]any{"limit": limit})
		require.NoError(t, err)

		w := routeSmartScan(newSmartScanHandler(svc), "POST", "/api/v1/smart-scan/trigger-batch", body)

		assert.Equal(t, http.StatusAccepted, w.Code, "limit %d", limit)
		assert.Equal(t, limit, got)
	}
}

func TestSmartScan_TriggerBatch_MissingLimitUsesDefault(t *testing.T) {
	var got int
	svc := &mockSmartScanServicer{
		queueBatchFn: func(_ context.Context, f services.BatchFilter) (*services.BatchResult, error) {
			got = f.Limit
			return &services.BatchResult{Details: []services.BatchDetailEntry{}}, nil
		},
	}
	body, err := json.Marshal(map[string]any{"network_cidr": "10.0.0.0/24"})
	require.NoError(t, err)

	w := routeSmartScan(newSmartScanHandler(svc), "POST", "/api/v1/smart-scan/trigger-batch", body)

	assert.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, services.DefaultBatchLimit, got)
}
