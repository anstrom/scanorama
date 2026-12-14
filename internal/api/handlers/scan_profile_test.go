package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
)

// postScan sends body to CreateScan and returns the recorder.
func postScan(t *testing.T, h *ScanHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scans", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.CreateScan(w, req)
	return w
}

func TestScanHandler_CreateScan_ProfileOnly(t *testing.T) {
	h, store, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	store.EXPECT().
		CreateScan(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			require.NotNil(t, in.ProfileID)
			assert.Equal(t, "linux-server", *in.ProfileID)
			assert.Empty(t, in.ScanType, "scan_type is left for the profile to fill")
			assert.Empty(t, in.Ports, "ports are left for the profile to fill")
			assert.False(t, in.OSDetectionSet, "os_detection was not sent")
			scan := makeScan(id, in.Name, "pending", "syn")
			scan.Ports = "T:22,80"
			scan.ProfileID = in.ProfileID
			return scan, nil
		})

	w := postScan(t, h, `{"name":"S","targets":["10.0.0.1"],"profile_id":"linux-server"}`)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "syn", raw["scan_type"])
	assert.Equal(t, "T:22,80", raw["ports"])
	assert.Equal(t, "linux-server", raw["profile_id"])
}

func TestScanHandler_CreateScan_ProfileWithOverrides(t *testing.T) {
	h, store, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()

	store.EXPECT().
		CreateScan(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			assert.Equal(t, "connect", in.ScanType)
			assert.Equal(t, "8080", in.Ports)
			assert.True(t, in.OSDetectionSet)
			assert.False(t, in.OSDetection, "an explicit false is passed through")
			return makeScan(uuid.New(), in.Name, "pending", in.ScanType), nil
		})

	w := postScan(t, h, `{"name":"S","targets":["10.0.0.1"],"profile_id":"linux-server",`+
		`"scan_type":"connect","ports":"8080","os_detection":false}`)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

func TestScanHandler_CreateScan_UnknownProfile(t *testing.T) {
	h, store, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()

	store.EXPECT().
		CreateScan(gomock.Any(), gomock.Any()).
		Return(nil, errors.NewScanError(errors.CodeNotFound, `profile "nope" not found`))

	w := postScan(t, h, `{"name":"S","targets":["10.0.0.1"],"profile_id":"nope"}`)

	assert.Equal(t, http.StatusNotFound, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Contains(t, raw["message"], "nope")
}

func TestScanHandler_CreateScan_NoProfileRequiresScanTypeAndPorts(t *testing.T) {
	cases := map[string]string{
		"no ports":     `{"name":"S","targets":["10.0.0.1"],"scan_type":"connect"}`,
		"no scan_type": `{"name":"S","targets":["10.0.0.1"],"ports":"80"}`,
		"empty profile_id is no profile": `{"name":"S","targets":["10.0.0.1"],"scan_type":"connect",` +
			`"profile_id":""}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, ctrl := newScanHandlerWithMock(t)
			defer ctrl.Finish()
			// No CreateScan expectation: the request must be rejected first.
			w := postScan(t, h, body)
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		})
	}
}

func TestScanHandler_CreateScan_ProfileOverrideStillValidated(t *testing.T) {
	h, _, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()

	w := postScan(t, h, `{"name":"S","targets":["10.0.0.1"],"profile_id":"linux-server","scan_type":"bogus"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = postScan(t, h, `{"name":"S","targets":["10.0.0.1"],"profile_id":"linux-server","ports":"99999"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestScanHandler_ExecuteScanAsync_AppliesProfileRunOptions(t *testing.T) {
	h, store, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	scan := makeScan(id, "S", "running", "syn")
	scan.RunOptions = &db.ScanRunOptions{Timing: "polite", Scripts: []string{"banner"}}

	got := make(chan *scanning.ScanConfig, 1)
	h.scanRunner = func(_ context.Context, cfg *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		got <- cfg
		return &scanning.ScanResult{}, nil
	}
	store.EXPECT().CompleteScan(gomock.Any(), id).Return(nil)

	h.executeScanAsync(id, scan)

	cfg := <-got
	assert.Equal(t, "syn", cfg.ScanType)
	assert.Equal(t, "polite", cfg.Timing)
	assert.Equal(t, []string{"banner"}, cfg.Scripts)
	assert.Equal(t, &id, cfg.ScanID)
}
