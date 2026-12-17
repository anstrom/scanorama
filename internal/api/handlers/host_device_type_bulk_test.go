package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/devicetype"
)

func bulkDeviceTypeRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/bulk/device-type", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestHostHandler_BulkSetDeviceType_SetsManual(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	a, b := uuid.New(), uuid.New()
	store.EXPECT().BulkSetDeviceType(gomock.Any(), []uuid.UUID{a, b}, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ []uuid.UUID, typ *devicetype.Type) (int64, error) {
			require.NotNil(t, typ)
			assert.Equal(t, devicetype.SmartHome, *typ)
			return 2, nil
		})

	w := httptest.NewRecorder()
	h.BulkSetDeviceType(w, bulkDeviceTypeRequest(
		fmt.Sprintf(`{"host_ids":[%q,%q],"device_type":"smart_home"}`, a, b)))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.EqualValues(t, 2, raw["updated"])
	assert.Equal(t, "smart_home", raw["device_type"])
}

func TestHostHandler_BulkSetDeviceType_Automatic(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	a := uuid.New()
	store.EXPECT().BulkSetDeviceType(gomock.Any(), []uuid.UUID{a}, gomock.Nil()).Return(int64(1), nil)

	w := httptest.NewRecorder()
	h.BulkSetDeviceType(w, bulkDeviceTypeRequest(fmt.Sprintf(`{"host_ids":[%q],"device_type":"automatic"}`, a)))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "automatic", raw["device_type"])
}

func TestHostHandler_BulkSetDeviceType_BadRequest(t *testing.T) {
	tooMany := make([]string, maxBulkHostIDs+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("%q", uuid.New())
	}
	id := uuid.New().String()
	cases := map[string]string{
		"empty host_ids":    `{"host_ids":[],"device_type":"nas"}`,
		"missing host_ids":  `{"device_type":"nas"}`,
		"too many host_ids": `{"host_ids":[` + strings.Join(tooMany, ",") + `],"device_type":"nas"}`,
		"bad uuid":          `{"host_ids":["nope"],"device_type":"nas"}`,
		"unknown type":      `{"host_ids":["` + id + `"],"device_type":"toaster"}`,
		"missing type":      `{"host_ids":["` + id + `"]}`,
		"not json":          `{`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			w := httptest.NewRecorder()
			h.BulkSetDeviceType(w, bulkDeviceTypeRequest(body))
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}

func TestHostHandler_BulkSetDeviceType_ServiceError(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	store.EXPECT().BulkSetDeviceType(gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(0), assert.AnError)

	w := httptest.NewRecorder()
	h.BulkSetDeviceType(w, bulkDeviceTypeRequest(fmt.Sprintf(`{"host_ids":[%q],"device_type":"nas"}`, uuid.New())))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
