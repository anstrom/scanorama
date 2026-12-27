package handlers

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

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
		"total": 120.0,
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
