package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/services"
)

type mockOverviewServicer struct {
	addressMapFn  func(ctx context.Context, newSince time.Time) (*services.AddressMap, error)
	hostChangesFn func(ctx context.Context, since time.Time, limit int) (*services.HostChanges, error)
}

func (m *mockOverviewServicer) AddressMap(ctx context.Context, newSince time.Time) (*services.AddressMap, error) {
	return m.addressMapFn(ctx, newSince)
}

func (m *mockOverviewServicer) HostChanges(
	ctx context.Context, since time.Time, limit int,
) (*services.HostChanges, error) {
	return m.hostChangesFn(ctx, since, limit)
}

var overviewTestNow = time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)

func newTestOverviewHandler(svc OverviewServicer) *OverviewHandler {
	h := NewOverviewHandler(svc, createTestLogger())
	h.now = func() time.Time { return overviewTestNow }
	return h
}

func TestOverviewHandler_GetAddressMap(t *testing.T) {
	hostID := uuid.New()
	h := newTestOverviewHandler(&mockOverviewServicer{
		addressMapFn: func(_ context.Context, newSince time.Time) (*services.AddressMap, error) {
			assert.Equal(t, overviewTestNow.AddDate(0, 0, -7), newSince)
			return &services.AddressMap{
				NewSince: newSince,
				Totals:   services.AddressTotals{Answered: 3, NoAnswer: 1},
				Networks: []services.AddressMapNetwork{{
					Name: "Office", CIDR: "10.0.0.0/24", CellPrefix: 32, CellCount: 256,
					Cells: []services.AddressCell{
						{Offset: 4, Address: "10.0.0.4", State: services.AddressNew, HostID: &hostID, Hosts: 1},
					},
					Excluded: []services.ExcludedCells{},
				}},
			}, nil
		},
	})
	w := httptest.NewRecorder()
	h.GetAddressMap(w, httptest.NewRequest(http.MethodGet, "/api/v1/networks/address-map", http.NoBody))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "2026-12-16T08:00:00Z", raw["new_since"])
	assert.EqualValues(t, 0, raw["hosts_outside"])
	assert.EqualValues(t, 1, raw["totals"].(map[string]any)["no_answer"])
	network := raw["networks"].([]any)[0].(map[string]any)
	assert.EqualValues(t, 256, network["cell_count"])
	assert.EqualValues(t, 32, network["cell_prefix"])
	assert.Equal(t, []any{}, network["excluded"])
	assert.NotContains(t, network, "discovery_started_at")
	cell := network["cells"].([]any)[0].(map[string]any)
	assert.Equal(t, "new", cell["state"])
	assert.Equal(t, hostID.String(), cell["host_id"])
	assert.NotContains(t, cell, "name")
}

func TestOverviewHandler_GetAddressMap_Error(t *testing.T) {
	h := newTestOverviewHandler(&mockOverviewServicer{
		addressMapFn: func(context.Context, time.Time) (*services.AddressMap, error) { return nil, errors.New("boom") },
	})
	w := httptest.NewRecorder()
	h.GetAddressMap(w, httptest.NewRequest(http.MethodGet, "/api/v1/networks/address-map", http.NoBody))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestOverviewHandler_ListHostChanges(t *testing.T) {
	week := overviewTestNow.AddDate(0, 0, -7)
	for _, tc := range []struct {
		name, query string
		wantSince   time.Time
		wantLimit   int
	}{
		{"defaults", "", week, 50},
		{"limit is capped", "?limit=5000", week, 200},
		{"since and limit", "?since=2026-12-20T10:00:00Z&limit=7", time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestOverviewHandler(&mockOverviewServicer{
				hostChangesFn: func(_ context.Context, since time.Time, limit int) (*services.HostChanges, error) {
					assert.True(t, tc.wantSince.Equal(since), "since = %s", since)
					assert.Equal(t, tc.wantLimit, limit)
					return &services.HostChanges{
						Since: since, NewCount: 2,
						Changes: []services.HostChange{{Change: "new", At: since, IPAddress: "10.0.0.4"}},
					}, nil
				},
			})
			w := httptest.NewRecorder()
			h.ListHostChanges(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/changes"+tc.query, http.NoBody))

			require.Equal(t, http.StatusOK, w.Code)
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.EqualValues(t, 2, raw["new_count"])
			assert.EqualValues(t, 0, raw["gone_count"])
			assert.EqualValues(t, 0, raw["returned_count"])
			change := raw["changes"].([]any)[0].(map[string]any)
			assert.Equal(t, "10.0.0.4", change["ip_address"])
			assert.NotContains(t, change, "away_since")
		})
	}
}

func TestOverviewHandler_ListHostChanges_BadInput(t *testing.T) {
	h := newTestOverviewHandler(&mockOverviewServicer{})
	for _, query := range []string{"?limit=0", "?limit=x", "?since=yesterday"} {
		w := httptest.NewRecorder()
		h.ListHostChanges(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/changes"+query, http.NoBody))
		assert.Equal(t, http.StatusBadRequest, w.Code, query)
	}
}

func TestOverviewHandler_ListHostChanges_Error(t *testing.T) {
	h := newTestOverviewHandler(&mockOverviewServicer{
		hostChangesFn: func(context.Context, time.Time, int) (*services.HostChanges, error) {
			return nil, errors.New("boom")
		},
	})
	w := httptest.NewRecorder()
	h.ListHostChanges(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/changes", http.NoBody))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
