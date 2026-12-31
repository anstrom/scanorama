package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
)

// applicableExclusions sends GET /exclusions/applicable?targets=<targets>.
func applicableExclusions(h *NetworkHandler, targets string) *httptest.ResponseRecorder {
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/exclusions/applicable", h.GetApplicableExclusions).Methods(http.MethodGet)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/exclusions/applicable?targets="+url.QueryEscape(targets), nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestNetworkHandler_GetApplicableExclusions(t *testing.T) {
	t.Run("200 lists the exclusions of the targets", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().
			ApplicableExclusions(gomock.Any(), []string{"10.0.5.0/24", "10.0.6.1", "printer.lan"}).
			Return(db.ParseExclusionList([]string{"10.0.5.7", "10.0.6.0/28"}), nil)

		w := applicableExclusions(h, "10.0.5.0/24, 10.0.6.1,printer.lan")

		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{"exclusions":["10.0.5.7/32","10.0.6.0/28"]}`, w.Body.String())
	})

	t.Run("200 with no exclusions is an empty list, not null", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().ApplicableExclusions(gomock.Any(), []string{"10.0.5.1"}).Return(nil, nil)

		w := applicableExclusions(h, "10.0.5.1")

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "{\"exclusions\":[]}\n", w.Body.String())
	})

	t.Run("discovery gets only user exclusions", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().ApplicableUserExclusions(gomock.Any(), []string{"192.0.2.0/24"}).
			Return(db.ParseExclusionList([]string{"192.0.2.7"}), nil)

		w := httptest.NewRecorder()
		h.GetApplicableExclusions(w, httptest.NewRequest(http.MethodGet,
			"/api/v1/exclusions/applicable?targets=192.0.2.0/24&user_only=true", nil))

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{"exclusions":["192.0.2.7/32"]}`, w.Body.String())
	})

	for name, targets := range map[string]string{
		"no targets":       "",
		"only separators":  " , ,",
		"not a target":     "10.0.5.1,--script=evil",
		"too many targets": strings.Repeat("10.0.5.1,", 101),
	} {
		t.Run("400 "+name, func(t *testing.T) {
			h, _, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()

			w := applicableExclusions(h, targets)

			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		})
	}

	t.Run("500 on db error", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().ApplicableExclusions(gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("db error"))

		w := applicableExclusions(h, "10.0.5.1")

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
