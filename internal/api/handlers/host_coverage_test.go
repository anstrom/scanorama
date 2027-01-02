package handlers

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

func TestHostHandler_GetHostCoverage(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	svc.EXPECT().HostCoverage(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.HostFilters) (*db.HostCoverage, error) {
			assert.Equal(t, "up", f.Status)
			assert.Equal(t, "nas", f.Search)
			require.NotNil(t, f.Expr)
			assert.True(t, f.Expr.NeedsNames())
			return &db.HostCoverage{
				OSGeneral: 60, OSUndetermined: 12,
				Total: 120, MissingName: 24, MissingOS: 9, MissingDeviceType: 30, MissingMAC: 0,
				MissingPorts: 4, MissingServices: 11, NotPortScannedRecently: 17, WithOpenPorts: 90,
				Score: db.KnowledgeScoreStats{
					Average: 41.5, Band0to25: 8, Band25to50: 12, Band50to75: 60, Band75to100: 40,
				},
			}, nil
		})

	filter := url.QueryEscape(`{"field":"missing","cmp":"is","value":"name"}`)
	w := httptest.NewRecorder()
	h.GetHostCoverage(w, httptest.NewRequest(http.MethodGet,
		"/api/v1/hosts/coverage?status=up&search=nas&filter="+filter, nil))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, map[string]any{
		"total": 120.0, "os_general": 60.0, "os_undetermined": 12.0,
		"missing": map[string]any{
			"name": 24.0, "os": 9.0, "device_type": 30.0, "mac": 0.0, "ports": 4.0, "services": 11.0,
		},
		"not_port_scanned_7d": 17.0,
		"with_open_ports":     90.0,
		"knowledge_score":     map[string]any{"0_25": 8.0, "25_50": 12.0, "50_75": 60.0, "75_100": 40.0},
		"avg_knowledge_score": 41.5,
	}, raw)
}

func TestHostHandler_GetHostCoverage_Errors(t *testing.T) {
	t.Run("invalid filter", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		for _, query := range []string{
			"status=bogus",
			"filter=%zz",
			"filter=" + url.QueryEscape(`{"field":"status","cmp":"is","value":"up"}`) + "&filter=invalid",
			"filter=" + url.QueryEscape(`{"field":"status","cmp":"is","value":"up","conditions":[]}`),
			"filter=" + url.QueryEscape(`{"field":"missing","cmp":"is","value":"vendor"}`),
			"filter=" + url.QueryEscape(`{"field":"knowledge_score","cmp":"lt","value":"low"}`),
		} {
			w := httptest.NewRecorder()
			h.GetHostCoverage(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/coverage?"+query, nil))
			assert.Equal(t, http.StatusBadRequest, w.Code, query)
		}
	})
	for name, tt := range map[string]struct {
		err  error
		want int
	}{
		"deleted group":  {errors.NewScanError(errors.CodeValidation, "group does not exist"), http.StatusBadRequest},
		"database error": {stderrors.New("connection lost"), http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			h, svc, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			svc.EXPECT().HostCoverage(gomock.Any(), gomock.Any()).Return(nil, tt.err)
			w := httptest.NewRecorder()
			h.GetHostCoverage(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/coverage", nil))
			assert.Equal(t, tt.want, w.Code)
		})
	}
}

func TestHostHandler_GetHostCoverageDetails(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	first, second := uuid.New(), uuid.New()
	svc.EXPECT().HostCoverageDetails(gomock.Any(), []uuid.UUID{first, second}).Return([]db.HostCoverageDetail{
		{HostID: first, OpenPorts: 5, IdentifiedPorts: 3, GuessedPorts: 1, Certificates: 2},
	}, nil)

	w := httptest.NewRecorder()
	h.GetHostCoverageDetails(w, httptest.NewRequest(http.MethodGet,
		"/api/v1/hosts/coverage/details?ids="+first.String()+","+second.String(), nil))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, map[string]any{"hosts": []any{map[string]any{
		"host_id": first.String(), "open_ports": 5.0, "identified_ports": 3.0,
		"guessed_ports": 1.0, "certificates": 2.0,
	}}}, raw)
}

func TestHostHandler_GetHostCoverageDetails_Errors(t *testing.T) {
	get := func(h *HostHandler, query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.GetHostCoverageDetails(w,
			httptest.NewRequest(http.MethodGet, "/api/v1/hosts/coverage/details"+query, nil))
		return w
	}
	t.Run("bad ids", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		tooMany := strings.Repeat(uuid.NewString()+",", maxCoverageDetailHosts) + uuid.NewString()
		for _, query := range []string{"", "?ids=", "?ids=nope", "?ids=" + uuid.NewString() + ",", "?ids=" + tooMany} {
			assert.Equal(t, http.StatusBadRequest, get(h, query).Code, query)
		}
	})
	t.Run("database error", func(t *testing.T) {
		h, svc, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().HostCoverageDetails(gomock.Any(), gomock.Any()).Return(nil, stderrors.New("connection lost"))
		assert.Equal(t, http.StatusInternalServerError, get(h, "?ids="+uuid.NewString()).Code)
	})
	t.Run("no such hosts", func(t *testing.T) {
		h, svc, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().HostCoverageDetails(gomock.Any(), gomock.Any()).Return(nil, nil)
		w := get(h, "?ids="+uuid.NewString())
		assert.Equal(t, "{\"hosts\":[]}\n", w.Body.String())
	})
}
