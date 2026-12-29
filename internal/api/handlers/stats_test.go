package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/requestid"
	"github.com/anstrom/scanorama/internal/db"
)

// mockStatsStore is a StatsStore whose methods are function fields; a nil
// field returns the zero value, so a test sets only what it cares about.
type mockStatsStore struct {
	macCountsFn         func(context.Context) (int, int, error)
	hostsByStatusFn     func(ctx context.Context) (map[string]int, error)
	hostsByOSFamilyFn   func(ctx context.Context) ([]db.OSFamilyCount, error)
	topOpenPortsFn      func(ctx context.Context) ([]db.PortCount, error)
	staleHostCountFn    func(ctx context.Context) (int, error)
	avgScanDurationFn   func(ctx context.Context) (float64, error)
	knowledgeScoreFn    func(ctx context.Context) (db.KnowledgeScoreStats, error)
	hostsByDeviceTypeFn func(ctx context.Context) ([]db.DeviceTypeCount, error)
}

func (m *mockStatsStore) HostsByStatus(ctx context.Context) (map[string]int, error) {
	if m.hostsByStatusFn == nil {
		return nil, nil
	}
	return m.hostsByStatusFn(ctx)
}

func (m *mockStatsStore) HostsByOSFamily(ctx context.Context) ([]db.OSFamilyCount, error) {
	if m.hostsByOSFamilyFn == nil {
		return nil, nil
	}
	return m.hostsByOSFamilyFn(ctx)
}

func (m *mockStatsStore) TopOpenPorts(ctx context.Context) ([]db.PortCount, error) {
	if m.topOpenPortsFn == nil {
		return nil, nil
	}
	return m.topOpenPortsFn(ctx)
}

func (m *mockStatsStore) MACConflictCounts(ctx context.Context) (reports, hosts int, err error) {
	if m.macCountsFn == nil {
		return 0, 0, nil
	}
	return m.macCountsFn(ctx)
}

func (m *mockStatsStore) StaleHostCount(ctx context.Context) (int, error) {
	if m.staleHostCountFn == nil {
		return 0, nil
	}
	return m.staleHostCountFn(ctx)
}

func (m *mockStatsStore) AvgScanDurationSeconds(ctx context.Context) (float64, error) {
	if m.avgScanDurationFn == nil {
		return 0, nil
	}
	return m.avgScanDurationFn(ctx)
}

func (m *mockStatsStore) KnowledgeScoreStats(ctx context.Context) (db.KnowledgeScoreStats, error) {
	if m.knowledgeScoreFn == nil {
		return db.KnowledgeScoreStats{}, nil
	}
	return m.knowledgeScoreFn(ctx)
}

func (m *mockStatsStore) HostsByDeviceType(ctx context.Context) ([]db.DeviceTypeCount, error) {
	if m.hostsByDeviceTypeFn == nil {
		return nil, nil
	}
	return m.hostsByDeviceTypeFn(ctx)
}

// fullStatsStore returns a store with data for every aggregate.
func fullStatsStore() *mockStatsStore {
	return &mockStatsStore{
		macCountsFn: func(context.Context) (reports, hosts int, err error) { return 3, 2, nil },
		hostsByStatusFn: func(context.Context) (map[string]int, error) {
			return map[string]int{"up": 10, "down": 3}, nil
		},
		hostsByOSFamilyFn: func(context.Context) ([]db.OSFamilyCount, error) {
			return []db.OSFamilyCount{{Family: "Linux", Count: 8}, {Family: "Windows", Count: 5}}, nil
		},
		topOpenPortsFn: func(context.Context) ([]db.PortCount, error) {
			return []db.PortCount{{Port: 80, Count: 12}, {Port: 443, Count: 9}, {Port: 22, Count: 6}}, nil
		},
		staleHostCountFn:  func(context.Context) (int, error) { return 2, nil },
		avgScanDurationFn: func(context.Context) (float64, error) { return 45.5, nil },
		knowledgeScoreFn: func(context.Context) (db.KnowledgeScoreStats, error) {
			return db.KnowledgeScoreStats{Average: 60, Band0to25: 2, Band25to50: 3, Band50to75: 5, Band75to100: 4}, nil
		},
		hostsByDeviceTypeFn: func(context.Context) ([]db.DeviceTypeCount, error) {
			return []db.DeviceTypeCount{
				{DeviceType: "server", Count: 6}, {DeviceType: "unknown", Count: 4}, {DeviceType: "printer", Count: 1},
			}, nil
		},
	}
}

func getStatsSummary(t *testing.T, store StatsStore) *httptest.ResponseRecorder {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	req := httptest.NewRequest(http.MethodGet, "/stats/summary", http.NoBody)
	req = req.WithContext(requestid.NewContext(req.Context(), "test-id"))
	rr := httptest.NewRecorder()
	NewStatsHandler(store, logger).GetStatsSummary(rr, req)
	return rr
}

