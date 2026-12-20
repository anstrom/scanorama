// Package handlers provides HTTP request handlers for the Scanorama API.
// This file defines the narrow interfaces that each handler depends on,
// allowing unit tests to inject mocks without a live database.
package handlers

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/services"
)

// ScanServicer is the service-level interface consumed by ScanHandler.
// Starting a scan is not part of it: that goes through a ScanEnqueuer.
//
//go:generate go run go.uber.org/mock/mockgen -typed -destination mocks/mock_scan_servicer.go -package mocks github.com/anstrom/scanorama/internal/api/handlers ScanServicer
type ScanServicer interface {
	ListScans(ctx context.Context, filters db.ScanFilters, offset, limit int) ([]*db.Scan, int64, error)
	CreateScan(ctx context.Context, input db.CreateScanInput) (*db.Scan, error)
	GetScan(ctx context.Context, id uuid.UUID) (*db.Scan, error)
	UpdateScan(ctx context.Context, id uuid.UUID, input db.UpdateScanInput) (*db.Scan, error)
	DeleteScan(ctx context.Context, id uuid.UUID) error
	StopScan(ctx context.Context, id uuid.UUID, errMsg ...string) error
	CompleteScan(ctx context.Context, id uuid.UUID) error
	GetScanResults(ctx context.Context, scanID uuid.UUID, offset, limit int) ([]*db.ScanResult, int64, error)
	GetScanSummary(ctx context.Context, scanID uuid.UUID) (*db.ScanSummary, error)
	GetProfile(ctx context.Context, id string) (*db.ScanProfile, error)
	// GetScanDiff compares two scans of the same host and returns a structured diff.
	GetScanDiff(ctx context.Context, scanAID, scanBID uuid.UUID) (*db.ScanDiff, error)
	// GetScanActivity returns per-day scan counts for the last days UTC days.
	GetScanActivity(ctx context.Context, days int) ([]db.ScanActivityDay, error)
}

// ScanEnqueuer submits a pending scan for execution. The scan stays pending
// until a worker picks it up; a full queue is not an error.
type ScanEnqueuer interface {
	Enqueue(ctx context.Context, id uuid.UUID) (*db.Scan, error)
}

// ScheduleServicer is the service-level interface consumed by ScheduleHandler.
// It adds cron-expression validation (enforced inside CreateSchedule/UpdateSchedule)
// and a NextRun helper on top of the standard CRUD operations.
//
//go:generate go run go.uber.org/mock/mockgen -typed -destination mocks/mock_schedule_servicer.go -package mocks github.com/anstrom/scanorama/internal/api/handlers ScheduleServicer
type ScheduleServicer interface {
	ListSchedules(ctx context.Context, filters db.ScheduleFilters, offset, limit int) ([]*db.Schedule, int64, error)
	CreateSchedule(ctx context.Context, input db.CreateScheduleInput) (*db.Schedule, error)
	GetSchedule(ctx context.Context, id uuid.UUID) (*db.Schedule, error)
	UpdateSchedule(ctx context.Context, id uuid.UUID, input db.UpdateScheduleInput) (*db.Schedule, error)
	DeleteSchedule(ctx context.Context, id uuid.UUID) error
	EnableSchedule(ctx context.Context, id uuid.UUID) error
	DisableSchedule(ctx context.Context, id uuid.UUID) error
	// NextRun computes the next scheduled execution time for the given
	// schedule, or nil when it is disabled or never fires.
	NextRun(ctx context.Context, id uuid.UUID) (*time.Time, error)
	// ValidateReferences checks that the network and the scan profile a
	// schedule names exist. uuid.Nil skips the network; an empty or "auto"
	// profileID skips the profile.
	ValidateReferences(ctx context.Context, networkID uuid.UUID, profileID string) error
	// RunSchedule starts one run of an enabled schedule now. A disabled or
	// already running schedule is a conflict; services.ErrSchedulerUnavailable
	// means no scheduler is running.
	RunSchedule(ctx context.Context, id uuid.UUID) error
}

