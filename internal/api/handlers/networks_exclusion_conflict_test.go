package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestNetworkHandler_CreateGlobalExclusion_Duplicate(t *testing.T) {
	h, svc, ctrl := newNetworkHandlerWithMock(t)
	defer ctrl.Finish()
	svc.EXPECT().
		AddExclusion(gomock.Any(), nil, "192.0.2.0/24", "").
		Return(nil, apierrors.NewScanError(apierrors.CodeConflict, "192.0.2.0/24 is already excluded"))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/exclusions",
		bytes.NewBufferString(`{"excluded_cidr":"192.0.2.0/24"}`))
	w := httptest.NewRecorder()
	h.CreateGlobalExclusion(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "192.0.2.0/24 is already excluded", resp["message"])
}
