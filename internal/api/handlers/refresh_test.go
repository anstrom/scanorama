package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/scanning"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

type mockRefresh struct {
	start  func(*uuid.UUID) (services.RefreshStatus, error)
	status func() services.RefreshStatus
	stop   func() services.RefreshStatus
}

func (m mockRefresh) Start(_ context.Context, id *uuid.UUID) (services.RefreshStatus, error) {
	return m.start(id)
}
func (m mockRefresh) Status() services.RefreshStatus              { return m.status() }
func (m mockRefresh) Stop(context.Context) services.RefreshStatus { return m.stop() }

func refreshRequest(t *testing.T, service mockRefresh, method, body string, want int) map[string]any {
	t.Helper()
	h := NewRefreshHandler(service, createTestLogger())
	router := mux.NewRouter()
	const path = "/api/v1/refresh"
	router.HandleFunc(path, h.Start).Methods(http.MethodPost)
	router.HandleFunc(path, h.Status).Methods(http.MethodGet)
	router.HandleFunc(path, h.Stop).Methods(http.MethodDelete)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	require.Equal(t, want, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func TestRefreshHandler(t *testing.T) {
	id := uuid.New()
	service := mockRefresh{
		start: func(network *uuid.UUID) (services.RefreshStatus, error) {
			return services.RefreshStatus{State: "discovering", NetworkID: network}, nil
		},
		status: func() services.RefreshStatus { return services.RefreshStatus{State: "scanning", ScansQueued: 3} },
		stop:   func() services.RefreshStatus { return services.RefreshStatus{State: "stopped"} },
	}
	for _, body := range []string{"", "{}"} {
		raw := refreshRequest(t, service, http.MethodPost, body, http.StatusAccepted)
		assert.Nil(t, raw["network_id"])
		assert.Equal(t, "discovering", raw["state"])
	}
	raw := refreshRequest(t, service, http.MethodPost, `{"network_id":"`+id.String()+`"}`, http.StatusAccepted)
	assert.Equal(t, id.String(), raw["network_id"])
	raw = refreshRequest(t, service, http.MethodGet, "", http.StatusOK)
	assert.Equal(t, "scanning", raw["state"])
	assert.Equal(t, float64(3), raw["scans_queued"])
	for _, key := range []string{"network_id", "started_at", "finished_at", "networks_total", "networks_done",
		"networks_failed", "scans_done", "scans_failed", "error"} {
		assert.Contains(t, raw, key)
	}
	raw = refreshRequest(t, service, http.MethodDelete, "", http.StatusOK)
	assert.Equal(t, "stopped", raw["state"])
}

func TestRefreshHandlerErrors(t *testing.T) {
	for _, body := range []string{"{", "null", "[]", "{} {}", `{"network_id":"bad"}`, `{"network":1}`} {
		refreshRequest(t, mockRefresh{}, http.MethodPost, body, http.StatusBadRequest)
	}
	for _, tc := range []struct {
		err  error
		code int
	}{
		{apierrors.NewScanError(apierrors.CodeValidation, "inactive"), http.StatusBadRequest},
		{apierrors.ErrNotFound("network"), http.StatusNotFound},
		{apierrors.ErrConflictWithReason("refresh", "running"), http.StatusConflict},
		{errors.New("database failure"), http.StatusInternalServerError},
	} {
		service := mockRefresh{start: func(*uuid.UUID) (services.RefreshStatus, error) {
			return services.RefreshStatus{}, tc.err
		}}
		refreshRequest(t, service, http.MethodPost, "{}", tc.code)
	}
}

// Hold the only queue slot without running any worker. Once the worker
// takes the blocker, the discovery can enter the queue. Canceling the
// refresh must then leave the discovery itself registered.
func TestRefreshDiscoveryWaitsForCapacity(t *testing.T) {
	h, _, store, ctrl := newNetworkHandlerWithDiscovery(t)
	defer ctrl.Finish()
	queue := scanning.NewScanQueue(1, 1)
	defer queue.Stop()
	blocker := &blockingJob{release: make(chan struct{})}
	defer close(blocker.release)
	require.NoError(t, queue.Submit(blocker))
	h.WithDiscovery(store, discovery.NewEngine(nil)).WithScanQueue(queue)
	network := testNetwork(uuid.New(), "fixture", "192.0.2.0/24", db.DiscoveryMethodTCP)
	job := &db.DiscoveryJob{ID: uuid.New()}
	store.EXPECT().CreateDiscoveryJob(gomock.Any(), db.CreateDiscoveryJobInput{
		Networks: []string{network.CIDR.String()}, NetworkID: &network.ID, Method: db.DiscoveryMethodTCP,
	}).Return(job, nil)
	store.EXPECT().StartDiscoveryJob(gomock.Any(), job.ID).Return(nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	defer func() { _ = h.runs.Stop(job.ID, func() error { return nil }) }()
	go func() { result <- h.DiscoverForRefresh(ctx, network) }()
	require.Eventually(t, func() bool { return h.runs.Running(job.ID) }, time.Second, time.Millisecond)
	queue.Start(t.Context())
	require.Eventually(t, func() bool { return queue.Stats().TotalSubmitted == 2 }, time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	assert.True(t, h.runs.Running(job.ID))
}
