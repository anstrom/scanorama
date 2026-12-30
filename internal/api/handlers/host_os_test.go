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
	"github.com/anstrom/scanorama/internal/errors"
)

func hostOSRequest(hostID, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPut, "/api/v1/hosts/"+hostID+"/os", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	return mux.SetURLVars(req, map[string]string{"id": hostID})
}

func strPtr(s string) *string { return &s }

func TestHostHandler_SetHostOS_Manual(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	acc := 100
	store.EXPECT().SetOS(gomock.Any(), hostID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ uuid.UUID, os *db.ManualOS) (*db.Host, error) {
			require.NotNil(t, os)
			assert.Equal(t, db.ManualOS{Family: "iOS", Name: "Apple tvOS", Version: "17"}, *os)
			return &db.Host{
				ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.40")}, Status: db.HostStatusUp,
				OSFamily: strPtr("iOS"), OSName: strPtr("Apple tvOS"), OSVersion: strPtr("17"),
				OSSource: strPtr("manual"), OSConfidence: &acc,
				OSDetails: db.JSONB(
					`{"name":"Microsoft Xbox 360 Dashboard","os_family":"Embedded","family":"Xbox 360"}`),
			}, nil
		})

	w := httptest.NewRecorder()
	h.SetHostOS(w, hostOSRequest(hostID.String(), `{"family":"iOS","name":"Apple tvOS","version":"17"}`))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "iOS", raw["os_family"])
	assert.Equal(t, "Apple tvOS", raw["os_name"])
	assert.Equal(t, "17", raw["os_version_detail"])
	assert.Equal(t, "manual", raw["os_source"])
	assert.NotContains(t, raw, "os_confidence", "nmap's accuracy does not describe a manual OS")
	detected, ok := raw["os_detected"].(map[string]any)
	require.True(t, ok, "nmap's match is reported next to a manual OS")
	assert.Equal(t, "Microsoft Xbox 360 Dashboard", detected["name"])
	assert.Equal(t, "Embedded", detected["family"])
	assert.EqualValues(t, 100, detected["confidence"])
}

func TestHostHandler_SetHostOS_Reason(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	store.EXPECT().SetOS(gomock.Any(), hostID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ uuid.UUID, os *db.ManualOS) (*db.Host, error) {
			require.NotNil(t, os)
			assert.Equal(t, "AirPlay on 7000/tcp", os.Reason, "the reason is trimmed and passed on")
			return &db.Host{
				ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.42")},
				OSFamily: strPtr("iOS"), OSSource: strPtr("manual"),
				OSDetails: db.JSONB(`{"manual_reason":"AirPlay on 7000/tcp"}`),
			}, nil
		})

	w := httptest.NewRecorder()
	h.SetHostOS(w, hostOSRequest(hostID.String(), `{"family":"iOS","reason":" AirPlay on 7000/tcp "}`))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "AirPlay on 7000/tcp", raw["os_reason"])
}

func TestManualOSReason_OnlyForAManualOS(t *testing.T) {
	r := HostResponse{}
	populateOSFields(&r, &db.Host{OSFamily: strPtr("Linux"), OSDetails: db.JSONB(`{"manual_reason":"stale"}`)})
	assert.Empty(t, r.OSReason, "a detected OS has no reason")
	assert.Empty(t, manualOSReason(&db.Host{OSDetails: db.JSONB(`not json`)}))
}

func TestHostHandler_SetHostOS_Automatic(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	acc := 90
	store.EXPECT().SetOS(gomock.Any(), hostID, gomock.Nil()).Return(&db.Host{
		ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.41")},
		OSFamily: strPtr("Linux"), OSConfidence: &acc,
		OSDetails: db.JSONB(`{"name":"Linux 5.4","os_family":"Linux"}`),
	}, nil)

	w := httptest.NewRecorder()
	h.SetHostOS(w, hostOSRequest(hostID.String(), `{"automatic":true}`))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.NotContains(t, raw, "os_source")
	assert.NotContains(t, raw, "os_detected", "a detected OS is the match itself")
	assert.EqualValues(t, 90, raw["os_confidence"])
}

