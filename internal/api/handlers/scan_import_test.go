package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

type mockScanImporter struct {
	importScanFn     func(ctx context.Context, input services.ImportScanInput) (*db.Scan, error)
	importSnapshotFn func(ctx context.Context) (string, error)
}

func (m *mockScanImporter) ImportSnapshot(ctx context.Context) (string, error) {
	return m.importSnapshotFn(ctx)
}

func (m *mockScanImporter) ImportScan(ctx context.Context, input services.ImportScanInput) (*db.Scan, error) {
	return m.importScanFn(ctx, input)
}

// importScan sends body to POST /scans/import on a handler that imports with fn.
func importScan(t *testing.T, fn func(context.Context, services.ImportScanInput) (*db.Scan, error),
	body string) *httptest.ResponseRecorder {
	t.Helper()
	h, _, ctrl := newScanHandlerWithMock(t)
	t.Cleanup(ctrl.Finish)
	if fn != nil {
		h.SetScanImporter(&mockScanImporter{importScanFn: fn})
	}
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/scans/import", h.ImportScan).Methods(http.MethodPost)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/scans/import", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

const importBody = `{"name":"Remote scan from laptop","targets":["10.0.5.0/24"],"scan_type":"syn",` +
	`"ports":"22,80","os_detection":true,"nmap_xml":"<nmaprun/>","snapshot":"731:740:735"}`

func TestScanHandler_ImportScan_ReturnsTheRunningRemoteScan(t *testing.T) {
	scanID := uuid.New()
	source := db.ScanSourceRemote
	var got services.ImportScanInput

	w := importScan(t, func(_ context.Context, input services.ImportScanInput) (*db.Scan, error) {
		got = input
		return &db.Scan{
			ID: scanID, Name: input.Name, Targets: input.Targets, ScanType: input.ScanType, Ports: input.Ports,
			Status: "running", Source: &source,
		}, nil
	}, importBody)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, services.ImportScanInput{
		Name: "Remote scan from laptop", Targets: []string{"10.0.5.0/24"}, ScanType: "syn", Ports: "22,80",
		OSDetection: true, Report: []byte("<nmaprun/>"), Snapshot: "731:740:735",
	}, got)

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, scanID.String(), raw["id"])
	assert.Equal(t, "running", raw["status"])
	assert.Equal(t, "remote", raw["source"])
	assert.Equal(t, "syn", raw["scan_type"])
	assert.Equal(t, []any{"10.0.5.0/24"}, raw["targets"])
}

