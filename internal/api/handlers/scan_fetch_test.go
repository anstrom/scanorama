package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScanHandler_ListScans_EmptyDatabase tests listing scans with no data
func TestScanHandler_ListScans_EmptyDatabase(t *testing.T) {
	handler, _, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	req := httptest.NewRequest("GET", "/api/v1/scans", http.NoBody)
	w := httptest.NewRecorder()

	handler.ListScans(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response struct {
		Data []ScanResponse `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)

	// May have data from previous tests, but should not error
	assert.NotNil(t, response.Data)
}

// TestScanHandler_ListScans_WithPagination tests pagination parameters
func TestScanHandler_ListScans_WithPagination(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create multiple test scans
	scanNames := make([]string, 5)
	for i := 0; i < 5; i++ {
		scanNames[i] = generateUniqueScanName()
		_, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
			Name:     scanNames[i],
			Targets:  []string{fmt.Sprintf("192.168.%d.0/24", i)},
			ScanType: "connect",
		})
		require.NoError(t, err)
	}

	tests := []struct {
		name         string
		queryParams  string
		expectedCode int
		minResults   int
		maxResults   int
	}{
		{
			name:         "default pagination",
			queryParams:  "",
			expectedCode: http.StatusOK,
			minResults:   5,
			maxResults:   100,
		},
		{
			name:         "page size 2",
			queryParams:  "?page_size=2",
			expectedCode: http.StatusOK,
			minResults:   2,
			maxResults:   2,
		},
		{
			name:         "page size 3 offset 2",
			queryParams:  "?page_size=3&offset=2",
			expectedCode: http.StatusOK,
			minResults:   3,
			maxResults:   3,
		},
		{
			name:         "large page size",
			queryParams:  "?page_size=100",
			expectedCode: http.StatusOK,
			minResults:   5,
			maxResults:   100,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/scans"+tt.queryParams, http.NoBody)
			w := httptest.NewRecorder()

			handler.ListScans(w, req)

			assert.Equal(t, tt.expectedCode, w.Code)

			if w.Code == http.StatusOK {
				var response struct {
					Data []ScanResponse `json:"data"`
				}
				err := json.Unmarshal(w.Body.Bytes(), &response)
				require.NoError(t, err)

				assert.GreaterOrEqual(t, len(response.Data), tt.minResults)
				assert.LessOrEqual(t, len(response.Data), tt.maxResults)
			}
		})
	}
}

// TestScanHandler_ListScans_WithFilters tests filtering by status and scan type
func TestScanHandler_ListScans_WithFilters(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create scans with different statuses and types
	testScans := []struct {
		name     string
		status   string
		scanType string
	}{
		{generateUniqueScanName(), "pending", "connect"},
		{generateUniqueScanName(), "running", "syn"},
		{generateUniqueScanName(), "completed", "connect"},
		{generateUniqueScanName(), "failed", "syn"},
	}

	for _, ts := range testScans {
		_, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
			Name:     ts.name,
			Targets:  []string{"192.168.1.0/24"},
			ScanType: ts.scanType,
		})
		require.NoError(t, err)
	}

	tests := []struct {
		name         string
		queryParams  string
		expectedCode int
		checkFunc    func(*testing.T, []ScanResponse)
	}{
		{
			name:         "filter by status pending",
			queryParams:  "?status=pending",
			expectedCode: http.StatusOK,
			checkFunc: func(t *testing.T, scans []ScanResponse) {
				for _, scan := range scans {
					if scan.Name == testScans[0].name {
						assert.Equal(t, "pending", scan.Status)
					}
				}
			},
		},
		{
			name:         "filter by scan type syn",
			queryParams:  "?scan_type=syn",
			expectedCode: http.StatusOK,
			checkFunc: func(t *testing.T, scans []ScanResponse) {
				for _, scan := range scans {
					if scan.Name == testScans[1].name || scan.Name == testScans[3].name {
						assert.Equal(t, "syn", scan.ScanType)
					}
				}
			},
		},
		{
			name:         "filter by multiple params",
			queryParams:  "?status=completed&scan_type=connect",
			expectedCode: http.StatusOK,
			checkFunc: func(t *testing.T, scans []ScanResponse) {
				for _, scan := range scans {
					if scan.Name == testScans[2].name {
						assert.Equal(t, "completed", scan.Status)
						assert.Equal(t, "connect", scan.ScanType)
					}
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/scans"+tt.queryParams, http.NoBody)
			w := httptest.NewRecorder()

			handler.ListScans(w, req)

			assert.Equal(t, tt.expectedCode, w.Code)

			if w.Code == http.StatusOK {
				var response struct {
					Data []ScanResponse `json:"data"`
				}
				err := json.Unmarshal(w.Body.Bytes(), &response)
				require.NoError(t, err)

				if tt.checkFunc != nil {
					tt.checkFunc(t, response.Data)
				}
			}
		})
	}
}

// TestScanHandler_ListScans_InvalidPagination tests invalid pagination parameters
func TestScanHandler_ListScans_InvalidPagination(t *testing.T) {
	handler, _, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	tests := []struct {
		name         string
		queryParams  string
		expectedCode int
	}{
		{
			name:         "invalid page size type",
			queryParams:  "?page_size=invalid",
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "invalid page type",
			queryParams:  "?page=invalid",
			expectedCode: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/scans"+tt.queryParams, http.NoBody)
			w := httptest.NewRecorder()

			handler.ListScans(w, req)

			assert.Equal(t, tt.expectedCode, w.Code)
		})
	}
}

// TestScanHandler_GetScanResults_NonExistentScan tests getting results for non-existent scan
func TestScanHandler_GetScanResults_NonExistentScan(t *testing.T) {
	handler, _, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	nonExistentID := uuid.New()
	req := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/scans/%s/results", nonExistentID), http.NoBody)
	w := httptest.NewRecorder()

	req = mux.SetURLVars(req, map[string]string{"id": nonExistentID.String()})

	handler.GetScanResults(w, req)

	// GetScanResults now returns 404 for non-existent scans (bug #12 fix)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestScanHandler_GetScanResults_WithPagination tests pagination of scan results
func TestScanHandler_GetScanResults_PagesOpenPorts(t *testing.T) {
	h, database, cleanup := setupScanHandlerTest(t)
	if h == nil {
		return
	}
	t.Cleanup(cleanup)
	ctx := context.Background()
	job, host := uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO scan_jobs (id) VALUES ($1)`, job)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, `DELETE FROM scan_jobs WHERE id = $1`, job) })
	ip := "2001:db8:" + host.String()[:4] + ":" + host.String()[4:8] + "::1"
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address) VALUES ($1, $2)`, host, ip)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, host) })
	_, err = database.ExecContext(ctx, `
		INSERT INTO port_scans (job_id, host_id, port, state)
		SELECT $1, $2, port, CASE WHEN port > 100 THEN 'open' ELSE 'closed' END
		FROM generate_series(1, 103) AS port`, job, host)
	require.NoError(t, err)
	for page, want := range [][]int{{101, 102}, {103}} {
		url := fmt.Sprintf("/api/v1/scans/%s/results?state=open&page_size=2&page=%d", job, page+1)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, url, http.NoBody)
		req = mux.SetURLVars(req, map[string]string{"id": job.String()})
		h.GetScanResults(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var got ScanResultsResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.EqualValues(t, 3, got.Pagination.TotalItems)
		assert.Equal(t, 103, got.TotalPorts)
		assert.Equal(t, 103, got.Summary.TotalPorts)
		var ports []int
		for _, result := range got.Results {
			ports = append(ports, result.Port)
			assert.Equal(t, "open", result.State)
		}
		assert.Equal(t, want, ports)
	}
}

func TestScanHandler_GetScanResults_RejectsInvalidState(t *testing.T) {
	h := NewScanHandler(nilScanServicer{}, createTestLogger(), metrics.NewRegistry())
	id := uuid.New().String()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scans/"+id+"/results?state=invalid", http.NoBody)
	w := httptest.NewRecorder()
	h.GetScanResults(w, mux.SetURLVars(req, map[string]string{"id": id}))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "port state")
}

func TestScanHandler_GetScanResults_WithPagination(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create a scan
	scanName := generateUniqueScanName()
	scan, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
		Name:     scanName,
		Targets:  []string{"192.168.1.0/24"},
		ScanType: "connect",
	})
	require.NoError(t, err)

	tests := []struct {
		name         string
		queryParams  string
		expectedCode int
	}{
		{
			name:         "default pagination",
			queryParams:  "",
			expectedCode: http.StatusOK,
		},
		{
			name:         "page size 5",
			queryParams:  "?page_size=5",
			expectedCode: http.StatusOK,
		},
		{
			name:         "with offset",
			queryParams:  "?page_size=5&offset=5",
			expectedCode: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := fmt.Sprintf("/api/v1/scans/%s/results%s", scan.ID, tt.queryParams)
			req := httptest.NewRequest("GET", url, http.NoBody)
			w := httptest.NewRecorder()

			req = mux.SetURLVars(req, map[string]string{"id": scan.ID.String()})

			handler.GetScanResults(w, req)

			assert.Equal(t, tt.expectedCode, w.Code)

			if w.Code == http.StatusOK {
				var response ScanResultsResponse
				err := json.Unmarshal(w.Body.Bytes(), &response)
				require.NoError(t, err)
				assert.Equal(t, scan.ID, response.ScanID)
			}
		})
	}
}

// TestScanHandler_GetScanResults_InvalidUUIDFormat tests invalid UUID format
func TestScanHandler_GetScanResults_InvalidUUIDFormat(t *testing.T) {
	handler, _, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	req := httptest.NewRequest("GET", "/api/v1/scans/invalid-uuid/results", http.NoBody)
	w := httptest.NewRecorder()

	req = mux.SetURLVars(req, map[string]string{"id": "invalid-uuid"})

	handler.GetScanResults(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestScanHandler_GetScanResults_EmptyResults tests scan with no results
func TestScanHandler_GetScanResults_EmptyResults(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create a scan without results
	scanName := generateUniqueScanName()
	scan, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
		Name:     scanName,
		Targets:  []string{"192.168.1.0/24"},
		ScanType: "connect",
	})
	require.NoError(t, err)

	req := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/scans/%s/results", scan.ID), http.NoBody)
	w := httptest.NewRecorder()

	req = mux.SetURLVars(req, map[string]string{"id": scan.ID.String()})

	handler.GetScanResults(w, req)

	// Should succeed but with empty/zero results
	if w.Code == http.StatusOK {
		var response ScanResultsResponse
		err = json.Unmarshal(w.Body.Bytes(), &response)
		require.NoError(t, err)

		assert.Equal(t, scan.ID, response.ScanID)
		assert.NotZero(t, response.GeneratedAt)
	}
}

// TestScanHandler_GetScan_ValidID tests retrieving a single scan by ID
func TestScanHandler_GetScan_ValidID(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create a test scan
	scanName := generateUniqueScanName()
	scan, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
		Name:        scanName,
		Description: "Test scan description",
		Targets:     []string{generateUniqueCIDR(40)},
		ScanType:    "connect",
		Ports:       "22,80,443",
	})
	require.NoError(t, err)

	req := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/scans/%s", scan.ID), http.NoBody)
	w := httptest.NewRecorder()

	req = mux.SetURLVars(req, map[string]string{"id": scan.ID.String()})

	handler.GetScan(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response ScanResponse
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)

	assert.Equal(t, scan.ID, response.ID)
	assert.Equal(t, scanName, response.Name)
	assert.Equal(t, "Test scan description", response.Description)
	assert.Equal(t, "connect", response.ScanType)
	// Note: scanToResponse currently returns empty Targets and doesn't populate Ports
	// These fields are placeholders in the current handler implementation
}

// TestScanHandler_GetScan_NonExistent tests getting a non-existent scan
func TestScanHandler_GetScan_NonExistent(t *testing.T) {
	handler, _, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	nonExistentID := uuid.New()
	req := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/scans/%s", nonExistentID), http.NoBody)
	w := httptest.NewRecorder()

	req = mux.SetURLVars(req, map[string]string{"id": nonExistentID.String()})

	handler.GetScan(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestScanHandler_ListScans_SortOrder tests that scans are returned in consistent order
func TestScanHandler_ListScans_SortOrder(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create scans with different timestamps
	scanNames := make([]string, 3)
	for i := 0; i < 3; i++ {
		scanNames[i] = generateUniqueScanName()
		_, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
			Name:     scanNames[i],
			Targets:  []string{"192.168.1.0/24"},
			ScanType: "connect",
		})
		require.NoError(t, err)
	}

	req := httptest.NewRequest("GET", "/api/v1/scans", http.NoBody)
	w := httptest.NewRecorder()

	handler.ListScans(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response struct {
		Data []ScanResponse `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)

	// Verify we got results
	assert.Greater(t, len(response.Data), 0)
}

