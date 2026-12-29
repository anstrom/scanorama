package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anstrom/scanorama/internal/api/middleware"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

func TestLimitRequestBody(t *testing.T) {
	type body struct {
		Name string `json:"name"`
	}
	const jsonOverhead = len(`{"name":""}`)

	tests := []struct {
		name    string
		limit   int64
		size    int
		wantErr string
	}{
		{"at the limit", 100, 100, ""},
		{"over the limit", 100, 101, "request body too large (max 100 bytes)"},
		{"limit above the default", DefaultMaxRequestBodySize + 1024, int(DefaultMaxRequestBodySize) + 1024, ""},
		{"0 is the default", 0, int(DefaultMaxRequestBodySize) + 1, "request body too large (max 10MB)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := `{"name":"` + strings.Repeat("a", tt.size-jsonOverhead) + `"}`
			parsers := map[string]func(*http.Request) error{
				"parseJSON": func(r *http.Request) error {
					var dest body
					return parseJSON(r, &dest)
				},
				"parseJSONWithFields": func(r *http.Request) error {
					var dest body
					_, err := parseJSONWithFields(r, &dest)
					return err
				},
			}
			for name, parse := range parsers {
				var err error
				handler := LimitRequestBody(tt.limit)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					err = parse(r)
				}))
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				handler.ServeHTTP(httptest.NewRecorder(), req)

				if tt.wantErr == "" {
					assert.NoError(t, err, name)
					continue
				}
				assert.ErrorIs(t, err, errRequestBodyTooLarge, name)
				assert.EqualError(t, err, tt.wantErr, name)
			}
		})
	}
}

// chunkedRequest returns a JSON request whose body length is not known.
func chunkedRequest(path, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, io.NopCloser(strings.NewReader(body)))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestParseOptionalJSON(t *testing.T) {
	tests := []struct {
		name, body, want, wantErr string
	}{
		{"body", `{"name":"lab"}`, "lab", ""},
		{"empty", "", "default", ""},
		{"only a space", " ", "", "invalid JSON"},
		{"not JSON", "lab", "", "invalid JSON"},
		{"unknown field", `{"label":"lab"}`, "", "unknown field"},
		{"over the limit", `{"name":"` + strings.Repeat("a", 50) + `"}`, "", "request body too large (max 50 bytes)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dest := struct {
				Name string `json:"name"`
			}{"default"}
			var err error
			parse := LimitRequestBody(50)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				err = parseOptionalJSON(r, &dest)
			}))
			req := chunkedRequest("/", tt.body)
			require.EqualValues(t, -1, req.ContentLength)
			parse.ServeHTTP(httptest.NewRecorder(), req)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, dest.Name)
		})
	}

	req := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	assert.NoError(t, parseOptionalJSON(req, &struct{}{}))
	req.Body = nil
	assert.NoError(t, parseOptionalJSON(req, &struct{}{}))
}

// A chunked body must be read like any other: ignoring it would drop the
// filter and queue scans for every host.
func TestSmartScan_TriggerBatch_ChunkedBody(t *testing.T) {
	var got []services.BatchFilter
	handler := newSmartScanHandler(&mockSmartScanServicer{
		queueBatchFn: func(_ context.Context, f services.BatchFilter) (*services.BatchResult, error) {
			got = append(got, f)
			return &services.BatchResult{Details: []services.BatchDetailEntry{}}, nil
		},
	})
	for body, want := range map[string]int{
		`{"network_cidr":"192.0.2.0/24"}`: http.StatusAccepted,
		`{"network_cdir":"192.0.2.0/24"}`: http.StatusBadRequest,
		`{"network_cidr":`:                http.StatusBadRequest,
	} {
		w := httptest.NewRecorder()
		handler.TriggerBatch(w, chunkedRequest("/api/v1/smart-scan/trigger-batch", body))
		assert.Equal(t, want, w.Code, body)
	}
	require.Len(t, got, 1, "a rejected body must queue nothing")
	assert.Equal(t, "192.0.2.0/24", got[0].NetworkCIDR)
}

func TestStartNetworkScan_ChunkedBody(t *testing.T) {
	h, netSvc, ctrl := newNetworkHandlerWithMock(t)
	hostSvc, scanSvc := mocks.NewMockHostServicer(ctrl), mocks.NewMockScanServicer(ctrl)
	h.WithHostService(hostSvc).WithScanService(scanSvc)
	netID := uuid.New()
	router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
	post := func(body string) int {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, chunkedRequest("/api/v1/networks/"+netID.String()+"/scan", body))
		return w.Code
	}

	// The mocks have no expectations yet: a bad body must reach no service.
	assert.Equal(t, http.StatusBadRequest, post(`{"ports":`))

	host := makeHost(uuid.New(), "192.0.2.5")
	netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).
		Return(&services.NetworkWithExclusions{Network: makeNetwork(netID, "Lab", "192.0.2.0/24")}, nil)
	hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return([]*db.Host{host}, int64(1), nil)
	netSvc.EXPECT().ApplicableExclusions(gomock.Any(), gomock.Any()).Return(nil, nil)
	wantPorts := gomock.Cond(func(in db.CreateScanInput) bool { return in.Ports == "22" })
	scanSvc.EXPECT().CreateScan(gomock.Any(), wantPorts).
		Return(makeScan(uuid.New(), "scan", "pending", "connect"), nil)
	assert.Equal(t, http.StatusCreated, post(`{"ports":"22"}`))
}

func TestPreviewContribution_BodyTooLarge(t *testing.T) {
	service := rulesStub{report: func(services.RuleContributionRequest) (services.RuleContributionReport, error) {
		t.Error("the service must not be reached")
		return services.RuleContributionReport{}, nil
	}}
	w := httptest.NewRecorder()
	req := chunkedRequest("/", `{"host_id":"0123456789"}`)
	req = req.WithContext(context.WithValue(req.Context(), middleware.ConfigKeyIDKey, "test"))
	handler := &CatalogHandler{AuthEnabled: true, Contributions: service}
	LimitRequestBody(10)(http.HandlerFunc(handler.Contribution)).ServeHTTP(w, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	assert.Contains(t, w.Body.String(), "max 10 bytes")
}