func TestHostHandler_SetHostOS_Confirm(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	longName := strings.Repeat("x", maxOSNameLength)
	seen := db.SeenOS{Family: "Linux", Name: longName, Version: "5.4"}
	store.EXPECT().ConfirmOS(gomock.Any(), hostID, seen).Return(&db.Host{
		ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.43")},
		OSFamily: strPtr("Linux"), OSName: &longName, OSSource: strPtr("confirmed"),
		OSDetails: db.JSONB(`{"name":"Linux 5.4","os_family":"Linux","accuracy":91}`),
	}, nil)

	w := httptest.NewRecorder()
	h.SetHostOS(w, hostOSRequest(hostID.String(),
		`{"confirm":true,"family":"Linux","name":"`+longName+`","version":"5.4"}`))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "confirmed", raw["os_source"])
	assert.Equal(t, longName, raw["os_name"])
	assert.NotContains(t, raw, "os_reason")
	detected, ok := raw["os_detected"].(map[string]any)
	require.True(t, ok, "nmap's match is reported next to a confirmed OS")
	assert.EqualValues(t, 91, detected["confidence"])
}

func TestHostHandler_SetHostOS_ConfirmErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"no detected OS", errors.ErrConflictWithReason("host", "it has no detected OS"), http.StatusConflict},
		{"not found", errors.ErrNotFoundWithID("host", "x"), http.StatusNotFound},
		{"database error", assert.AnError, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			hostID := uuid.New()
			store.EXPECT().ConfirmOS(gomock.Any(), hostID, db.SeenOS{Family: "Linux"}).Return(nil, tc.err)

			w := httptest.NewRecorder()
			h.SetHostOS(w, hostOSRequest(hostID.String(), `{"confirm":true,"family":"Linux"}`))
			assert.Equal(t, tc.want, w.Code)
		})
	}
}

func TestHostHandler_SetHostOS_BadRequest(t *testing.T) {
	long := strings.Repeat("x", maxOSVersionLength+1)
	longReason := strings.Repeat("x", maxOverrideReasonLength+1)
	cases := map[string]string{
		"missing family and name": `{"name":" "}`,
		"automatic with a family": `{"automatic":true,"family":"Linux"}`,
		"name too long":           `{"family":"Linux","name":"` + strings.Repeat("x", maxOSNameLength+1) + `"}`,
		"version too long":        `{"family":"Linux","version":"` + long + `"}`,
		"confirm without an OS":   `{"confirm":true}`,
		"confirm with a reason":   `{"confirm":true,"family":"Linux","reason":"x"}`,
		"confirm and automatic":   `{"confirm":true,"automatic":true}`,
		"unknown field":           `{"family":"Linux","os":"x"}`,
		"automatic with a reason": `{"automatic":true,"reason":"x"}`,
		"reason too long":         `{"family":"Linux","reason":"` + longReason + `"}`,
		"not json":                `{`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			w := httptest.NewRecorder()
			h.SetHostOS(w, hostOSRequest(uuid.New().String(), body))
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}

	t.Run("bad id", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		w := httptest.NewRecorder()
		h.SetHostOS(w, hostOSRequest("nope", `{"family":"Linux"}`))
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestHostHandler_SetHostOS_ServiceErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"unknown family", errors.NewScanError(errors.CodeValidation, "unknown OS family"), http.StatusBadRequest},
		{"not found", errors.ErrNotFoundWithID("host", "x"), http.StatusNotFound},
		{"database error", assert.AnError, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			hostID := uuid.New()
			store.EXPECT().SetOS(gomock.Any(), hostID, gomock.Any()).Return(nil, tc.err)

			w := httptest.NewRecorder()
			h.SetHostOS(w, hostOSRequest(hostID.String(), `{"family":"Plan 9"}`))
			assert.Equal(t, tc.want, w.Code)
		})
	}
}

func bulkOSRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/bulk/os", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestHostHandler_BulkSetHostOS(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	a, b := uuid.New(), uuid.New()
	want := &db.ManualOS{Family: "Embedded", Name: "Shelly", Reason: "known"}
	store.EXPECT().BulkSetOS(gomock.Any(), []uuid.UUID{a, b}, want).
		Return(int64(2), nil)

	w := httptest.NewRecorder()
	h.BulkSetHostOS(w, bulkOSRequest(fmt.Sprintf(
		`{"host_ids":[%q,%q],"family":"Embedded","name":"Shelly","reason":" known "}`, a, b)))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.EqualValues(t, 2, raw["updated"])
}