func TestScanHandler_ImportScan_BadInput(t *testing.T) {
	neverImports := func(context.Context, services.ImportScanInput) (*db.Scan, error) {
		t.Error("nothing may be imported")
		return nil, nil
	}
	for name, body := range map[string]string{
		"invalid JSON":  `{"targets":`,
		"unknown field": `{"targets":["10.0.5.1"],"scan_type":"syn","nmap_xml":"<nmaprun/>","profile":"x"}`,
		"no report":     `{"targets":["10.0.5.1"],"scan_type":"syn"}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := importScan(t, neverImports, body)

			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		})
	}
}

func TestScanHandler_ImportScan_ValidationErrorIs400(t *testing.T) {
	w := importScan(t, func(context.Context, services.ImportScanInput) (*db.Scan, error) {
		return nil, errors.NewScanError(errors.CodeValidation, "the report is not nmap XML")
	}, importBody)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "the report is not nmap XML", raw["message"])
}

func TestScanHandler_ImportScan_ServiceErrorIs500(t *testing.T) {
	w := importScan(t, func(context.Context, services.ImportScanInput) (*db.Scan, error) {
		return nil, fmt.Errorf("connection refused")
	}, importBody)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestScanHandler_ImportScan_ReportOverTheBodyLimitIs413(t *testing.T) {
	body := `{"targets":["10.0.5.1"],"scan_type":"syn","nmap_xml":"` +
		strings.Repeat("x", int(DefaultMaxRequestBodySize)) + `"}`

	w := importScan(t, func(context.Context, services.ImportScanInput) (*db.Scan, error) {
		t.Error("nothing may be imported")
		return nil, nil
	}, body)

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

func TestScanHandler_ImportScan_UnavailableWithoutAnImporter(t *testing.T) {
	w := importScan(t, nil, importBody)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestScanHandler_ImportScan_UnavailableServiceIs503(t *testing.T) {
	w := importScan(t, func(context.Context, services.ImportScanInput) (*db.Scan, error) {
		return nil, fmt.Errorf("import: %w", services.ErrScanImportUnavailable)
	}, importBody)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// A large report over a slow link takes longer to arrive than the server's
// read and write timeouts give a request; the import allows itself more.
func TestScanHandler_ImportScan_TakesAReportSlowerThanTheServerTimeouts(t *testing.T) {
	const serverTimeout = 100 * time.Millisecond
	h, _, ctrl := newScanHandlerWithMock(t)
	t.Cleanup(ctrl.Finish)
	h.SetScanImporter(&mockScanImporter{
		importScanFn: func(_ context.Context, input services.ImportScanInput) (*db.Scan, error) {
			return &db.Scan{ID: uuid.New(), Name: input.Name, Status: "running"}, nil
		},
	})
	server := httptest.NewUnstartedServer(http.HandlerFunc(h.ImportScan))
	server.Config.ReadTimeout = serverTimeout
	server.Config.WriteTimeout = serverTimeout
	server.Start()
	t.Cleanup(server.Close)

	body, send := io.Pipe()
	go func() {
		half := len(importBody) / 2
		_, _ = io.WriteString(send, importBody[:half])
		time.Sleep(3 * serverTimeout)
		_, _ = io.WriteString(send, importBody[half:])
		_ = send.Close()
	}()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL, body)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := server.Client().Do(req)

	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	assert.Equal(t, http.StatusCreated, resp.StatusCode)
}

// importSnapshot asks GET /scans/import/snapshot of a handler whose importer
// answers with fn; nil leaves the handler without an importer.
func importSnapshot(t *testing.T, fn func(context.Context) (string, error)) *httptest.ResponseRecorder {
	t.Helper()
	h, _, ctrl := newScanHandlerWithMock(t)
	t.Cleanup(ctrl.Finish)
	if fn != nil {
		h.SetScanImporter(&mockScanImporter{importSnapshotFn: fn})
	}
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/scans/import/snapshot", h.GetScanImportSnapshot).Methods(http.MethodGet)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scans/import/snapshot", http.NoBody))
	return w
}

func TestScanHandler_GetScanImportSnapshot_ReturnsTheSnapshot(t *testing.T) {
	w := importSnapshot(t, func(context.Context) (string, error) { return "731:740:735", nil })

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, map[string]any{"snapshot": "731:740:735"}, raw)
}

func TestScanHandler_GetScanImportSnapshot_ServiceErrorIs500(t *testing.T) {
	w := importSnapshot(t, func(context.Context) (string, error) {
		return "", fmt.Errorf("pq: connection to 10.0.0.5 refused")
	})

	require.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "10.0.0.5", "the database's error stays in the log")
}

func TestScanHandler_GetScanImportSnapshot_UnavailableWithoutAnImporter(t *testing.T) {
	w := importSnapshot(t, nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestScanHandler_GetScanImportSnapshot_UnavailableServiceIs503(t *testing.T) {
	w := importSnapshot(t, func(context.Context) (string, error) {
		return "", services.ErrScanImportUnavailable
	})

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// A report without the snapshot of before its scan is the service's to
// refuse: it names what is missing.
func TestScanHandler_ImportScan_MissingSnapshotIs400(t *testing.T) {
	var got services.ImportScanInput
	w := importScan(t, func(_ context.Context, input services.ImportScanInput) (*db.Scan, error) {
		got = input
		return nil, errors.NewScanError(errors.CodeValidation, "the scan snapshot is missing")
	}, `{"targets":["10.0.5.1"],"scan_type":"syn","nmap_xml":"<nmaprun/>"}`)

	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, got.Snapshot)
	assert.Contains(t, w.Body.String(), "the scan snapshot is missing")
}