// TestScanHandler_GetScanResults_ResponseStructure tests the response structure
func TestScanHandler_GetScanResults_ResponseStructure(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create a scan
	scanName := generateUniqueScanName()
	scan, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
		Name:     scanName,
		Targets:  []string{"192.168.1.0/24"},
		ScanType: "connect",
	})
	require.NoError(t, err)

	req := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/scans/%s/results", scan.ID), http.NoBody)
	w := httptest.NewRecorder()

	req = mux.SetURLVars(req, map[string]string{"id": scan.ID.String()})

	handler.GetScanResults(w, req)

	if w.Code == http.StatusOK {
		var response ScanResultsResponse
		err = json.Unmarshal(w.Body.Bytes(), &response)
		require.NoError(t, err)

		assert.Equal(t, scan.ID, response.ScanID)
		assert.NotZero(t, response.GeneratedAt)
		assert.NotNil(t, response.Results)
		assert.NotNil(t, response.Summary)
	}
}

// TestScanHandler_ListScans_ResponseFields tests that all expected fields are present
func TestScanHandler_ListScans_ResponseFields(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create a scan with all optional fields
	scanName := generateUniqueScanName()
	profileID := "linux-server"

	_, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
		Name:        scanName,
		Description: "Full test scan",
		Targets:     []string{"192.168.1.0/24", "10.0.0.0/24"},
		ScanType:    "comprehensive",
		Ports:       "1-65535",
		ProfileID:   &profileID,
	})
	require.NoError(t, err)

	req := httptest.NewRequest("GET", "/api/v1/scans", http.NoBody)
	w := httptest.NewRecorder()

	handler.ListScans(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response struct {
		Data []ScanResponse `json:"data"`
	}
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)

	if len(response.Data) > 0 {
		scan := response.Data[0]
		assert.NotEqual(t, uuid.Nil, scan.ID)
		assert.NotEmpty(t, scan.Name)
		assert.NotEmpty(t, scan.ScanType)
		assert.NotEmpty(t, scan.Status)
		assert.NotZero(t, scan.CreatedAt)
	}
}