func TestHostHandler_BulkSetHostOS_Automatic(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	a := uuid.New()
	store.EXPECT().BulkSetOS(gomock.Any(), []uuid.UUID{a}, gomock.Nil()).Return(int64(1), nil)

	w := httptest.NewRecorder()
	h.BulkSetHostOS(w, bulkOSRequest(fmt.Sprintf(`{"host_ids":[%q],"automatic":true}`, a)))
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestHostHandler_BulkSetHostOS_BadRequest(t *testing.T) {
	cases := map[string]string{
		"empty host_ids":        `{"host_ids":[],"family":"Linux"}`,
		"bad uuid":              `{"host_ids":["nope"],"family":"Linux"}`,
		"missing family":        fmt.Sprintf(`{"host_ids":[%q]}`, uuid.New()),
		"reason with automatic": fmt.Sprintf(`{"host_ids":[%q],"automatic":true,"reason":"x"}`, uuid.New()),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			w := httptest.NewRecorder()
			h.BulkSetHostOS(w, bulkOSRequest(body))
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}

func TestHostHandler_BulkSetHostOS_ServiceError(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	store.EXPECT().BulkSetOS(gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(0), assert.AnError)

	w := httptest.NewRecorder()
	h.BulkSetHostOS(w, bulkOSRequest(fmt.Sprintf(`{"host_ids":[%q],"family":"Linux"}`, uuid.New())))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestDetectedOS_PrefersTheAccuracyRecordedWithTheMatch(t *testing.T) {
	stale := 100
	got := detectedOS(&db.Host{
		OSConfidence: &stale,
		OSDetails:    db.JSONB(`{"name":"Windows 10","os_family":"Windows","method":"nmap","accuracy":60}`),
	})
	require.NotNil(t, got)
	require.NotNil(t, got.Confidence)
	assert.Equal(t, 60, *got.Confidence)

	assert.Nil(t, detectedOS(&db.Host{OSDetails: db.JSONB(`{"family":"Linux"}`)}), "no match recorded")
}

func TestHostHandler_BulkSetHostOS_AllMatching(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	ids := []uuid.UUID{uuid.New()}
	store.EXPECT().ListHostIDs(gomock.Any(), gomock.Any(), maxBulkHostIDs+1).Return(ids, nil)
	store.EXPECT().BulkSetOS(gomock.Any(), ids, gomock.Any()).Return(int64(1), nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/bulk/os?vendor=shelly",
		bytes.NewReader([]byte(`{"all_matching":true,"family":"Embedded"}`)))
	w := httptest.NewRecorder()
	h.BulkSetHostOS(w, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestHostHandler_OSNameLimit(t *testing.T) {
	for _, mode := range []string{"manual", "confirm", "bulk"} {
		t.Run(mode, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			id := uuid.New()
			name := strings.Repeat("ø", 120)
			host := &db.Host{ID: id, IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.44")}}
			os := &db.ManualOS{Family: "Linux", Name: name}
			switch mode {
			case "manual":
				store.EXPECT().SetOS(gomock.Any(), id, os).Return(host, nil)
			case "confirm":
				store.EXPECT().ConfirmOS(gomock.Any(), id, db.SeenOS{Family: "Linux", Name: name}).Return(host, nil)
			case "bulk":
				store.EXPECT().BulkSetOS(gomock.Any(), []uuid.UUID{id}, os).Return(int64(1), nil)
			}
			send := func(label string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				if mode == "bulk" {
					h.BulkSetHostOS(w, bulkOSRequest(fmt.Sprintf(
						`{"host_ids":[%q],"family":"Linux","name":" %s "}`, id, label)))
				} else {
					h.SetHostOS(w, hostOSRequest(id.String(), fmt.Sprintf(
						`{"family":"Linux","name":" %s ","confirm":%t}`, label, mode == "confirm")))
				}
				return w
			}
			w := send(name)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			w = send(name + "ø")
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "OS name must be at most 120 characters")
		})
	}
}

func TestSMBIsNotANmapGuess(t *testing.T) {
	for _, details := range []string{
		`{"name":"Windows Server","method":"smb"}`, `{"name":"Windows Server"}`,
	} {
		var response HostResponse
		populateOSFields(&response, &db.Host{OSSource: new("manual"), OSMethod: new("smb"), OSDetails: []byte(details)})
		assert.Nil(t, response.OSDetected)
	}
}

func TestHostHandler_SetFirmware(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	id := uuid.New()
	store.EXPECT().SetOS(gomock.Any(), id, &db.ManualOS{Name: "DSM", Version: "7.2"}).Return(
		&db.Host{ID: id, OSName: new("DSM"), OSVersion: new("7.2"), OSSource: new("manual")}, nil)
	w := httptest.NewRecorder()
	h.SetHostOS(w, hostOSRequest(id.String(), `{"name":"DSM","version":"7.2"}`))
	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "DSM", raw["os_name"])
	assert.NotContains(t, raw, "os_family")
}