// DiscoveryStore is the subset of *db.DB used by DiscoveryHandler.
//
//go:generate go run go.uber.org/mock/mockgen -typed -destination mocks/mock_discovery_store.go -package mocks github.com/anstrom/scanorama/internal/api/handlers DiscoveryStore
type DiscoveryStore interface {
	ListDiscoveryJobs(ctx context.Context, filters db.DiscoveryFilters, offset, limit int) (
		[]*db.DiscoveryJob, int64, error)
	ListDiscoveryJobsByNetwork(ctx context.Context, networkID uuid.UUID, offset, limit int) (
		[]*db.DiscoveryJob, int64, error)
	CreateDiscoveryJob(ctx context.Context, input db.CreateDiscoveryJobInput) (*db.DiscoveryJob, error)
	GetDiscoveryJob(ctx context.Context, id uuid.UUID) (*db.DiscoveryJob, error)
	UpdateDiscoveryJob(ctx context.Context, id uuid.UUID, input db.UpdateDiscoveryJobInput) (*db.DiscoveryJob, error)
	DeleteDiscoveryJob(ctx context.Context, id uuid.UUID) error
	StartDiscoveryJob(ctx context.Context, id uuid.UUID) error
	StopDiscoveryJob(ctx context.Context, id uuid.UUID, reason string) error
	GetDiscoveryDiff(ctx context.Context, jobID uuid.UUID) (*db.DiscoveryDiff, error)
	CompareDiscoveryRuns(ctx context.Context, jobA, jobB uuid.UUID) (*db.DiscoveryCompareDiff, error)
}

// HostServicer is the service-level interface consumed by HostHandler.
//
//go:generate go run go.uber.org/mock/mockgen -typed -destination mocks/mock_host_servicer.go -package mocks github.com/anstrom/scanorama/internal/api/handlers HostServicer
type HostServicer interface {
	ListHosts(ctx context.Context, filters *db.HostFilters, offset, limit int) ([]*db.Host, int64, error)
	CreateHost(ctx context.Context, input db.CreateHostInput) (*db.Host, error)
	GetHost(ctx context.Context, id uuid.UUID) (*db.Host, error)
	UpdateHost(ctx context.Context, id uuid.UUID, input db.UpdateHostInput) (*db.Host, error)
	UpdateCustomName(ctx context.Context, id uuid.UUID, name *string) (*db.Host, error)
	SetDeviceType(ctx context.Context, id uuid.UUID, t *devicetype.Type, reason string) (*db.Host, error)
	ReclassifyDeviceType(ctx context.Context, id uuid.UUID) (*db.Host, error)
	BulkSetDeviceType(ctx context.Context, ids []uuid.UUID, t *devicetype.Type, reason string) (int64, error)
	SetOS(ctx context.Context, id uuid.UUID, os *db.ManualOS) (*db.Host, error)
	ListHostIDs(ctx context.Context, filters *db.HostFilters, limit int) ([]uuid.UUID, error)
	BulkSetOS(ctx context.Context, ids []uuid.UUID, os *db.ManualOS) (int64, error)
	DeleteHost(ctx context.Context, id uuid.UUID) error
	BulkDeleteHosts(ctx context.Context, ids []uuid.UUID) (int64, error)
	GetHostScans(ctx context.Context, hostID uuid.UUID, offset, limit int) ([]*db.Scan, int64, error)
	GetHostIdentityMatches(
		ctx context.Context, hostID uuid.UUID, offset, limit int,
	) ([]db.HostIdentityMatch, int64, error)
	GetHostIdentityDecisions(
		ctx context.Context, hostID uuid.UUID, offset, limit int,
	) ([]db.HostIdentityDecisionRecord, int64, error)
	GetHostAddressCandidates(
		ctx context.Context, hostID uuid.UUID, offset, limit int,
	) ([]db.HostAddressCandidate, int64, error)
	GetHostAddressDecisions(
		ctx context.Context, hostID uuid.UUID, offset, limit int,
	) ([]db.HostAddressDecisionRecord, int64, error)
	DecideHostIdentity(
		ctx context.Context, hostID, otherID uuid.UUID, decision db.HostIdentityDecision, actor db.DecisionActor,
	) error
	DecideHostAddressCandidate(
		ctx context.Context, hostID, candidateID uuid.UUID, decision db.HostAddressDecision, actor db.DecisionActor,
	) error
	GetHostObservations(ctx context.Context, hostID uuid.UUID, offset, limit int) (*db.HostObservationHistory, error)
	ListTags(ctx context.Context) ([]string, error)
	UpdateHostTags(ctx context.Context, id uuid.UUID, tags []string) error
	AddHostTags(ctx context.Context, id uuid.UUID, tags []string) error
	RemoveHostTags(ctx context.Context, id uuid.UUID, tags []string) error
	BulkUpdateTags(ctx context.Context, ids []uuid.UUID, tags []string, action string) (int64, error)
	GetHostGroups(ctx context.Context, hostID uuid.UUID) ([]db.HostGroupSummary, error)
	GetHostNetworks(ctx context.Context, hostID uuid.UUID) ([]*db.Network, error)
}