func TestStatsHandler_GetStatsSummary_Success(t *testing.T) {
	rr := getStatsSummary(t, fullStatsStore())

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "application/json", rr.Header().Get("Content-Type"))

	// Decode into a map so a missing or misspelled json tag fails the test.
	var raw map[string]any
	require.NoError(t, json.NewDecoder(rr.Body).Decode(&raw))

	assert.Equal(t, map[string]any{"up": 10.0, "down": 3.0}, raw["hosts_by_status"])
	assert.Equal(t, []any{
		map[string]any{"family": "Linux", "count": 8.0},
		map[string]any{"family": "Windows", "count": 5.0},
	}, raw["hosts_by_os_family"])
	assert.Equal(t, []any{
		map[string]any{"port": 80.0, "count": 12.0},
		map[string]any{"port": 443.0, "count": 9.0},
		map[string]any{"port": 22.0, "count": 6.0},
	}, raw["top_ports"])
	assert.EqualValues(t, 3, raw["pending_mac_conflicts"])
	assert.EqualValues(t, 2, raw["hosts_with_mac_conflicts"])
	assert.InDelta(t, 2, raw["stale_host_count"], 0)
	assert.InDelta(t, 45.5, raw["avg_scan_duration_s"], 0.001)
	assert.InDelta(t, 60, raw["avg_knowledge_score"], 0.001)
	assert.Equal(t, map[string]any{"0_25": 2.0, "25_50": 3.0, "50_75": 5.0, "75_100": 4.0},
		raw["knowledge_score_distribution"])
	assert.Equal(t, []any{
		map[string]any{"device_type": "server", "count": 6.0},
		map[string]any{"device_type": "unknown", "count": 4.0},
		map[string]any{"device_type": "printer", "count": 1.0},
	}, raw["hosts_by_device_type"])
}

// With nothing in the database the collections are [] and {}, never null.
func TestStatsHandler_GetStatsSummary_EmptyCollectionsAreNotNull(t *testing.T) {
	rr := getStatsSummary(t, &mockStatsStore{})

	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()
	assert.Contains(t, body, `"hosts_by_status":{}`)
	assert.Contains(t, body, `"hosts_by_os_family":[]`)
	assert.Contains(t, body, `"top_ports":[]`)
	assert.Contains(t, body, `"hosts_by_device_type":[]`)
	assert.Contains(t, body, `"pending_mac_conflicts":0`)
	assert.Contains(t, body, `"hosts_with_mac_conflicts":0`)
	assert.Contains(t, body, `"stale_host_count":0`)
	assert.Contains(t, body, `"avg_scan_duration_s":0`)
	assert.NotContains(t, body, "null")
}

func TestStatsHandler_GetStatsSummary_StoreErrors(t *testing.T) {
	errStore := errors.New("db error")
	tests := map[string]func(*mockStatsStore){
		"hosts by status": func(m *mockStatsStore) {
			m.hostsByStatusFn = func(context.Context) (map[string]int, error) { return nil, errStore }
		},
		"os families": func(m *mockStatsStore) {
			m.hostsByOSFamilyFn = func(context.Context) ([]db.OSFamilyCount, error) { return nil, errStore }
		},
		"top ports": func(m *mockStatsStore) {
			m.topOpenPortsFn = func(context.Context) ([]db.PortCount, error) { return nil, errStore }
		},
		"pending MAC conflicts": func(m *mockStatsStore) {
			m.macCountsFn = func(context.Context) (reports, hosts int, err error) { return 0, 0, errStore }
		},
		"stale hosts": func(m *mockStatsStore) {
			m.staleHostCountFn = func(context.Context) (int, error) { return 0, errStore }
		},
		"scan duration": func(m *mockStatsStore) {
			m.avgScanDurationFn = func(context.Context) (float64, error) { return 0, errStore }
		},
		"knowledge score": func(m *mockStatsStore) {
			m.knowledgeScoreFn = func(context.Context) (db.KnowledgeScoreStats, error) {
				return db.KnowledgeScoreStats{}, errStore
			}
		},
		"device types": func(m *mockStatsStore) {
			m.hostsByDeviceTypeFn = func(context.Context) ([]db.DeviceTypeCount, error) { return nil, errStore }
		},
	}
	for name, breakOne := range tests {
		t.Run(name, func(t *testing.T) {
			store := fullStatsStore()
			breakOne(store)

			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/stats/summary", http.NoBody)
			NewStatsHandler(store, logger).GetStatsSummary(rr, req)
			assert.Contains(t, logs.String(), errStore.Error())
			assert.NotContains(t, rr.Body.String(), errStore.Error())

			assert.Equal(t, http.StatusInternalServerError, rr.Code)
			assert.NotContains(t, rr.Body.String(), "hosts_by_status")
		})
	}
}

// The repository is what route setup passes in; it must satisfy the interface.
var _ StatsStore = (*db.StatsRepository)(nil)