// TestScanHandler_ConcurrentListScans tests concurrent list operations
func TestScanHandler_ConcurrentListScans(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create some test data
	for i := 0; i < 3; i++ {
		_, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
			Name:     generateUniqueScanName(),
			Targets:  []string{"192.168.1.0/24"},
			ScanType: "connect",
		})
		require.NoError(t, err)
	}

	// Run concurrent list operations
	done := make(chan bool, 5)
	for i := 0; i < 5; i++ {
		go func() {
			req := httptest.NewRequest("GET", "/api/v1/scans", http.NoBody)
			w := httptest.NewRecorder()

			handler.ListScans(w, req)

			assert.Equal(t, http.StatusOK, w.Code)
			done <- true
		}()
	}

	// Wait for all goroutines
	for i := 0; i < 5; i++ {
		<-done
	}
}

// TestScanHandler_GetScanFilters_Unit tests getScanFilters without database
func TestScanHandler_GetScanFilters_Unit(t *testing.T) {
	logger := createTestLogger()
	handler := NewScanHandler(nil, logger, nil)

	tests := []struct {
		name           string
		queryParams    map[string]string
		expectedStatus string
		expectedType   string
	}{
		{
			name:           "no filters",
			queryParams:    map[string]string{},
			expectedStatus: "",
			expectedType:   "",
		},
		{
			name:           "status filter",
			queryParams:    map[string]string{"status": "running"},
			expectedStatus: "running",
			expectedType:   "",
		},
		{
			name:           "scan type filter",
			queryParams:    map[string]string{"scan_type": "syn"},
			expectedStatus: "",
			expectedType:   "syn",
		},
		{
			name:           "multiple filters",
			queryParams:    map[string]string{"status": "completed", "scan_type": "connect"},
			expectedStatus: "completed",
			expectedType:   "connect",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Build query string
			url := "/api/v1/scans?"
			first := true
			for k, v := range tt.queryParams {
				if !first {
					url += "&"
				}
				url += fmt.Sprintf("%s=%s", k, v)
				first = false
			}
			if first {
				url = "/api/v1/scans"
			}

			req := httptest.NewRequest("GET", url, http.NoBody)
			filters := handler.getScanFilters(req)

			assert.Equal(t, tt.expectedStatus, filters.Status)
			assert.Equal(t, tt.expectedType, filters.ScanType)
		})
	}
}

