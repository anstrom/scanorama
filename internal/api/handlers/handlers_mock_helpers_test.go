package handlers

import (
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

// notFoundErr returns a DatabaseError with CodeNotFound, matching what the
// real DB layer returns and what errors.IsNotFound() detects.
func notFoundErr(resource, id string) error {
	return errors.NewDatabaseError(errors.CodeNotFound, fmt.Sprintf("%s %s not found", resource, id))
}

// conflictErr returns a DatabaseError with CodeConflict.
func conflictErr(resource, msg string) error {
	return errors.NewDatabaseError(errors.CodeConflict, fmt.Sprintf("%s: %s", resource, msg))
}

// ── helpers ──────────────────────────────────────────────────────────────────

func newScanHandlerWithMock(t *testing.T) (*ScanHandler, *mocks.MockScanServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockScanServicer(ctrl)
	h := NewScanHandler(store, createTestLogger(), metrics.NewRegistry()).
		WithHostNames(services.NewHostNamer(stubHostIdentities{}, nil))
	return h, store, ctrl
}

func newScheduleHandlerWithMock(t *testing.T) (*ScheduleHandler, *mocks.MockScheduleServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockScheduleServicer(ctrl)
	h := NewScheduleHandler(store, createTestLogger(), metrics.NewRegistry())
	return h, store, ctrl
}

func newDiscoveryHandlerWithMock(t *testing.T) (*DiscoveryHandler, *mocks.MockDiscoveryStore, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockDiscoveryStore(ctrl)
	h := NewDiscoveryHandler(store, createTestLogger(), metrics.NewRegistry())
	return h, store, ctrl
}

func newHostHandlerWithMock(t *testing.T) (*HostHandler, *mocks.MockHostServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockHostServicer(ctrl)
	h := NewHostHandler(store, createTestLogger(), metrics.NewRegistry()).
		WithHostIdentities(mockHostIdentities{})
	return h, store, ctrl
}

func newProfileHandlerWithMock(t *testing.T) (*ProfileHandler, *mocks.MockProfileServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := mocks.NewMockProfileServicer(ctrl)
	h := NewProfileHandler(store, createTestLogger(), metrics.NewRegistry())
	return h, store, ctrl
}

func newNetworkHandlerWithMock(t *testing.T) (*NetworkHandler, *mocks.MockNetworkServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	svc := mocks.NewMockNetworkServicer(ctrl)
	h := NewNetworkHandler(svc, createTestLogger(), metrics.NewRegistry())
	return h, svc, ctrl
}

// routerWithID wraps a handler in a mux router that provides the {id} path variable.
//
//nolint:gocritic,unparam // unnamedResult: second return is the pattern string, used as path by some callers
func routerWithID(method, pattern string, hf http.HandlerFunc) (*mux.Router, string) {
	r := mux.NewRouter()
	r.HandleFunc(pattern, hf).Methods(method)
	return r, pattern
}

func makeScan(id uuid.UUID, name, status, scanType string) *db.Scan {
	now := time.Now()
	return &db.Scan{
		ID:        id,
		Name:      name,
		Status:    status,
		ScanType:  scanType,
		Targets:   []string{"192.168.1.0/24"},
		Ports:     "22,80,443",
		CreatedAt: now,
		UpdatedAt: now,
	}
}

func makeSchedule(id uuid.UUID, name string) *db.Schedule {
	now := time.Now()
	cronExpr := "0 * * * *"
	return &db.Schedule{
		ID:             id,
		Name:           name,
		Enabled:        true,
		CronExpression: cronExpr,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func makeDiscoveryJob(id uuid.UUID, method, status string) *db.DiscoveryJob {
	now := time.Now()
	_, ipNet, _ := net.ParseCIDR("192.168.1.0/24")
	return &db.DiscoveryJob{
		ID:        id,
		Network:   db.NetworkAddr{IPNet: *ipNet},
		Method:    method,
		Status:    status,
		CreatedAt: now,
	}
}

func makeHost(id uuid.UUID, ip string) *db.Host {
	addr := db.IPAddr{}
	_ = addr.Scan(ip)
	now := time.Now()
	hostname, source := "host.example.com", db.HostnameSourcePTR
	return &db.Host{
		ID:        id,
		IPAddress: addr,
		Hostname:  &hostname, HostnameSource: &source,
		Status:    "up",
		FirstSeen: now,
		LastSeen:  now,
	}
}

func makeNetwork(id uuid.UUID, name, cidr string) *db.Network {
	_, ipNet, _ := net.ParseCIDR(cidr)
	now := time.Now()
	return &db.Network{
		ID:              id,
		Name:            name,
		CIDR:            db.NetworkAddr{IPNet: *ipNet},
		DiscoveryMethod: "ping",
		IsActive:        true,
		ScanEnabled:     true,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func makeNetworkExclusion(id uuid.UUID, networkID *uuid.UUID, cidr string) *db.NetworkExclusion {
	now := time.Now()
	reason := "test exclusion"
	return &db.NetworkExclusion{
		ID:           id,
		NetworkID:    networkID,
		ExcludedCIDR: cidr,
		Reason:       &reason,
		Enabled:      true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

func makeProfile(id, name string) *db.ScanProfile {
	now := time.Now()
	return &db.ScanProfile{
		ID:        id,
		Name:      name,
		ScanType:  "connect",
		Ports:     "22,80,443",
		CreatedAt: now,
		UpdatedAt: now,
	}
}
