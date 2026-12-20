package handlers

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

// postNetworkScan runs StartNetworkScan for a network with one active host,
// handing the CreateScan call to createFn.
func postNetworkScan(
	t *testing.T, body string,
	createFn func(context.Context, db.CreateScanInput) (*db.Scan, error),
) *httptest.ResponseRecorder {
	t.Helper()
	h, netSvc, ctrl := newNetworkHandlerWithMock(t)
	t.Cleanup(ctrl.Finish)
	hostSvc := mocks.NewMockHostServicer(ctrl)
	scanSvc := mocks.NewMockScanServicer(ctrl)
	h.WithHostService(hostSvc).WithScanService(scanSvc)

	netID := uuid.New()
	netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(&services.NetworkWithExclusions{
		Network:    makeNetwork(netID, "Office", "10.0.0.0/24"),
		Exclusions: []*db.NetworkExclusion{},
	}, nil)
	hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).
		Return([]*db.Host{makeHost(uuid.New(), "10.0.0.5")}, int64(1), nil)
	netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{"10.0.0.5"}).Return(nil, nil)
	scanSvc.EXPECT().CreateScan(gomock.Any(), gomock.Any()).DoAndReturn(createFn)

	router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID),
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestNetworkHandler_StartNetworkScan_WithProfile(t *testing.T) {
	w := postNetworkScan(t, `{"profile_id":"linux-server"}`,
		func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			require.NotNil(t, in.ProfileID)
			assert.Equal(t, "linux-server", *in.ProfileID)
			assert.Empty(t, in.ScanType, "the profile's scan type applies, not connect")
			assert.Empty(t, in.Ports, "the profile's ports apply, not 1-1024")
			assert.False(t, in.OSDetectionSet)
			return makeScan(uuid.New(), in.Name, "pending", "syn"), nil
		})
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

func TestNetworkHandler_StartNetworkScan_ProfileWithOverrides(t *testing.T) {
	w := postNetworkScan(t, `{"profile_id":"linux-server","scan_type":"connect","ports":"22","os_detection":true}`,
		func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			assert.Equal(t, "connect", in.ScanType)
			assert.Equal(t, "22", in.Ports)
			assert.True(t, in.OSDetection)
			assert.True(t, in.OSDetectionSet)
			return makeScan(uuid.New(), in.Name, "pending", "connect"), nil
		})
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

func TestNetworkHandler_StartNetworkScan_CustomWithoutProfile(t *testing.T) {
	w := postNetworkScan(t, `{"scan_type":"syn","ports":"80,443"}`,
		func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			assert.Nil(t, in.ProfileID)
			assert.Equal(t, "syn", in.ScanType)
			assert.Equal(t, "80,443", in.Ports)
			return makeScan(uuid.New(), in.Name, "pending", "syn"), nil
		})
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

func TestNetworkHandler_StartNetworkScan_UnknownProfile(t *testing.T) {
	w := postNetworkScan(t, `{"profile_id":"nope"}`,
		func(context.Context, db.CreateScanInput) (*db.Scan, error) {
			return nil, errors.NewScanError(errors.CodeNotFound, `profile "nope" not found`)
		})
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestNetworkHandler_StartNetworkScan_InvalidOverride(t *testing.T) {
	w := postNetworkScan(t, `{"ports":"99999"}`,
		func(context.Context, db.CreateScanInput) (*db.Scan, error) {
			return nil, errors.NewScanError(errors.CodeValidation, "port 99999 out of range")
		})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestNetworkScanExcludeSlow(t *testing.T) {
	h, netSvc, ctrl := newNetworkHandlerWithMock(t)
	defer ctrl.Finish()
	hosts := mocks.NewMockHostServicer(ctrl)
	h.WithHostService(hosts).WithScanService(mocks.NewMockScanServicer(ctrl))
	id := uuid.New()
	netSvc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(&services.NetworkWithExclusions{
		Network: makeNetwork(id, "Office", "10.0.0.0/24"),
	}, nil)
	hosts.EXPECT().ListHosts(gomock.Any(), &db.HostFilters{
		Status: "up", Network: "10.0.0.0/24", ExcludeSlow: true,
	}, 0, maxNetworkScanTargets).Return([]*db.Host{}, int64(0), nil)
	router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/networks/"+id.String()+"/scan",
		bytes.NewBufferString(`{"exclude_slow":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "after excluding slow targets")
}
