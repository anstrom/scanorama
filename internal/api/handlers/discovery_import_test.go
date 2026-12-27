package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/errors"
)

type mockDiscoveryImporter struct {
	importReportFn func(ctx context.Context, in discovery.ImportInput) (*db.DiscoveryJob, error)
}

func (m *mockDiscoveryImporter) ImportReport(
	ctx context.Context, in discovery.ImportInput,
) (*db.DiscoveryJob, error) {
	return m.importReportFn(ctx, in)
}

// importDiscovery sends body to POST /discovery/import on a handler that
// imports with fn.
func importDiscovery(
	t *testing.T, fn func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error), body string,
) *httptest.ResponseRecorder {
	t.Helper()
	h, _, ctrl := newDiscoveryHandlerMock(t)
	t.Cleanup(ctrl.Finish)
	if fn != nil {
		h.WithImporter(&mockDiscoveryImporter{importReportFn: fn})
	}
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/discovery/import", h.ImportDiscovery).Methods(http.MethodPost)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery/import", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

const discoveryImportBody = `{"network":"10.0.5.0/24","method":"arp","unprivileged":true,"partial":true,` +
	`"nmap_xml":"<nmaprun/>"}`

func neverImportsDiscovery(t *testing.T) func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
	return func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
		t.Error("nothing may be imported")
		return nil, nil
	}
}

func TestDiscoveryHandler_ImportDiscovery_ReturnsTheStoredRemoteJob(t *testing.T) {
	jobID, networkID := uuid.New(), uuid.New()
	_, ipnet, err := net.ParseCIDR("10.0.5.0/24")
	require.NoError(t, err)
	started := time.Now().Add(-time.Minute).UTC()
	completed := time.Now().UTC()
	var got discovery.ImportInput

	w := importDiscovery(t, func(_ context.Context, in discovery.ImportInput) (*db.DiscoveryJob, error) {
		got = in
		return &db.DiscoveryJob{
			ID: jobID, NetworkID: &networkID, Network: db.NetworkAddr{IPNet: *ipnet}, Method: "arp",
			Status: db.DiscoveryJobStatusCompleted, HostsDiscovered: 7, StartedAt: &started, CompletedAt: &completed,
			Unprivileged: true, Remote: true, HostsResponsive: 9,
		}, nil
	}, discoveryImportBody)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, discovery.ImportInput{
		Network: "10.0.5.0/24", Method: "arp", Unprivileged: true, Partial: true, Report: []byte("<nmaprun/>"),
	}, got)

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, jobID.String(), raw["id"])
	assert.Equal(t, networkID.String(), raw["network_id"])
	assert.Equal(t, []any{"10.0.5.0/24"}, raw["networks"])
	assert.Equal(t, "arp", raw["method"])
	assert.Equal(t, "completed", raw["status"])
	assert.Equal(t, true, raw["remote"])
	assert.Equal(t, true, raw["unprivileged"])
	assert.InDelta(t, 7, raw["hosts_found"], 0)
	assert.Equal(t, float64(9), raw["hosts_reported"])
	assert.Equal(t, float64(2), raw["hosts_skipped"])
	assert.InDelta(t, 100, raw["progress"], 0)
	assert.Contains(t, raw, "started_at")
	assert.Contains(t, raw, "completed_at")
}

// A job the server ran itself says so too: the key is always there.
func TestDiscoveryHandler_DiscoveryResponse_SaysWhenAJobIsNotRemote(t *testing.T) {
	h, _, ctrl := newDiscoveryHandlerMock(t)
	t.Cleanup(ctrl.Finish)

	body, err := json.Marshal(h.discoveryToResponse(buildDiscoveryJob(uuid.New(), "completed", time.Now())))
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(body, &raw))
	assert.Equal(t, false, raw["remote"])
	assert.NotContains(t, raw, "hosts_reported")
	assert.NotContains(t, raw, "hosts_skipped")
}

func TestDiscoveryHandler_ImportDiscovery_ZeroCounts(t *testing.T) {
	for _, reported := range []int{0, 2} {
		w := importDiscovery(t, func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
			return &db.DiscoveryJob{
				Remote: true, Status: db.DiscoveryJobStatusCompleted, HostsResponsive: reported,
			}, nil
		}, discoveryImportBody)

		require.Equal(t, http.StatusCreated, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, float64(reported), raw["hosts_reported"])
		assert.Equal(t, float64(0), raw["hosts_found"])
		assert.Equal(t, float64(reported), raw["hosts_skipped"])
	}
}

