package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

func reclassifyRequest(hostID string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/"+hostID+"/device-type/reclassify", nil)
	return mux.SetURLVars(req, map[string]string{"id": hostID})
}

func TestHostHandler_ReclassifyDeviceType_Success(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	typ, source, conf := "tv_media", "inferred", 55
	store.EXPECT().ReclassifyDeviceType(gomock.Any(), hostID).Return(&db.Host{
		ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.30")}, Status: db.HostStatusUp,
		DeviceType: &typ, DeviceTypeSource: &source, DeviceTypeConfidence: &conf,
		DeviceTypeEvidence: db.JSONB(`[{"source":"hostname","detail":"appletv","points":55}]`),
	}, nil)

	w := httptest.NewRecorder()
	h.ReclassifyDeviceType(w, reclassifyRequest(hostID.String()))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "tv_media", raw["device_type"])
	assert.Equal(t, "inferred", raw["device_type_source"])
	assert.EqualValues(t, 55, raw["device_type_confidence"])
	ev, ok := raw["device_type_evidence"].([]any)
	require.True(t, ok)
	require.Len(t, ev, 1)
	assert.Equal(t, "hostname", ev[0].(map[string]any)["source"])
}

func TestHostHandler_ReclassifyDeviceType_BadID(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	w := httptest.NewRecorder()
	h.ReclassifyDeviceType(w, reclassifyRequest("not-a-uuid"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestHostHandler_ReclassifyDeviceType_Errors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"not found", errors.ErrNotFoundWithID("host", "x"), http.StatusNotFound},
		{"manual type", errors.ErrConflictWithReason("host", "manual"), http.StatusConflict},
		{"database error", assert.AnError, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			hostID := uuid.New()
			store.EXPECT().ReclassifyDeviceType(gomock.Any(), hostID).Return(nil, tc.err)

			w := httptest.NewRecorder()
			h.ReclassifyDeviceType(w, reclassifyRequest(hostID.String()))
			assert.Equal(t, tc.want, w.Code)
		})
	}
}

// fakeReclassifyStarter records the filters it was started with.
type fakeReclassifyStarter struct {
	n       int
	err     error
	filters *db.HostFilters
}

func (f *fakeReclassifyStarter) Start(_ context.Context, filters *db.HostFilters) (int, error) {
	f.filters = filters
	return f.n, f.err
}

func reclassifyAllRequest(query string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/api/v1/hosts/device-type/reclassify"+query, nil)
}

func TestHostHandler_ReclassifyAllDeviceTypes_Accepted(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	starter := &fakeReclassifyStarter{n: 12}
	h.WithDeviceTypeReclassifier(starter)

	w := httptest.NewRecorder()
	h.ReclassifyAllDeviceTypes(w, reclassifyAllRequest("?device_type=camera&status=up"))

	require.Equal(t, http.StatusAccepted, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.EqualValues(t, 12, raw["queued"])
	require.NotNil(t, starter.filters)
	assert.Equal(t, "camera", starter.filters.DeviceType)
	assert.Equal(t, "up", starter.filters.Status)
}

func TestHostHandler_ReclassifyAllDeviceTypes_BadFilter(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	starter := &fakeReclassifyStarter{}
	h.WithDeviceTypeReclassifier(starter)

	w := httptest.NewRecorder()
	h.ReclassifyAllDeviceTypes(w, reclassifyAllRequest("?device_type=toaster"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Nil(t, starter.filters, "nothing is started for a bad filter")
}

func TestHostHandler_ReclassifyAllDeviceTypes_Errors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"already running", errors.ErrConflictWithReason("device type reclassification", "running"),
			http.StatusConflict},
		{"missing group in filter", fmt.Errorf("list hosts: %w",
			errors.NewScanError(errors.CodeValidation, "invalid filter: group does not exist")), http.StatusBadRequest},
		{"database error", assert.AnError, http.StatusInternalServerError},
		{"shutting down", services.ErrReclassifierStopped, http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			h.WithDeviceTypeReclassifier(&fakeReclassifyStarter{err: tc.err})

			w := httptest.NewRecorder()
			h.ReclassifyAllDeviceTypes(w, reclassifyAllRequest(""))
			assert.Equal(t, tc.want, w.Code)
		})
	}
}

// A client cancel carries the same error code as a shutdown.
func TestHostHandler_ReclassifyAllDeviceTypes_ClientCanceled(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	h.WithDeviceTypeReclassifier(&fakeReclassifyStarter{err: &errors.DatabaseError{
		Code: errors.CodeCanceled, Message: "Database operation was canceled", Cause: context.Canceled,
	}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	w := httptest.NewRecorder()
	h.ReclassifyAllDeviceTypes(w, reclassifyAllRequest("").WithContext(ctx))
	assert.Equal(t, statusClientClosedRequest, w.Code)
}

func TestHostHandler_ReclassifyAllDeviceTypes_Unavailable(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	w := httptest.NewRecorder()
	h.ReclassifyAllDeviceTypes(w, reclassifyAllRequest(""))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}