// TestScanHandler_ListScans_QueryParsing tests query parameter parsing
func TestScanHandler_ListScans_QueryParsing(t *testing.T) {
	logger := createTestLogger()
	handler := NewScanHandler(nil, logger, nil)

	tests := []struct {
		name        string
		url         string
		expectError bool
	}{
		{
			name:        "valid query params",
			url:         "/api/v1/scans?page_size=10&offset=0&status=running",
			expectError: false,
		},
		{
			name:        "no query params",
			url:         "/api/v1/scans",
			expectError: false,
		},
		{
			name:        "multiple filters",
			url:         "/api/v1/scans?status=completed&scan_type=syn&name=prod",
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", tt.url, http.NoBody)
			filters := handler.getScanFilters(req)
			assert.NotNil(t, filters)
		})
	}
}

// TestScanHandler_ConversionHelpers tests all conversion helper functions
func TestScanHandler_ConversionHelpers(t *testing.T) {
	logger := createTestLogger()
	handler := NewScanHandler(nil, logger, nil)

	t.Run("requestToDBScan with minimal fields", func(t *testing.T) {
		req := &ScanRequest{
			Name:     "Minimal Scan",
			Targets:  []string{"192.168.1.1"},
			ScanType: "connect",
		}

		result := handler.requestToCreateScan(req)
		assert.Equal(t, "Minimal Scan", result.Name)
		assert.Equal(t, "connect", result.ScanType)
		assert.Nil(t, result.ProfileID)
	})

	t.Run("scanToResponse with nil optional fields", func(t *testing.T) {
		scan := &db.Scan{
			ID:        uuid.New(),
			Name:      "Test",
			Targets:   []string{"192.168.1.1"},
			ScanType:  "connect",
			Status:    "pending",
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}

		response := handler.scanToResponse(scan)
		assert.Equal(t, "Test", response.Name)
		assert.Nil(t, response.ProfileID)
		assert.Nil(t, response.ScheduleID)
	})

	t.Run("resultToResponse with minimal fields", func(t *testing.T) {
		result := &db.ScanResult{
			ID:        uuid.New(),
			ScanID:    uuid.New(),
			HostID:    uuid.New(),
			Port:      80,
			Protocol:  "tcp",
			State:     "open",
			Service:   "",
			ScannedAt: time.Now().UTC(),
		}

		response := handler.resultToResponse(result)
		assert.Equal(t, 80, response.Port)
		assert.Equal(t, "open", response.State)
		assert.Equal(t, "tcp", response.Protocol)
	})
}

