// Package services provides business logic services for Scanorama.
// This file implements host management functionality including CRUD operations
// and host scan history retrieval.
package services

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/osfamily"
)

// hostRepository defines the data-access operations required by HostService.
type hostRepository interface {
	ListHosts(ctx context.Context, filters *db.HostFilters, offset, limit int) ([]*db.Host, int64, error)
	CreateHost(ctx context.Context, input db.CreateHostInput) (*db.Host, error)
	GetHost(ctx context.Context, id uuid.UUID) (*db.Host, error)
	UpdateHost(ctx context.Context, id uuid.UUID, input db.UpdateHostInput) (*db.Host, error)
	UpdateCustomName(ctx context.Context, id uuid.UUID, name *string) (*db.Host, error)
	SetManualDeviceType(ctx context.Context, id uuid.UUID, t *devicetype.Type, reason string) (*db.Host, error)
	ReclassifyDeviceType(ctx context.Context, id uuid.UUID) error
	BulkSetDeviceType(ctx context.Context, ids []uuid.UUID, t *devicetype.Type, reason string) (int64, error)
	SetManualOS(ctx context.Context, id uuid.UUID, os *db.ManualOS) (*db.Host, error)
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
	GetAllTags(ctx context.Context) ([]string, error)
	UpdateHostTags(ctx context.Context, id uuid.UUID, tags []string) error
	AddHostTags(ctx context.Context, id uuid.UUID, tags []string) error
	RemoveHostTags(ctx context.Context, id uuid.UUID, tags []string) error
	BulkUpdateTags(ctx context.Context, ids []uuid.UUID, tags []string, action string) (int64, error)
	GetHostGroups(ctx context.Context, hostID uuid.UUID) ([]db.HostGroupSummary, error)
	GetHostNetworks(ctx context.Context, hostID uuid.UUID) ([]*db.Network, error)
}

// HostService handles business logic for host management.
type HostService struct {
	repo   hostRepository
	logger *slog.Logger
}

// NewHostService creates a new HostService with the provided repository and logger.
func NewHostService(repo hostRepository, logger *slog.Logger) *HostService {
	return &HostService{
		repo:   repo,
		logger: logger,
	}
}

// ListHosts returns a paginated list of hosts matching the given filters.
func (s *HostService) ListHosts(
	ctx context.Context, filters *db.HostFilters, offset, limit int,
) ([]*db.Host, int64, error) {
	return s.repo.ListHosts(ctx, filters, offset, limit)
}

// CreateHost validates the input and creates a new host record.
// It returns a validation error if the IP address is empty.
func (s *HostService) CreateHost(ctx context.Context, input db.CreateHostInput) (*db.Host, error) {
	if input.IPAddress == "" {
		return nil, errors.NewScanError(errors.CodeValidation, "host IP is required")
	}
	if input.OSFamily != "" {
		// An OS given at creation is a manual override; hold it to the
		// same families as SetOS.
		fam, ok := osfamily.Known(input.OSFamily)
		if !ok {
			return nil, errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
				"unknown OS family %q: must be one of %s", input.OSFamily, strings.Join(osfamily.Families(), ", ")))
		}
		input.OSFamily = fam
	}

	return s.repo.CreateHost(ctx, input)
}

// GetHost retrieves a single host by its UUID.
func (s *HostService) GetHost(ctx context.Context, id uuid.UUID) (*db.Host, error) {
	return s.repo.GetHost(ctx, id)
}

// UpdateHost applies the provided changes to an existing host record. OS
// fields make the OS a manual override, as SetOS does: the family must be a
// known one, a name or version not given is cleared rather than left as
// nmap's, and the device type is reclassified. Without a family in input,
// the host's current family is kept.
func (s *HostService) UpdateHost(ctx context.Context, id uuid.UUID, input db.UpdateHostInput) (*db.Host, error) {
	if input.OSFamily == nil && input.OSName == nil && input.OSVersion == nil {
		return s.repo.UpdateHost(ctx, id, input)
	}
	os, err := s.manualOSFromUpdate(ctx, id, input)
	if err != nil {
		return nil, err
	}
	input.OSFamily, input.OSName, input.OSVersion = nil, nil, nil
	if !updateInputIsEmpty(input) {
		if _, err := s.repo.UpdateHost(ctx, id, input); err != nil {
			return nil, err
		}
	}
	return s.repo.SetManualOS(ctx, id, os)
}

