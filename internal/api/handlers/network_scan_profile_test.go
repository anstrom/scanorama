package handlers

import (
	"bytes"
	"context"
	"encoding/json"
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

func TestStartNetworkScanRejectsIPv6(t *testing.T) {
	h, svc, ctrl := newNetworkHandlerWithMock(t)
	defer ctrl.Finish()
	h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))
	id := uuid.New()
	svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(&services.NetworkWithExclusions{
		Network: makeNetwork(id, "test", "2001:db8::/64"),
	}, nil)
	w := requestNetworkScan(h, id, "")
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, `IPv6 targets are not supported: "2001:db8::/64"`, decodeErrorBody(t, w))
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

// A refused network scan names what left no host to scan.
func TestNetworkScan_NoTargetsReason(t *testing.T) {
	const cidr = "192.0.2.0/24"
	slow, vacated, slowVacated := makeHost(uuid.New(), "192.0.2.10"), makeHost(uuid.New(), "192.0.2.11"),
		makeHost(uuid.New(), "192.0.2.12")
	slow.SlowScan, slowVacated.SlowScan = true, true
	vacated.IPVacated, slowVacated.IPVacated = true, true
	const (
		noHosts  = "no active hosts found in network " + cidr
		allSlow  = "no active hosts remain after excluding slow targets in " + cidr
		allMoved = "every active host in network " + cidr + " has lost its address to another host"
	)

	for _, tc := range []struct {
		name  string
		hosts []*db.Host
		body  string
		want  string
	}{
		{"no hosts", nil, `{}`, noHosts},
		{"no hosts, excluding slow", nil, `{"exclude_slow":true}`, noHosts},
		{"slow", []*db.Host{slow}, `{"exclude_slow":true}`, allSlow},
		{"vacated", []*db.Host{vacated}, `{}`, allMoved},
		{"vacated, excluding slow", []*db.Host{vacated}, `{"exclude_slow":true}`, allMoved},
		{"slow and vacated, excluding slow", []*db.Host{slowVacated}, `{"exclude_slow":true}`, allMoved},
		{"one slow, one vacated", []*db.Host{slow, vacated}, `{"exclude_slow":true}`, allSlow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, netSvc, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()
			hosts := mocks.NewMockHostServicer(ctrl)
			// The scan service gets no expectations: no scan may be created.
			h.WithHostService(hosts).WithScanService(mocks.NewMockScanServicer(ctrl))
			id := uuid.New()
			netSvc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(&services.NetworkWithExclusions{
				Network: makeNetwork(id, "Office", cidr),
			}, nil)
			hosts.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).DoAndReturn(
				func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
					assert.Equal(t, "up", f.Status)
					assert.Equal(t, cidr, f.Network)
					out := make([]*db.Host, 0, len(tc.hosts))
					for _, host := range tc.hosts {
						if (f.ExcludeSlow && host.SlowScan) || (f.ExcludeVacated && host.IPVacated) {
							continue
						}
						out = append(out, host)
					}
					return out, int64(len(out)), nil
				}).MinTimes(1)
			netSvc.EXPECT().ApplicableExclusions(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()

			w := requestNetworkScan(h, id, tc.body)

			require.Equal(t, http.StatusBadRequest, w.Code)
			var resp map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			assert.Equal(t, tc.want, resp["message"])
		})
	}
}

func TestNetworkScan_NoTargetsReasonLookupFails(t *testing.T) {
	h, netSvc, ctrl := newNetworkHandlerWithMock(t)
	defer ctrl.Finish()
	hosts := mocks.NewMockHostServicer(ctrl)
	h.WithHostService(hosts).WithScanService(mocks.NewMockScanServicer(ctrl))
	id := uuid.New()
	netSvc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(&services.NetworkWithExclusions{
		Network: makeNetwork(id, "Office", "192.0.2.0/24"),
	}, nil)
	gomock.InOrder(
		hosts.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, maxNetworkScanTargets).
			Return([]*db.Host{}, int64(0), nil),
		hosts.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 1).
			Return(nil, int64(0), fmt.Errorf("connection reset")),
	)

	assert.Equal(t, http.StatusInternalServerError, requestNetworkScan(h, id, `{}`).Code)
}

func requestNetworkScan(h *NetworkHandler, id uuid.UUID, body string) *httptest.ResponseRecorder {
	router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/networks/"+id.String()+"/scan",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}
