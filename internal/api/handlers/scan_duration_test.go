package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
)

// #1385: durations are numbers on the wire, not Go duration strings.
func TestScanHandler_ListScans_DurationMs(t *testing.T) {
	cases := []struct {
		name string
		took time.Duration
		want float64
	}{
		{"sub-second", 46932 * time.Microsecond, 46},
		{"seconds", 24199 * time.Millisecond, 24199},
		{"minutes", 3*time.Minute + 5*time.Second, 185000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, store, ctrl := newScanHandlerWithMock(t)
			defer ctrl.Finish()

			start := time.Now().UTC().Add(-time.Hour)
			end := start.Add(tc.took)
			store.EXPECT().ListScans(gomock.Any(), gomock.Any(), 0, gomock.Any()).Return(
				[]*db.Scan{{ID: uuid.New(), Status: "completed", StartedAt: &start, CompletedAt: &end}}, int64(1), nil)

			w := httptest.NewRecorder()
			h.ListScans(w, httptest.NewRequest(http.MethodGet, "/api/v1/scans", nil))

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			item := raw["data"].([]any)[0].(map[string]any)
			assert.Equal(t, tc.want, item["duration_ms"])
			assert.NotContains(t, item, "duration")
		})
	}
}

func TestScanHandler_ListScans_NoDurationUntilFinished(t *testing.T) {
	h, store, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()

	start := time.Now().UTC()
	store.EXPECT().ListScans(gomock.Any(), gomock.Any(), 0, gomock.Any()).Return(
		[]*db.Scan{{ID: uuid.New(), Status: "running", StartedAt: &start}}, int64(1), nil)

	w := httptest.NewRecorder()
	h.ListScans(w, httptest.NewRequest(http.MethodGet, "/api/v1/scans", nil))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.NotContains(t, raw["data"].([]any)[0].(map[string]any), "duration_ms")
}

func TestScanToExportJSON_CarriesDurationMs(t *testing.T) {
	ms := int64(1563)
	d := "1.563s"
	row := scanToExportJSON(&db.Scan{ID: uuid.New(), DurationStr: &d, DurationMs: &ms})
	b, err := json.Marshal(row)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(b, &raw))
	assert.Equal(t, float64(1563), raw["duration_ms"])
	assert.Equal(t, "1.563s", raw["duration"])

	csvRow := scanToCSVRow(&db.Scan{ID: uuid.New(), DurationMs: &ms})
	assert.Equal(t, "1563", csvRow[len(csvRow)-1])
}

func TestScanToCSVRow_NeutralizesFormulas(t *testing.T) {
	ports := "=1+1"
	row := scanToCSVRow(&db.Scan{ID: uuid.New(), Targets: []string{"=cmd", "10.0.0.1"}, PortsScanned: &ports})
	assert.Equal(t, "'=cmd;10.0.0.1", row[1])
	assert.Equal(t, "'=1+1", row[6])
}