// ProfileServicer is the service-level interface consumed by ProfileHandler.
// It extends the basic CRUD contract with a CloneProfile operation.
//
//go:generate go run go.uber.org/mock/mockgen -typed -destination mocks/mock_profile_servicer.go -package mocks github.com/anstrom/scanorama/internal/api/handlers ProfileServicer
type ProfileServicer interface {
	ListProfiles(ctx context.Context, filters db.ProfileFilters, offset, limit int) ([]*db.ScanProfile, int64, error)
	CreateProfile(ctx context.Context, input db.CreateProfileInput) (*db.ScanProfile, error)
	GetProfile(ctx context.Context, id string) (*db.ScanProfile, error)
	UpdateProfile(ctx context.Context, id string, input db.UpdateProfileInput) (*db.ScanProfile, error)
	DeleteProfile(ctx context.Context, id string) error
	// CloneProfile creates a new user-owned profile that is a copy of the source
	// profile identified by fromID, assigned the given newName.
	CloneProfile(ctx context.Context, fromID string, newName string) (*db.ScanProfile, error)
	// GetProfileStats returns scan effectiveness statistics for a profile.
	GetProfileStats(ctx context.Context, id string) (*db.ProfileStats, error)
}

// NetworkServicer is the subset of *services.NetworkService used by NetworkHandler.
//
//go:generate go run go.uber.org/mock/mockgen -typed -destination mocks/mock_network_servicer.go -package mocks github.com/anstrom/scanorama/internal/api/handlers NetworkServicer
type NetworkServicer interface {
	ListNetworks(ctx context.Context, activeOnly bool) ([]*db.Network, error)
	GetNetworkByID(ctx context.Context, id uuid.UUID) (*services.NetworkWithExclusions, error)
	CreateNetwork(
		ctx context.Context, name, cidr, description, method string, active, scanEnabled bool,
	) (*db.Network, error)
	UpdateNetwork(
		ctx context.Context, id uuid.UUID, name, cidr, description, method string, active, scanEnabled bool,
	) (*db.Network, error)
	DeleteNetwork(ctx context.Context, id uuid.UUID) error
	AddExclusion(ctx context.Context, networkID *uuid.UUID, cidr, reason string) (*db.NetworkExclusion, error)
	RemoveExclusion(ctx context.Context, exclusionID uuid.UUID) error
	GetNetworkExclusions(ctx context.Context, networkID uuid.UUID) ([]*db.NetworkExclusion, error)
	GetGlobalExclusions(ctx context.Context) ([]*db.NetworkExclusion, error)
	ApplicableExclusions(ctx context.Context, targets []string) (db.ExclusionList, error)
	GetNetworkStats(ctx context.Context) (*services.NetworkStatsSummary, error)
}

