package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

// TestHostHandler_ServiceErrors checks that the handlers that write to a host
// answer a validation error with 400 and its message, without logging it as a
// server fault, and any other failure with 500 (#1935).
func TestHostHandler_ServiceErrors(t *testing.T) {
	id := uuid.New()

	routes := []struct {
		name   string
		method string
		path   string
		body   string
		expect func(svc *mocks.MockHostServicer, err error)
		handle func(h *HostHandler) http.HandlerFunc
	}{
		{"create", http.MethodPost, "/hosts", `{"ip_address":"192.0.2.1","os":"plan9"}`,
			func(svc *mocks.MockHostServicer, err error) {
				svc.EXPECT().CreateHost(gomock.Any(), gomock.Any()).Return(nil, err)
			},
			func(h *HostHandler) http.HandlerFunc { return h.CreateHost }},
		{"custom name", http.MethodPatch, "/hosts/" + id.String() + "/custom-name", `{"custom_name":"nas"}`,
			func(svc *mocks.MockHostServicer, err error) {
				svc.EXPECT().UpdateCustomName(gomock.Any(), id, gomock.Any()).Return(nil, err)
			},
			func(h *HostHandler) http.HandlerFunc { return h.UpdateCustomName }},
		{"device type", http.MethodPut, "/hosts/" + id.String() + "/device-type", `{"device_type":"server"}`,
			func(svc *mocks.MockHostServicer, err error) {
				svc.EXPECT().SetDeviceType(gomock.Any(), id, gomock.Any(), "").Return(nil, err)
			},
			func(h *HostHandler) http.HandlerFunc { return h.SetDeviceType }},
	}

	const invalid = `unknown OS family "plan9": must be one of Linux, BSD`
	failures := []struct {
		name    string
		err     error
		status  int
		message string
		logged  bool
	}{
		{"validation", apierrors.NewScanError(apierrors.CodeValidation, invalid),
			http.StatusBadRequest, invalid, false},
		{"server", fmt.Errorf("connection reset"), http.StatusInternalServerError, "connection reset", true},
	}

	for _, route := range routes {
		for _, failure := range failures {
			t.Run(route.name+" "+failure.name+" error", func(t *testing.T) {
				var logs bytes.Buffer
				svc := mocks.NewMockHostServicer(gomock.NewController(t))
				h := NewHostHandler(svc, slog.New(slog.NewTextHandler(&logs, nil)), metrics.NewRegistry())
				route.expect(svc, failure.err)

				req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
				req = mux.SetURLVars(req, map[string]string{"id": id.String()})
				w := httptest.NewRecorder()
				route.handle(h)(w, req)

				require.Equal(t, failure.status, w.Code, w.Body.String())
				var resp map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
				assert.Contains(t, resp["message"], failure.message)
				assert.Equal(t, failure.logged, strings.Contains(logs.String(), "level=ERROR"), logs.String())
			})
		}
	}
}

func TestUpdateHostRejectsIPAddress(t *testing.T) {
	h := NewHostHandler(nilHostServicer{}, createTestLogger(), nil)
	router := mux.NewRouter()
	router.HandleFunc("/hosts/{id}", h.UpdateHost).Methods(http.MethodPut)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/hosts/"+uuid.NewString(),
		strings.NewReader(`{"ip_address":"192.0.2.10"}`))
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, decodeErrorBody(t, w), `unknown field "ip_address"`)
}
