package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
)

func TestUpdateDeviceSettings(t *testing.T) {
	h, svc, ctrl := newDeviceHandlerWithMock(t)
	defer ctrl.Finish()
	id := uuid.New()
	tags := []string{"lab", "a,b"}
	name, notes, typ, reason := "Desk", "Notes", "workstation", "Asset tag"
	family, osName, version, osReason := "BSD", "FreeBSD", "14", "Console"
	expected := db.UpdateDeviceInput{Name: &name, Notes: &notes, Tags: &tags, ManualDeviceType: &typ,
		ManualDeviceTypeReason: &reason, ManualOSFamily: &family, ManualOSName: &osName,
		ManualOSVersion: &version, ManualOSReason: &osReason}
	svc.EXPECT().UpdateDevice(gomock.Any(), id, expected).Return(&db.Device{
		ID: id, Name: name, Notes: &notes, Tags: tags, ManualDeviceType: &typ, ManualDeviceTypeReason: &reason,
		ManualOSFamily: &family, ManualOSName: &osName, ManualOSVersion: &version, ManualOSReason: &osReason,
	}, nil)
	body := `{"name":" Desk ","notes":"Notes","tags":[" lab ","a,b"],"manual_device_type":"workstation",
        "manual_device_type_reason":" Asset tag ","manual_os_family":"FreeBSD","manual_os_name":"FreeBSD",
        "manual_os_version":"14","manual_os_reason":"Console"}`
	r := newDeviceRouter(h)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/devices/"+id.String(), strings.NewReader(body)))
	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, []any{"lab", "a,b"}, raw["tags"])
	assert.Equal(t, typ, raw["manual_device_type"])
	assert.Equal(t, reason, raw["manual_device_type_reason"])
	assert.Equal(t, family, raw["manual_os_family"])
	assert.Equal(t, osName, raw["manual_os_name"])
	assert.Equal(t, version, raw["manual_os_version"])
	assert.Equal(t, osReason, raw["manual_os_reason"])
	unset := "unset"
	svc.EXPECT().UpdateDevice(gomock.Any(), id, db.UpdateDeviceInput{
		Tags: &[]string{}, ManualDeviceType: &unset, ManualOSFamily: &unset,
	}).Return(makeDevice(id, name), nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/devices/"+id.String(),
		strings.NewReader(`{"tags":[],"manual_os_family":"unset","manual_device_type":"unset"}`)))
	require.Equal(t, http.StatusOK, w.Code)
}

func TestUpdateDeviceSettingsInvalid(t *testing.T) {
	h, _, ctrl := newDeviceHandlerWithMock(t)
	defer ctrl.Finish()
	r := newDeviceRouter(h)
	for _, body := range []string{
		`{"name":" "}`, `{"name":"` + strings.Repeat("a", maxDeviceName+1) + `"}`,
		`{"tags":[""]}`, `{"tags":[" lab","lab"]}`, `{"tags":["SLOW-SCAN"]}`, `{"tags":[null]}`,
		`{"manual_device_type":"not-a-type"}`, `{"manual_device_type_reason":"why"}`,
		`{"manual_device_type":"unset","manual_device_type_reason":"why"}`,
		`{"manual_os_family":"mystery"}`, `{"manual_os_name":"Orphan"}`,
		`{"manual_os_family":"unset","manual_os_version":"1"}`,
		`{"manual_os_family":"Linux","manual_os_reason":"` + strings.Repeat("é", maxOverrideReasonLength+1) + `"}`,
		`{"manual_os_family":"Linux","manual_os_name":"` + strings.Repeat("a", maxOSInfoLength+1) + `"}`,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/devices/"+uuid.NewString(), strings.NewReader(body)))
		assert.Equal(t, http.StatusBadRequest, w.Code, body)
	}
}