// DeviceServicer is the service-level interface consumed by DeviceHandler.
//
//go:generate go run go.uber.org/mock/mockgen -typed -destination mocks/mock_device_servicer.go -package mocks github.com/anstrom/scanorama/internal/api/handlers DeviceServicer
type DeviceServicer interface {
	ListDevices(ctx context.Context) ([]db.DeviceSummary, error)
	ListAddressReviews(ctx context.Context, offset, limit int) ([]db.AddressReview, int64, error)
	CreateDevice(ctx context.Context, input db.CreateDeviceInput) (*db.Device, error)
	GetDeviceDetail(ctx context.Context, id uuid.UUID) (*db.DeviceDetail, error)
	UpdateDevice(ctx context.Context, id uuid.UUID, input db.UpdateDeviceInput) (*db.Device, error)
	DeleteDevice(ctx context.Context, id uuid.UUID) error
	CorrectDeviceAddress(ctx context.Context, sourceID, hostID uuid.UUID,
		change db.DeviceAddressCorrection, actor db.DecisionActor) (uuid.UUID, error)
	IdentifyHost(ctx context.Context, hostID uuid.UUID,
		change db.HostIdentification, actor db.DecisionActor) (uuid.UUID, error)
	PreviewDeviceMerge(ctx context.Context, sourceID, targetID uuid.UUID) (*db.DeviceMergePreview, error)
	MergeDevices(ctx context.Context, sourceID, targetID uuid.UUID,
		change db.DeviceMergeRequest, actor db.DecisionActor) error
	AttachHost(ctx context.Context, deviceID, hostID uuid.UUID) error
	DetachHost(ctx context.Context, deviceID, hostID uuid.UUID) error
	AcceptSuggestion(ctx context.Context, suggestionID uuid.UUID, actor db.DecisionActor) error
	DismissSuggestion(ctx context.Context, suggestionID uuid.UUID, actor db.DecisionActor) error
	GetDeviceAssignments(
		ctx context.Context, id uuid.UUID, offset, limit int,
	) ([]db.DeviceAddressAssignment, int64, error)
	GetDeviceObservations(
		ctx context.Context, id uuid.UUID, offset, limit int,
	) ([]db.DeviceObservation, int64, error)
	GetDeviceServiceHistory(
		ctx context.Context, id uuid.UUID, offset, limit int,
	) ([]db.DeviceServiceRecord, int64, error)
	GetDeviceDecisions(ctx context.Context, hostID uuid.UUID, offset, limit int) ([]db.DeviceDecision, int64, error)
}

// GroupServicer is the service-level interface consumed by GroupHandler.
//
//go:generate go run go.uber.org/mock/mockgen -typed -destination mocks/mock_group_servicer.go -package mocks github.com/anstrom/scanorama/internal/api/handlers GroupServicer
type GroupServicer interface {
	ListGroups(ctx context.Context) ([]*db.HostGroup, error)
	CreateGroup(ctx context.Context, input db.CreateGroupInput) (*db.HostGroup, error)
	GetGroup(ctx context.Context, id uuid.UUID) (*db.HostGroup, error)
	UpdateGroup(ctx context.Context, id uuid.UUID, input db.UpdateGroupInput) (*db.HostGroup, error)
	DeleteGroup(ctx context.Context, id uuid.UUID) error
	AddHostsToGroup(ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID) (int64, error)
	RemoveHostsFromGroup(ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID) (int64, error)
	GetGroupMembers(ctx context.Context, groupID uuid.UUID, offset, limit int) ([]*db.Host, int64, error)
}

// AlertServicer is the service-level interface consumed by AlertHandler.
type AlertServicer interface {
	ListAlertRules(ctx context.Context) ([]*db.AlertRule, error)
	ListAlertRulesForHost(ctx context.Context, hostID uuid.UUID) ([]*db.AlertRule, error)
	CreateAlertRule(ctx context.Context, input db.CreateAlertRuleInput) (*db.AlertRule, error)
	GetAlertRule(ctx context.Context, id uuid.UUID) (*db.AlertRule, error)
	UpdateAlertRule(ctx context.Context, id uuid.UUID, input db.UpdateAlertRuleInput) (*db.AlertRule, error)
	DeleteAlertRule(ctx context.Context, id uuid.UUID) error
}

// WebhookServicer is the service-level interface consumed by WebhookHandler.
//
//nolint:dupl // interface is structurally similar to the test mock by design
type WebhookServicer interface {
	ListWebhooks(ctx context.Context) ([]*db.WebhookEndpoint, error)
	CreateWebhook(ctx context.Context, input db.CreateWebhookInput) (*db.WebhookEndpoint, error)
	GetWebhook(ctx context.Context, id uuid.UUID) (*db.WebhookEndpoint, error)
	UpdateWebhook(ctx context.Context, id uuid.UUID, input db.UpdateWebhookInput) (*db.WebhookEndpoint, error)
	DeleteWebhook(ctx context.Context, id uuid.UUID) error
	SendTestDelivery(ctx context.Context, id uuid.UUID) error
	ListDeliveryLogs(ctx context.Context, endpointID uuid.UUID, limit int) ([]*db.WebhookDeliveryLog, error)
}