// manualOSFromUpdate builds the manual OS an update's OS fields set.
func (s *HostService) manualOSFromUpdate(
	ctx context.Context, id uuid.UUID, input db.UpdateHostInput,
) (*db.ManualOS, error) {
	os := &db.ManualOS{}
	if input.OSFamily != nil {
		os.Family = *input.OSFamily
	} else {
		host, err := s.repo.GetHost(ctx, id)
		if err != nil {
			return nil, err
		}
		if host.OSFamily == nil || *host.OSFamily == "" {
			return nil, errors.NewScanError(errors.CodeValidation,
				"the host has no OS family: send os along with os_version")
		}
		os.Family = *host.OSFamily
	}
	if input.OSName != nil {
		os.Name = *input.OSName
	}
	if input.OSVersion != nil {
		os.Version = *input.OSVersion
	}
	if err := normalizeManualOS(os); err != nil {
		return nil, err
	}
	return os, nil
}

// updateInputIsEmpty reports whether input changes no field.
func updateInputIsEmpty(input db.UpdateHostInput) bool {
	return input.Hostname == nil && input.Vendor == nil && input.OSFamily == nil && input.OSName == nil &&
		input.OSVersion == nil && input.IgnoreScanning == nil && input.Status == nil && input.Tags == nil &&
		input.Notes == nil && input.ExcludeScheduledScans == nil
}

// UpdateCustomName sets or clears the user-defined display-name override for
// a host. Pass nil to clear.
func (s *HostService) UpdateCustomName(
	ctx context.Context, id uuid.UUID, name *string,
) (*db.Host, error) {
	return s.repo.UpdateCustomName(ctx, id, name)
}

// SetDeviceType sets a manual device type for a host, kept with an optional
// reason, or clears the manual override when t is nil so the classifier
// takes over again. A reason needs a type.
func (s *HostService) SetDeviceType(
	ctx context.Context, id uuid.UUID, t *devicetype.Type, reason string,
) (*db.Host, error) {
	if t != nil && !devicetype.Valid(string(*t)) {
		return nil, errors.NewScanError(errors.CodeValidation, fmt.Sprintf("unknown device type %q", *t))
	}
	if t == nil && reason != "" {
		return nil, errors.NewScanError(errors.CodeValidation, "a reason needs a device type")
	}
	return s.repo.SetManualDeviceType(ctx, id, t, reason)
}

// BulkSetDeviceType sets a manual device type on every listed host, or,
// when t is nil, clears their overrides and reclassifies them. A reason is
// kept with a manual type and needs one. Returns how many of the hosts exist.
func (s *HostService) BulkSetDeviceType(
	ctx context.Context, ids []uuid.UUID, t *devicetype.Type, reason string,
) (int64, error) {
	if t != nil && !devicetype.Valid(string(*t)) {
		return 0, errors.NewScanError(errors.CodeValidation, fmt.Sprintf("unknown device type %q", *t))
	}
	if t == nil && reason != "" {
		return 0, errors.NewScanError(errors.CodeValidation, "a reason needs a device type")
	}
	return s.repo.BulkSetDeviceType(ctx, ids, t, reason)
}

// ListHostIDs returns up to limit hosts matching filters, for bulk actions
// on every host a list filter selects.
func (s *HostService) ListHostIDs(ctx context.Context, filters *db.HostFilters, limit int) ([]uuid.UUID, error) {
	return s.repo.ListHostIDs(ctx, filters, limit)
}

// SetOS sets a manual OS on a host, which scans keep, or hands the OS back
// to detection when os is nil. The family is normalized ("FreeBSD" → "BSD")
// and must be one of the known families.
func (s *HostService) SetOS(ctx context.Context, id uuid.UUID, os *db.ManualOS) (*db.Host, error) {
	if err := normalizeManualOS(os); err != nil {
		return nil, err
	}
	return s.repo.SetManualOS(ctx, id, os)
}

// BulkSetOS is SetOS for many hosts; it returns how many of them exist.
func (s *HostService) BulkSetOS(ctx context.Context, ids []uuid.UUID, os *db.ManualOS) (int64, error) {
	if err := normalizeManualOS(os); err != nil {
		return 0, err
	}
	return s.repo.BulkSetOS(ctx, ids, os)
}

// normalizeManualOS maps os.Family to its normalized family and rejects one
// outside osfamily.Families. A nil os (automatic) is left alone.
func normalizeManualOS(os *db.ManualOS) error {
	if os == nil {
		return nil
	}
	fam, ok := osfamily.Known(os.Family)
	if !ok {
		return errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
			"unknown OS family %q: must be one of %s", os.Family, strings.Join(osfamily.Families(), ", ")))
	}
	os.Family = fam
	os.Name = strings.TrimSpace(os.Name)
	os.Version = strings.TrimSpace(os.Version)
	return nil
}

// ReclassifyDeviceType re-runs the device type classifier for one host now
// and returns the updated host. A host with a manual type is a conflict.
func (s *HostService) ReclassifyDeviceType(ctx context.Context, id uuid.UUID) (*db.Host, error) {
	if err := s.repo.ReclassifyDeviceType(ctx, id); err != nil {
		return nil, err
	}
	return s.repo.GetHost(ctx, id)
}

