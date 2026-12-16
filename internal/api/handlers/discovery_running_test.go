package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// alreadyRunningErr is what the repository returns when the partial unique
// index refuses a second running discovery job on a network.
func alreadyRunningErr() error {
	dbErr := errors.NewDatabaseError(errors.CodeConflict, db.ErrDiscoveryAlreadyRunning.Error())
	dbErr.Cause = fmt.Errorf("%w: duplicate key", db.ErrDiscoveryAlreadyRunning)
	return dbErr
}

// A second discovery start on a network whose discovery is still running is
// refused with 409, and the job created for it is deleted (#1307).
func TestNetworkHandler_StartNetworkDiscovery_AlreadyRunning(t *testing.T) {
	h, svc, store, ctrl := newNetworkHandlerWithDiscovery(t)
	defer ctrl.Finish()

	networkID := uuid.New()
	jobID := uuid.New()
	network := testNetwork(networkID, "Lab", "10.0.5.0/24", "tcp")
	pending := testDiscoveryJob(jobID, "10.0.5.0/24", "tcp", "pending", time.Now().UTC())

	svc.EXPECT().
		GetNetworkByID(gomock.Any(), networkID).
		Return(&services.NetworkWithExclusions{Network: network}, nil)
	gomock.InOrder(
		store.EXPECT().CreateDiscoveryJob(gomock.Any(), gomock.Any()).Return(pending, nil),
		store.EXPECT().StartDiscoveryJob(gomock.Any(), jobID).Return(alreadyRunningErr()),
		store.EXPECT().DeleteDiscoveryJob(gomock.Any(), jobID).Return(nil),
	)

	r := mux.NewRouter()
	r.HandleFunc("/networks/{id}/discover", h.StartNetworkDiscovery).Methods("POST")
	req := httptest.NewRequest("POST", "/networks/"+networkID.String()+"/discover", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusConflict, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, `network "Lab" already has a discovery job running; wait for it to finish or stop it`,
		raw["message"])
}

// The 409 still goes out when deleting the refused job fails: the job never
// ran, and the client must learn that discovery is already running.
func TestNetworkHandler_StartNetworkDiscovery_AlreadyRunningDeleteFails(t *testing.T) {
	h, svc, store, ctrl := newNetworkHandlerWithDiscovery(t)
	defer ctrl.Finish()

	networkID := uuid.New()
	jobID := uuid.New()
	network := testNetwork(networkID, "Lab", "10.0.5.0/24", "tcp")
	pending := testDiscoveryJob(jobID, "10.0.5.0/24", "tcp", "pending", time.Now().UTC())

	svc.EXPECT().
		GetNetworkByID(gomock.Any(), networkID).
		Return(&services.NetworkWithExclusions{Network: network}, nil)
	store.EXPECT().CreateDiscoveryJob(gomock.Any(), gomock.Any()).Return(pending, nil)
	store.EXPECT().StartDiscoveryJob(gomock.Any(), jobID).Return(alreadyRunningErr())
	store.EXPECT().DeleteDiscoveryJob(gomock.Any(), jobID).
		Return(errors.NewDatabaseError(errors.CodeDatabaseQuery, "db error"))

	r := mux.NewRouter()
	r.HandleFunc("/networks/{id}/discover", h.StartNetworkDiscovery).Methods("POST")
	req := httptest.NewRequest("POST", "/networks/"+networkID.String()+"/discover", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
}

// POST /discovery/{id}/start on a job whose network already has a running
// discovery job returns 409 and leaves the job pending.
func TestDiscoveryHandler_StartDiscovery_NetworkAlreadyRunning(t *testing.T) {
	h, store, ctrl := newDiscoveryHandlerMock(t)
	defer ctrl.Finish()

	jobID := uuid.New()
	job := buildDiscoveryJob(jobID, db.DiscoveryJobStatusPending, time.Now().UTC())
	gomock.InOrder(
		store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).Return(job, nil),
		store.EXPECT().StartDiscoveryJob(gomock.Any(), jobID).Return(alreadyRunningErr()),
	)

	r := mux.NewRouter()
	r.HandleFunc("/discovery/{id}/start", h.StartDiscovery).Methods("POST")
	req := httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/start", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusConflict, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "network 10.0.0.0/16 already has a discovery job running; wait for it to finish or stop it",
		raw["message"])
}

// A run started from a network is registered with the discovery handler's
// runs, so POST /discovery/{id}/stop cancels it rather than only ending the
// row while nmap keeps going.
func TestNetworkDiscoveryRun_StoppableThroughDiscoveryHandler(t *testing.T) {
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)
	svc := mocks.NewMockNetworkServicer(ctrl)

	dh := NewDiscoveryHandler(store, createTestLogger(), nil)
	// The queue is never started, so the submitted run waits in it and the
	// test controls it without nmap.
	nh := NewNetworkHandler(svc, createTestLogger(), nil).
		WithDiscovery(store, discovery.NewEngine(nil)).
		WithDiscoveryRuns(dh.Runs()).
		WithScanQueue(scanning.NewScanQueue(1, 1))

	networkID := uuid.New()
	jobID := uuid.New()
	now := time.Now().UTC()
	svc.EXPECT().
		GetNetworkByID(gomock.Any(), networkID).
		Return(&services.NetworkWithExclusions{Network: testNetwork(networkID, "Lab", "127.0.5.0/28", "ping")}, nil)
	store.EXPECT().CreateDiscoveryJob(gomock.Any(), gomock.Any()).
		Return(testDiscoveryJob(jobID, "127.0.5.0/28", "ping", "pending", now), nil)
	store.EXPECT().StartDiscoveryJob(gomock.Any(), jobID).Return(nil)
	store.EXPECT().GetDiscoveryJob(gomock.Any(), jobID).
		Return(testDiscoveryJob(jobID, "127.0.5.0/28", "ping", "running", now), nil)

	r := mux.NewRouter()
	r.HandleFunc("/networks/{id}/discover", nh.StartNetworkDiscovery).Methods("POST")
	r.HandleFunc("/discovery/{id}/stop", dh.StopDiscovery).Methods("POST")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/networks/"+networkID.String()+"/discover", nil))
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	require.True(t, dh.Runs().running(jobID), "the network's run is visible to the stop endpoint")

	store.EXPECT().StopDiscoveryJob(gomock.Any(), jobID, "stopped by user").Return(nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/discovery/"+jobID.String()+"/stop", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.False(t, dh.Runs().running(jobID), "the stop canceled and unregistered the run")
}