// TestScanHandler_RequestToDBScan_Unit tests requestToCreateScan conversion
func TestScanHandler_RequestToDBScan_Unit(t *testing.T) {
	logger := createTestLogger()
	handler := NewScanHandler(nil, logger, nil)

	profileID := "linux-server"

	req := &ScanRequest{
		Name:        "Test Scan",
		Description: "Test Description",
		Targets:     []string{"192.168.1.0/24", "10.0.0.0/24"},
		ScanType:    "connect",
		Ports:       "22,80,443",
		ProfileID:   &profileID,
	}

	result := handler.requestToCreateScan(req)

	assert.Equal(t, "Test Scan", result.Name)
	assert.Equal(t, "Test Description", result.Description)
	assert.Equal(t, []string{"192.168.1.0/24", "10.0.0.0/24"}, result.Targets)
	assert.Equal(t, "connect", result.ScanType)
	assert.Equal(t, "22,80,443", result.Ports)
	assert.Equal(t, &profileID, result.ProfileID)
}

// TestScanHandler_ScanToResponse_Unit tests scanToResponse conversion
func TestScanHandler_ScanToResponse_Unit(t *testing.T) {
	logger := createTestLogger()
	handler := NewScanHandler(nil, logger, nil)

	now := time.Now().UTC()
	scanID := uuid.New()
	profileID := "linux-server"

	scan := &db.Scan{
		ID:          scanID,
		Name:        "Test Scan",
		Description: "Test Description",
		Targets:     []string{"192.168.1.0/24"},
		ScanType:    "connect",
		Ports:       "22,80,443",
		ProfileID:   &profileID,
		Status:      "running",
		StartedAt:   &now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	response := handler.scanToResponse(scan)

	assert.Equal(t, scanID, response.ID)
	assert.Equal(t, "Test Scan", response.Name)
	assert.Equal(t, "Test Description", response.Description)
	assert.Equal(t, []string{"192.168.1.0/24"}, response.Targets)
	assert.Equal(t, "connect", response.ScanType)
	assert.Equal(t, "22,80,443", response.Ports)
	assert.Equal(t, &profileID, response.ProfileID)
	assert.Equal(t, "running", response.Status)
	assert.Equal(t, 50.0, response.Progress)
	assert.Equal(t, &now, response.StartTime)
}

// TestScanHandler_ResultToResponse_Unit tests resultToResponse conversion
func TestScanHandler_ResultToResponse_Unit(t *testing.T) {
	logger := createTestLogger()
	handler := NewScanHandler(nil, logger, nil)

	now := time.Now().UTC()
	resultID := uuid.New()
	scanID := uuid.New()

	result := &db.ScanResult{
		ID:        resultID,
		ScanID:    scanID,
		HostID:    uuid.New(),
		Port:      443,
		Protocol:  "tcp",
		State:     "open",
		Service:   "https",
		ScannedAt: now,
	}

	response := handler.resultToResponse(result)

	// Note: resultToResponse has placeholder implementation
	assert.Equal(t, resultID, response.ID)
	assert.Equal(t, 443, response.Port)
	assert.Equal(t, "tcp", response.Protocol)
	assert.Equal(t, "open", response.State)
	// Service and other fields may not be populated in current implementation
}

// TestScanHandler_ValidateScanRequest_Unit tests validateScanRequest
func TestScanHandler_ValidateScanRequest_Unit(t *testing.T) {
	logger := createTestLogger()
	handler := NewScanHandler(nil, logger, nil)

	tests := []struct {
		name        string
		request     *ScanRequest
		expectError bool
	}{
		{
			name: "valid request",
			request: &ScanRequest{
				Name:     "Valid Scan",
				Targets:  []string{"192.168.1.0/24"},
				ScanType: "connect",
				Ports:    "80",
			},
			expectError: false,
		},
		{
			name: "empty name",
			request: &ScanRequest{
				Name:     "",
				Targets:  []string{"192.168.1.0/24"},
				ScanType: "connect",
			},
			expectError: true,
		},
		{
			name: "no targets",
			request: &ScanRequest{
				Name:     "Test Scan",
				Targets:  []string{},
				ScanType: "connect",
			},
			expectError: true,
		},
		{
			name: "invalid scan type",
			request: &ScanRequest{
				Name:     "Test Scan",
				Targets:  []string{"192.168.1.0/24"},
				ScanType: "invalid",
			},
			expectError: true,
		},
		{
			name: "valid comprehensive scan",
			request: &ScanRequest{
				Name:        "Comprehensive Scan",
				Description: "Full port scan",
				Targets:     []string{"192.168.1.0/24", "10.0.0.0/24"},
				ScanType:    "comprehensive",
				Ports:       "1-65535",
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateScanRequest(tt.request)
			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestScanHandler_GetScan_WithAllFields tests scan with all optional fields populated
func TestScanHandler_GetScan_WithAllFields(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	scanName := generateUniqueScanName()
	scan, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
		Name:        scanName,
		Description: "Comprehensive test",
		Targets:     []string{generateUniqueCIDR(41)},
		ScanType:    "comprehensive",
		Ports:       "1-65535",
	})
	require.NoError(t, err)

	req := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/scans/%s", scan.ID), http.NoBody)
	w := httptest.NewRecorder()

	req = mux.SetURLVars(req, map[string]string{"id": scan.ID.String()})

	handler.GetScan(w, req)

	if w.Code == http.StatusOK {
		var response ScanResponse
		err = json.Unmarshal(w.Body.Bytes(), &response)
		require.NoError(t, err)

		assert.Equal(t, scanName, response.Name)
		assert.Equal(t, "Comprehensive test", response.Description)
		assert.Equal(t, "comprehensive", response.ScanType)
		// Note: CreateScan always creates jobs with "pending" status
		assert.Equal(t, "pending", response.Status)
		// Note: scanToResponse currently hardcodes Progress to 0.0
		// This is a placeholder in the current handler implementation
		assert.Equal(t, 0.0, response.Progress)
	}
}

// TestScanHandler_ListScans_WithComplexFilters tests multiple filter combinations
func TestScanHandler_ListScans_WithComplexFilters(t *testing.T) {
	handler, database, cleanup := setupScanHandlerTest(t)
	if handler == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()

	// Create diverse test data
	testData := []struct {
		name     string
		scanType string
		status   string
	}{
		{generateUniqueScanName(), "connect", "pending"},
		{generateUniqueScanName(), "syn", "running"},
		{generateUniqueScanName(), "connect", "completed"},
		{generateUniqueScanName(), "comprehensive", "failed"},
	}

	for _, td := range testData {
		_, err := db.NewScanRepository(database).CreateScan(ctx, db.CreateScanInput{
			Name:     td.name,
			Targets:  []string{"192.168.1.0/24"},
			ScanType: td.scanType,
		})
		require.NoError(t, err)
	}

	tests := []struct {
		name        string
		queryParams string
	}{
		{"filter connect scans", "?scan_type=connect"},
		{"filter pending status", "?status=pending"},
		{"filter connect and pending", "?scan_type=connect&status=pending"},
		{"filter running scans", "?status=running"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/scans"+tt.queryParams, http.NoBody)
			w := httptest.NewRecorder()

			handler.ListScans(w, req)

			assert.Equal(t, http.StatusOK, w.Code)

			var response struct {
				Data []ScanResponse `json:"data"`
			}
			err := json.Unmarshal(w.Body.Bytes(), &response)
			require.NoError(t, err)
			assert.NotNil(t, response.Data)
		})
	}
}

func TestRejectUnusedRequestFields(t *testing.T) {
	for _, tt := range []struct {
		dest  any
		field string
	}{
		{&HostRequest{}, "description"}, {&HostRequest{}, "metadata"},
		{&HostUpdateRequest{}, "description"}, {&HostUpdateRequest{}, "metadata"},
		{&ScheduleRequest{}, "description"},
		{&ScanRequest{}, "schedule_id"}, {&ScanRequest{}, "options"}, {&ScanRequest{}, "tags"},
		{&ScanUpdateRequest{}, "tags"}, {&ScanUpdateRequest{}, "schedule_id"},
		{&ScanUpdateRequest{}, "target_host_ids"}, {&ScanUpdateRequest{}, "exclude_slow"},
	} {
		body := fmt.Sprintf(`{%q:null}`, tt.field)
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		require.ErrorContains(t, parseJSON(r, tt.dest), tt.field)
	}
}