// DeleteHost removes a host record by its UUID.
func (s *HostService) DeleteHost(ctx context.Context, id uuid.UUID) error {
	return s.repo.DeleteHost(ctx, id)
}

// BulkDeleteHosts deletes multiple hosts and returns the count of deleted rows.
func (s *HostService) BulkDeleteHosts(ctx context.Context, ids []uuid.UUID) (int64, error) {
	return s.repo.BulkDeleteHosts(ctx, ids)
}

// GetHostScans returns a paginated list of scans associated with the given host.
func (s *HostService) GetHostScans(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]*db.Scan, int64, error) {
	return s.repo.GetHostScans(ctx, hostID, offset, limit)
}

// GetHostIdentityMatches compares the host with other records in the inventory.
func (s *HostService) GetHostIdentityMatches(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]db.HostIdentityMatch, int64, error) {
	return s.repo.GetHostIdentityMatches(ctx, hostID, offset, limit)
}

// GetHostIdentityDecisions returns stored identity decisions involving the host, newest first.
func (s *HostService) GetHostIdentityDecisions(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]db.HostIdentityDecisionRecord, int64, error) {
	return s.repo.GetHostIdentityDecisions(ctx, hostID, offset, limit)
}

// GetHostAddressCandidates returns pending MAC conflicts at the host's current address.
// Candidates are review evidence held apart from the accepted inventory record.
func (s *HostService) GetHostAddressCandidates(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]db.HostAddressCandidate, int64, error) {
	return s.repo.GetHostAddressCandidates(ctx, hostID, offset, limit)
}

// GetHostAddressDecisions returns address reviews made against the host, newest first.
// Each record is the snapshot stored when the decision was made.
func (s *HostService) GetHostAddressDecisions(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]db.HostAddressDecisionRecord, int64, error) {
	return s.repo.GetHostAddressDecisions(ctx, hostID, offset, limit)
}

// DecideHostIdentity records a reviewer's merge or keep-separate decision for two hosts.
func (s *HostService) DecideHostIdentity(
	ctx context.Context, hostID, otherID uuid.UUID, decision db.HostIdentityDecision, actor db.DecisionActor,
) error {
	return s.repo.DecideHostIdentity(ctx, hostID, otherID, decision, actor)
}

// DecideHostAddressCandidate records a reviewer's keep-separate decision for a
// pending MAC conflict. The evidence is retained and the host record is unchanged.
func (s *HostService) DecideHostAddressCandidate(
	ctx context.Context, hostID, candidateID uuid.UUID, decision db.HostAddressDecision, actor db.DecisionActor,
) error {
	return s.repo.DecideHostAddressCandidate(ctx, hostID, candidateID, decision, actor)
}

// GetHostObservations returns a page of sightings and summaries for the host's full observation history.
func (s *HostService) GetHostObservations(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) (*db.HostObservationHistory, error) {
	return s.repo.GetHostObservations(ctx, hostID, offset, limit)
}

// ListTags returns a deduplicated, sorted list of all tags in use across all hosts.
func (s *HostService) ListTags(ctx context.Context) ([]string, error) {
	return s.repo.GetAllTags(ctx)
}

// UpdateHostTags replaces the entire tag list for the given host.
func (s *HostService) UpdateHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	return s.repo.UpdateHostTags(ctx, id, tags)
}

// AddHostTags appends tags to the host's tag list, deduplicating the result.
func (s *HostService) AddHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	return s.repo.AddHostTags(ctx, id, tags)
}

// RemoveHostTags removes the specified tags from the host's tag list.
func (s *HostService) RemoveHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	return s.repo.RemoveHostTags(ctx, id, tags)
}

// BulkUpdateTags applies an add/remove/set tag operation to multiple hosts at
// once and returns the number of hosts it matched.
func (s *HostService) BulkUpdateTags(
	ctx context.Context, ids []uuid.UUID, tags []string, action string,
) (int64, error) {
	return s.repo.BulkUpdateTags(ctx, ids, tags, action)
}

// GetHostGroups returns the groups the given host belongs to.
func (s *HostService) GetHostGroups(ctx context.Context, hostID uuid.UUID) ([]db.HostGroupSummary, error) {
	return s.repo.GetHostGroups(ctx, hostID)
}

// GetHostNetworks returns the registered networks that contain the host's
// IP address, ordered by longest prefix first. Membership is derived from
// the host_network_memberships view; no row is stored. An empty slice
// (never nil) is returned when the host belongs to no registered network.
func (s *HostService) GetHostNetworks(ctx context.Context, hostID uuid.UUID) ([]*db.Network, error) {
	return s.repo.GetHostNetworks(ctx, hostID)
}
