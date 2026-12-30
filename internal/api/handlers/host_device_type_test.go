package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
)

func deviceTypeRequest(t *testing.T, hostID, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/hosts/"+hostID+"/device-type", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	return mux.SetURLVars(req, map[string]string{"id": hostID})
}

func TestHostHandler_SetDeviceType_Success(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	typ, source := "printer", "manual"
	store.EXPECT().
		SetDeviceType(gomock.Any(), hostID, gomock.Any(), "").
		DoAndReturn(func(_ context.Context, _ uuid.UUID, got *devicetype.Type, _ string) (*db.Host, error) {
			require.NotNil(t, got)
			assert.Equal(t, devicetype.Printer, *got)
			return &db.Host{
				ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.20")}, Status: db.HostStatusUp,
				DeviceType: &typ, DeviceTypeSource: &source,
			}, nil
		})

	w := httptest.NewRecorder()
	h.SetDeviceType(w, deviceTypeRequest(t, hostID.String(), `{"device_type":"printer"}`))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "printer", raw["device_type"])
	assert.Equal(t, "manual", raw["device_type_source"])
	assert.NotContains(t, raw, "device_type_confidence", "manual types carry no confidence")
	assert.NotContains(t, raw, "device_type_evidence", "manual types carry no evidence")
}

func TestHostHandler_SetDeviceType_Reason(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	typ, source := "tv_media", "manual"
	store.EXPECT().
		SetDeviceType(gomock.Any(), hostID, gomock.Any(), "AirPlay and a Devialet host name").
		Return(&db.Host{
			ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.22")},
			DeviceType: &typ, DeviceTypeSource: &source,
			DeviceTypeEvidence: db.JSONB(
				`[{"source":"manual_reason","detail":"AirPlay and a Devialet host name","points":0}]`),
		}, nil)

	w := httptest.NewRecorder()
	h.SetDeviceType(w, deviceTypeRequest(t, hostID.String(),
		`{"device_type":"tv_media","reason":"  AirPlay and a Devialet host name "}`))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "AirPlay and a Devialet host name", raw["device_type_reason"])
	assert.NotContains(t, raw, "device_type_evidence", "the reason is not classifier evidence")
}

func TestHostHandler_SetDeviceType_ClearOverride(t *testing.T) {
	for _, body := range []string{`{"device_type":null}`, `{"device_type":"automatic"}`} {
		t.Run(body, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()

			hostID := uuid.New()
			typ, source, conf := "nas", "inferred", 70
			store.EXPECT().
				SetDeviceType(gomock.Any(), hostID, gomock.Nil(), "").
				Return(&db.Host{
					ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.21")},
					DeviceType: &typ, DeviceTypeSource: &source, DeviceTypeConfidence: &conf,
					OSFamily: new("Linux"),
					DeviceTypeEvidence: db.JSONB(`[{"source":"vendor","detail":"Synology Incorporated","points":50},` +
						`{"source":"os_guess","detail":"Linux 4.4 (91%)","points":20}]`),
				}, nil)

			w := httptest.NewRecorder()
			h.SetDeviceType(w, deviceTypeRequest(t, hostID.String(), body))

			require.Equal(t, http.StatusOK, w.Code)
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.Equal(t, "nas", raw["device_type"])
			assert.Equal(t, "inferred", raw["device_type_source"])
			assert.InDelta(t, 70, raw["device_type_confidence"], 0)
			evidence, ok := raw["device_type_evidence"].([]any)
			require.True(t, ok, "device_type_evidence must be an array")
			require.Len(t, evidence, 2)
			// The stored family cannot fill in for an empty identity.
			assert.Equal(t, map[string]any{"source": "os_guess", "detail": "", "points": 20.0}, evidence[1])
			first, ok := evidence[0].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "vendor", first["source"])
			assert.Equal(t, "Synology Incorporated", first["detail"])
			assert.InDelta(t, 50, first["points"], 0)
		})
	}
}

func TestDeviceTypeEvidence_EmptyOrInvalid(t *testing.T) {
	assert.Nil(t, deviceTypeEvidence(nil, ""))
	assert.Nil(t, deviceTypeEvidence(db.JSONB(`[]`), ""))
	assert.Nil(t, deviceTypeEvidence(db.JSONB(`{"not":"an array"}`), ""))
}

