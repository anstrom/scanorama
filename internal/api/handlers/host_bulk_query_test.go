package handlers

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/services"
)

func TestBulkSetDeviceType_RejectsMixedFilter(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	filter := `{"op":"AND","conditions":[{"field":"status","cmp":"is","value":"up"}],"field":"status"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/bulk/device-type?filter="+url.QueryEscape(filter),
		bytes.NewBufferString(`{"all_matching":true,"device_type":"nas"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	h.BulkSetDeviceType(w, r)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "group cannot contain")
}

// A query pair that cannot be parsed would otherwise be left out, and the
// request would act on more hosts than it asked for. The mocks fail the test
// on any lookup or write.
func TestBulkHostActions_UnparseableQuery(t *testing.T) {
	queries := map[string]string{
		"bad escape alone":         "network=%zz",
		"bad escape beside status": "status=up&network=%zz",
		"semicolon beside status":  "status=up&network=10.0.0.0/8;os=Linux",
	}
	queuer := &mockBatchQueuer{queueBatchFn: func(
		context.Context, services.BatchFilter,
	) (*services.BatchResult, error) {
		t.Error("no scan may be queued")
		return &services.BatchResult{}, nil
	}}
	actions := map[string]struct {
		body   string
		handle func(*HostHandler) http.HandlerFunc
	}{
		"smart scan": {`{"all_matching":true}`, func(h *HostHandler) http.HandlerFunc {
			return h.WithSmartScanQueuer(queuer).TriggerFilteredSmartScan
		}},
		"device type": {`{"all_matching":true,"device_type":"nas"}`, func(h *HostHandler) http.HandlerFunc {
			return h.BulkSetDeviceType
		}},
		"os": {`{"all_matching":true,"family":"Embedded"}`, func(h *HostHandler) http.HandlerFunc {
			return h.BulkSetHostOS
		}},
		"reclassify": {"", func(h *HostHandler) http.HandlerFunc {
			// A run that starts would answer 202, not 400.
			return h.WithDeviceTypeReclassifier(&fakeReclassifyStarter{}).ReclassifyAllDeviceTypes
		}},
	}

	for actionName, action := range actions {
		for queryName, query := range queries {
			t.Run(actionName+"/"+queryName, func(t *testing.T) {
				h, _, ctrl := newHostHandlerWithMock(t)
				defer ctrl.Finish()
				r := httptest.NewRequest(http.MethodPost, "/api/v1/hosts?"+query,
					bytes.NewReader([]byte(action.body)))
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()

				action.handle(h)(w, r)

				assert.Equal(t, http.StatusBadRequest, w.Code)
				assert.Contains(t, w.Body.String(), "invalid query string")
			})
		}
	}
}

// all_matching without any filter asks for every host on purpose.
func TestTriggerFilteredSmartScan_EmptyQuerySelectsEveryHost(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	id := uuid.New()
	svc.EXPECT().ListHostIDs(gomock.Any(), gomock.Any(), maxBulkHostIDs+1).Return([]uuid.UUID{id}, nil)
	queuer := &mockBatchQueuer{queueBatchFn: func(
		context.Context, services.BatchFilter,
	) (*services.BatchResult, error) {
		return &services.BatchResult{Queued: 1}, nil
	}}

	w := triggerFiltered(h.WithSmartScanQueuer(queuer), "", `{"all_matching":true}`)

	assert.Equal(t, http.StatusAccepted, w.Code)
}