func TestDiscoveryHandler_ImportDiscovery_BadInput(t *testing.T) {
	for name, body := range map[string]string{
		"invalid JSON":  `{"network":`,
		"unknown field": `{"network":"10.0.5.0/24","method":"arp","nmap_xml":"<nmaprun/>","network_id":"x"}`,
		"no report":     `{"network":"10.0.5.0/24","method":"arp"}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := importDiscovery(t, neverImportsDiscovery(t), body)

			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		})
	}
}

func TestDiscoveryHandler_ImportDiscovery_ValidationErrorIs400(t *testing.T) {
	w := importDiscovery(t, func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
		return nil, errors.NewScanError(errors.CodeValidation, "the report is not nmap XML")
	}, discoveryImportBody)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "the report is not nmap XML", raw["message"])
}

func TestDiscoveryHandler_ImportDiscovery_RunningDiscoveryIs409(t *testing.T) {
	w := importDiscovery(t, func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
		return nil, fmt.Errorf("save job: %w", db.ErrDiscoveryAlreadyRunning)
	}, discoveryImportBody)

	require.Equal(t, http.StatusConflict, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Contains(t, raw["message"], "10.0.5.0/24 already has a discovery job running")
}

func TestDiscoveryHandler_ImportDiscovery_OtherConflictsAre409(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		says string
	}{
		"discovery disabled": {
			fmt.Errorf("network 10.0.5.0/24: %w", discovery.ErrNetworkDiscoveryDisabled),
			"network 10.0.5.0/24 has discovery disabled",
		},
		"stopped before its store": {
			fmt.Errorf("nothing of the sweep was stored: %w", discovery.ErrJobNotRunning),
			"the discovery was stopped before its results were stored",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := importDiscovery(t, func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
				return nil, tt.err
			}, discoveryImportBody)

			require.Equal(t, http.StatusConflict, w.Code)
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.Contains(t, raw["message"], tt.says)
		})
	}
}

func TestDiscoveryHandler_ImportDiscovery_StoreErrorIs500(t *testing.T) {
	w := importDiscovery(t, func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
		return nil, fmt.Errorf("connection refused")
	}, discoveryImportBody)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "connection refused")
}

func TestDiscoveryHandler_ImportDiscovery_HostErrors(t *testing.T) {
	for _, reason := range []error{discovery.ErrImportHostLookup, discovery.ErrImportHostWrite} {
		w := importDiscovery(t, func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
			return nil, stderrors.Join(reason, stderrors.New("pq: private outcome detail"))
		}, discoveryImportBody)

		require.Equal(t, http.StatusInternalServerError, w.Code)
		assert.NotContains(t, w.Body.String(), "pq:")
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, reason.Error(), raw["message"])
	}
}

func TestDiscoveryHandler_ImportDiscovery_ReportOverTheBodyLimitIs413(t *testing.T) {
	body := `{"network":"10.0.5.0/24","method":"arp","nmap_xml":"` +
		strings.Repeat("x", int(DefaultMaxRequestBodySize)) + `"}`

	w := importDiscovery(t, neverImportsDiscovery(t), body)

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

func TestDiscoveryHandler_ImportDiscovery_UnavailableWithoutAnImporter(t *testing.T) {
	w := importDiscovery(t, nil, discoveryImportBody)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestDiscoveryHandler_ImportDiscovery_UnavailableWithoutADatabaseIs503(t *testing.T) {
	w := importDiscovery(t, func(context.Context, discovery.ImportInput) (*db.DiscoveryJob, error) {
		return nil, discovery.ErrImportUnavailable
	}, discoveryImportBody)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// The engine that runs the server's discoveries stores the imported ones,
// and a server built without an engine imports nothing.
func TestDiscoveryHandler_WithEngine_ImportsWithTheEngine(t *testing.T) {
	h, _, ctrl := newDiscoveryHandlerMock(t)
	t.Cleanup(ctrl.Finish)

	h.WithEngine(nil)
	assert.Nil(t, h.importer)

	engine := discovery.NewEngine(nil)
	h.WithEngine(engine)
	assert.Same(t, engine, h.importer)
}