func TestHostHandler_SetDeviceType_BadRequest(t *testing.T) {
	tests := []struct {
		name   string
		hostID string
		body   string
	}{
		{"invalid uuid", "not-a-uuid", `{"device_type":"nas"}`},
		{"unknown type", uuid.NewString(), `{"device_type":"toaster"}`},
		{"wrong case", uuid.NewString(), `{"device_type":"Printer"}`},
		{"malformed json", uuid.NewString(), `{"device_type":`},
		// An empty body must not be read as "clear the override".
		{"missing key", uuid.NewString(), `{}`},
		{"wrong json type", uuid.NewString(), `{"device_type":5}`},
		{"unknown field", uuid.NewString(), `{"device_type":"nas","extra":1}`},
		{"not an object", uuid.NewString(), `["nas"]`},
		{"confirm without a type", uuid.NewString(), `{"confirm":true}`},
		{"confirm with null", uuid.NewString(), `{"confirm":true,"device_type":null}`},
		{"confirm an unknown name", uuid.NewString(), `{"confirm":true,"device_type":"toaster"}`},
		{"confirm with a reason", uuid.NewString(), `{"confirm":true,"device_type":"nas","reason":"why"}`},
		{"confirm not a boolean", uuid.NewString(), `{"confirm":"yes","device_type":"nas"}`},
		{"reason without a type", uuid.NewString(), `{"device_type":null,"reason":"why"}`},
		{"reason not a string", uuid.NewString(), `{"device_type":"nas","reason":5}`},
		{"reason too long", uuid.NewString(), `{"device_type":"nas","reason":"` + strings.Repeat("x", 501) + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()

			w := httptest.NewRecorder()
			h.SetDeviceType(w, deviceTypeRequest(t, tt.hostID, tt.body))
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.NotContains(t, w.Body.String(), "DeviceTypeRequest", "no Go type names in errors")
		})
	}
}

func TestHostHandler_SetDeviceType_NotFound(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	store.EXPECT().SetDeviceType(gomock.Any(), hostID, gomock.Any(), gomock.Any()).
		Return(nil, notFoundErr("host", hostID.String()))

	w := httptest.NewRecorder()
	h.SetDeviceType(w, deviceTypeRequest(t, hostID.String(), `{"device_type":"camera"}`))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestHostHandler_SetDeviceType_ServiceError(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	store.EXPECT().SetDeviceType(gomock.Any(), hostID, gomock.Any(), gomock.Any()).
		Return(nil, fmt.Errorf("db down"))

	w := httptest.NewRecorder()
	h.SetDeviceType(w, deviceTypeRequest(t, hostID.String(), `{"device_type":"camera"}`))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestHostHandler_ListHosts_DeviceTypeFilter(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			assert.Equal(t, "unknown", f.DeviceType)
			// An unclassified host (NULL device_type) is reported as unknown.
			return []*db.Host{{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("10.0.0.5")}}}, 1, nil
		})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?device_type=unknown", nil)
	w := httptest.NewRecorder()
	h.ListHosts(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	data, ok := raw["data"].([]any)
	require.True(t, ok)
	require.Len(t, data, 1)
	host := data[0].(map[string]any)
	assert.Equal(t, "unknown", host["device_type"])
	assert.NotContains(t, host, "device_type_source")
}

func TestHostHandler_ListHosts_InvalidDeviceType(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?device_type=toaster", nil)
	w := httptest.NewRecorder()
	h.ListHosts(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestHostHandler_ExportHosts_InvalidDeviceType(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?device_type=toaster", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestHostHandler_ExportHosts_DeviceTypeFilter(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			assert.Equal(t, "printer", f.DeviceType)
			return []*db.Host{}, 0, nil
		}).AnyTimes()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format=json&device_type=printer", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestHostHandler_ExportHosts_IncludesDeviceType(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	printer := "printer"
	host := &db.Host{
		ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("10.0.0.7")}, Status: "up", DeviceType: &printer,
	}
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).Return([]*db.Host{host}, int64(1), nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format=json", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "printer", rows[0]["device_type"])
}

// The device type and OS overrides and the product answer share this check.
func TestValidateOverrideReason_RejectsNUL(t *testing.T) {
	_, err := validateOverrideReason("a\x00b")
	assert.ErrorContains(t, err, "NUL")
}

func TestHostHandler_SetDeviceType_Confirm(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	store.EXPECT().ConfirmDeviceType(gomock.Any(), hostID, devicetype.NAS).Return(&db.Host{
		ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.21")},
		DeviceType: strPtr("nas"), DeviceTypeSource: strPtr("confirmed"),
		DeviceTypeEvidence: db.JSONB(`[{"source":"vendor","detail":"Synology","points":60}]`),
	}, nil)

	w := httptest.NewRecorder()
	h.SetDeviceType(w, deviceTypeRequest(t, hostID.String(), `{"confirm":true,"device_type":"nas"}`))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "nas", raw["device_type"])
	assert.Equal(t, "confirmed", raw["device_type_source"])
	assert.Len(t, raw["device_type_evidence"], 1, "a confirmed type keeps its evidence")
	assert.NotContains(t, raw, "device_type_reason")
}

func TestHostHandler_SetDeviceType_ConfirmErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"no inferred type", errors.ErrConflictWithReason("host", "no inferred type"), http.StatusConflict},
		{"not found", errors.ErrNotFoundWithID("host", "x"), http.StatusNotFound},
		{"database error", assert.AnError, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			hostID := uuid.New()
			store.EXPECT().ConfirmDeviceType(gomock.Any(), hostID, devicetype.NAS).Return(nil, tc.err)

			w := httptest.NewRecorder()
			h.SetDeviceType(w, deviceTypeRequest(t, hostID.String(), `{"confirm":true,"device_type":"nas"}`))
			assert.Equal(t, tc.want, w.Code)
		})
	}
}
