// Package services provides business logic for host group management.
package services

import (
	"context"
	"fmt"
	"log/slog"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// Column limits of host_groups (migration 008): name VARCHAR(100), color VARCHAR(7).
const (
	maxGroupNameLength  = 100
	maxGroupColorLength = 7
)

// groupRepository defines the data-access operations required by GroupService.
//
//nolint:dupl // mirrors the mockGroupRepo in group_test.go; duplication is unavoidable
type groupRepository interface {
	CreateGroup(ctx context.Context, input db.CreateGroupInput) (*db.HostGroup, error)
	GetGroup(ctx context.Context, id uuid.UUID) (*db.HostGroup, error)
	ListGroups(ctx context.Context) ([]*db.HostGroup, error)
	UpdateGroup(ctx context.Context, id uuid.UUID, input db.UpdateGroupInput) (*db.HostGroup, error)
	DeleteGroup(ctx context.Context, id uuid.UUID) error
	AddHostsToGroup(ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID) (int64, error)
	RemoveHostsFromGroup(ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID) (int64, error)
	GetGroupMembers(ctx context.Context, groupID uuid.UUID, offset, limit int) ([]*db.Host, int64, error)
}

// GroupService handles business logic for host group management.
type GroupService struct {
	repo   groupRepository
	logger *slog.Logger
}

// NewGroupService creates a new GroupService.
func NewGroupService(repo groupRepository, logger *slog.Logger) *GroupService {
	return &GroupService{
		repo:   repo,
		logger: logger.With("service", "group"),
	}
}

// CreateGroup validates the input and creates a new host group.
func (s *GroupService) CreateGroup(ctx context.Context, input db.CreateGroupInput) (*db.HostGroup, error) {
	if input.Name == "" {
		return nil, errors.NewScanError(errors.CodeValidation, "group name is required")
	}
	if err := validateGroupFields(&input.Name, &input.Color); err != nil {
		return nil, err
	}
	return s.repo.CreateGroup(ctx, input)
}

// GetGroup retrieves a single host group by its UUID.
func (s *GroupService) GetGroup(ctx context.Context, id uuid.UUID) (*db.HostGroup, error) {
	return s.repo.GetGroup(ctx, id)
}

// ListGroups returns all host groups.
func (s *GroupService) ListGroups(ctx context.Context) ([]*db.HostGroup, error) {
	return s.repo.ListGroups(ctx)
}

// UpdateGroup applies the provided changes to an existing host group.
func (s *GroupService) UpdateGroup(
	ctx context.Context, id uuid.UUID, input db.UpdateGroupInput,
) (*db.HostGroup, error) {
	if input.Name != nil && *input.Name == "" {
		return nil, errors.NewScanError(errors.CodeValidation, "group name must not be empty")
	}
	if err := validateGroupFields(input.Name, input.Color); err != nil {
		return nil, err
	}
	return s.repo.UpdateGroup(ctx, id, input)
}

// validateGroupFields checks name and color against the column limits, so an
// over-long value is a validation error instead of a database failure.
// A nil pointer means the field is not being set.
func validateGroupFields(name, color *string) error {
	if name != nil && utf8.RuneCountInString(*name) > maxGroupNameLength {
		return errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("group name must be at most %d characters", maxGroupNameLength))
	}
	if color != nil && utf8.RuneCountInString(*color) > maxGroupColorLength {
		return errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("group color must be at most %d characters", maxGroupColorLength))
	}
	return nil
}

// DeleteGroup removes a host group by its UUID.
func (s *GroupService) DeleteGroup(ctx context.Context, id uuid.UUID) error {
	return s.repo.DeleteGroup(ctx, id)
}

// AddHostsToGroup adds one or more hosts to the specified group and returns
// the number of memberships created.
func (s *GroupService) AddHostsToGroup(ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID) (int64, error) {
	return s.repo.AddHostsToGroup(ctx, groupID, hostIDs)
}

// RemoveHostsFromGroup removes one or more hosts from the specified group and
// returns the number of memberships deleted.
func (s *GroupService) RemoveHostsFromGroup(
	ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID,
) (int64, error) {
	return s.repo.RemoveHostsFromGroup(ctx, groupID, hostIDs)
}

// GetGroupMembers returns a paginated list of hosts belonging to the given group.
func (s *GroupService) GetGroupMembers(
	ctx context.Context, groupID uuid.UUID, offset, limit int,
) ([]*db.Host, int64, error) {
	return s.repo.GetGroupMembers(ctx, groupID, offset, limit)
}
