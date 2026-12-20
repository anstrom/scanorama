package services

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// deviceRepository defines data-access operations required by DeviceService.
type deviceRepository interface {
	ListDevices(ctx context.Context) ([]db.DeviceSummary, error)
	ListAddressReviews(ctx context.Context, offset, limit int) ([]db.AddressReview, int64, error)
	CreateDevice(ctx context.Context, input db.CreateDeviceInput) (*db.Device, error)
	GetDevice(ctx context.Context, id uuid.UUID) (*db.Device, error)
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

// DeviceService handles business logic for device management.
type DeviceService struct {
	repo   deviceRepository
	logger *slog.Logger
}

// NewDeviceService creates a new DeviceService.
func NewDeviceService(repo deviceRepository, logger *slog.Logger) *DeviceService {
	return &DeviceService{repo: repo, logger: logger.With("service", "device")}
}

// ListDevices returns all devices with MAC and host counts.
func (s *DeviceService) ListDevices(ctx context.Context) ([]db.DeviceSummary, error) {
	return s.repo.ListDevices(ctx)
}

// CreateDevice validates the input and creates a new device record.
func (s *DeviceService) CreateDevice(ctx context.Context, input db.CreateDeviceInput) (*db.Device, error) {
	if input.Name == "" {
		return nil, errors.NewScanError(errors.CodeValidation, "device name is required")
	}
	return s.repo.CreateDevice(ctx, input)
}

// GetDevice returns a device by its UUID.
func (s *DeviceService) GetDevice(ctx context.Context, id uuid.UUID) (*db.Device, error) {
	return s.repo.GetDevice(ctx, id)
}

// GetDeviceDetail returns the full device view including MACs, names, and hosts.
func (s *DeviceService) GetDeviceDetail(ctx context.Context, id uuid.UUID) (*db.DeviceDetail, error) {
	return s.repo.GetDeviceDetail(ctx, id)
}

// UpdateDevice applies device settings without editing its addresses.
func (s *DeviceService) UpdateDevice(
	ctx context.Context, id uuid.UUID, input db.UpdateDeviceInput,
) (*db.Device, error) {
	return s.repo.UpdateDevice(ctx, id, input)
}

// DeleteDevice removes a device; attached hosts become unidentified (device_id → NULL).
func (s *DeviceService) DeleteDevice(ctx context.Context, id uuid.UUID) error {
	return s.repo.DeleteDevice(ctx, id)
}

// AttachHost manually attaches a host to a device.
func (s *DeviceService) AttachHost(ctx context.Context, deviceID, hostID uuid.UUID) error {
	return s.repo.AttachHost(ctx, deviceID, hostID)
}

// DetachHost removes a host from a device.
func (s *DeviceService) DetachHost(ctx context.Context, deviceID, hostID uuid.UUID) error {
	return s.repo.DetachHost(ctx, deviceID, hostID)
}

// AcceptSuggestion attaches the host to the device and removes the suggestion row.
func (s *DeviceService) AcceptSuggestion(
	ctx context.Context, suggestionID uuid.UUID, actor db.DecisionActor,
) error {
	return s.repo.AcceptSuggestion(ctx, suggestionID, actor)
}

// DismissSuggestion marks a suggestion as dismissed without attaching.
func (s *DeviceService) DismissSuggestion(
	ctx context.Context, suggestionID uuid.UUID, actor db.DecisionActor,
) error {
	return s.repo.DismissSuggestion(ctx, suggestionID, actor)
}

// GetDeviceDecisions returns the decision history for one address record.
func (s *DeviceService) GetDeviceDecisions(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]db.DeviceDecision, int64, error) {
	return s.repo.GetDeviceDecisions(ctx, hostID, offset, limit)
}

// GetDeviceAssignments lists current and historical IP assignments for a device.
func (s *DeviceService) GetDeviceAssignments(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.DeviceAddressAssignment, int64, error) {
	return s.repo.GetDeviceAssignments(ctx, id, offset, limit)
}

// GetDeviceObservations lists sightings attributed to this device when recorded.
func (s *DeviceService) GetDeviceObservations(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.DeviceObservation, int64, error) {
	return s.repo.GetDeviceObservations(ctx, id, offset, limit)
}

// ListAddressReviews returns current records grouped by affected IP.
func (s *DeviceService) ListAddressReviews(ctx context.Context, offset, limit int) ([]db.AddressReview, int64, error) {
	return s.repo.ListAddressReviews(ctx, offset, limit)
}

// GetDeviceServiceHistory lists open ports attributed to this device when recorded.
func (s *DeviceService) GetDeviceServiceHistory(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.DeviceServiceRecord, int64, error) {
	return s.repo.GetDeviceServiceHistory(ctx, id, offset, limit)
}

// CorrectDeviceAddress moves one reviewed assignment or splits it onto a new device.
func (s *DeviceService) CorrectDeviceAddress(ctx context.Context, sourceID, hostID uuid.UUID,
	change db.DeviceAddressCorrection, actor db.DecisionActor) (uuid.UUID, error) {
	return s.repo.CorrectDeviceAddress(ctx, sourceID, hostID, change, actor)
}

// IdentifyHost links an unassigned host to an existing device or to a new one.
func (s *DeviceService) IdentifyHost(ctx context.Context, hostID uuid.UUID,
	change db.HostIdentification, actor db.DecisionActor) (uuid.UUID, error) {
	return s.repo.IdentifyHost(ctx, hostID, change, actor)
}

// PreviewDeviceMerge shows what merging source into target would change.
func (s *DeviceService) PreviewDeviceMerge(
	ctx context.Context, sourceID, targetID uuid.UUID,
) (*db.DeviceMergePreview, error) {
	return s.repo.PreviewDeviceMerge(ctx, sourceID, targetID)
}

// MergeDevices retires source into target after a reviewed preview.
func (s *DeviceService) MergeDevices(ctx context.Context, sourceID, targetID uuid.UUID,
	change db.DeviceMergeRequest, actor db.DecisionActor) error {
	return s.repo.MergeDevices(ctx, sourceID, targetID, change, actor)
}
