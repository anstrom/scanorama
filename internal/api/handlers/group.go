// Package handlers — host group endpoints.
package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

// GroupHandler handles group-related API endpoints.
type GroupHandler struct {
	service GroupServicer
	names   *services.HostNamer
	logger  *slog.Logger
	metrics *metrics.Registry
}

// NewGroupHandler creates a new GroupHandler.
func NewGroupHandler(service GroupServicer, logger *slog.Logger, m *metrics.Registry) *GroupHandler {
	return &GroupHandler{
		service: service,
		logger:  logger.With("handler", "group"),
		metrics: m,
	}
}

// WithHostNames sets what resolves the display names of group members.
func (h *GroupHandler) WithHostNames(names *services.HostNamer) *GroupHandler {
	h.names = names
	return h
}

// GroupRequest is the body for create/update group endpoints.
type GroupRequest struct {
	Name        string `json:"name" maxLength:"100"`
	Description string `json:"description"`
	Color       string `json:"color" maxLength:"7"`
}

// GroupUpdateRequest is the body for the update group endpoint. An omitted
// field is kept; a present one is set, so "name": "" is rejected rather than
// ignored.
type GroupUpdateRequest struct {
	Name        *string `json:"name,omitempty" maxLength:"100"`
	Description *string `json:"description,omitempty"`
	Color       *string `json:"color,omitempty" maxLength:"7"`
}

// GroupMembershipRequest is the body for add/remove hosts from group endpoints.
type GroupMembershipRequest struct {
	HostIDs []string `json:"host_ids" validate:"required,min=1"`
}

// groupMemberResponse is a lightweight host representation for group membership listings.
type groupMemberResponse struct {
	Addresses []DeviceAddress `json:"addresses,omitempty"`
	ID        string          `json:"id"`
	IPAddress string          `json:"ip_address"`
	db.HostName
	// Hostname is the stored hostname, which may not be the display name.
	Hostname string   `json:"hostname,omitempty"`
	Status   string   `json:"status"`
	Tags     []string `json:"tags,omitempty"`
	LastSeen string   `json:"last_seen"`
}

// ListGroups handles GET /api/v1/groups.
// Returns all host groups with a total count.
//
//	@Summary	List host groups
//	@Tags	Groups
//	@Produce	json
//	@Success	200 {object} GroupListResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/groups [get]
//	@ID	listGroups
func (h *GroupHandler) ListGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := h.service.ListGroups(r.Context())
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to list groups")
		return
	}
	if groups == nil {
		groups = []*db.HostGroup{}
	}
	writeJSON(w, r, http.StatusOK, GroupListResponse{Groups: groups, Total: len(groups)})
}

// CreateGroup handles POST /api/v1/groups.
// Creates a new host group and returns 201 with the created group.
//
//	@Summary	Create a host group
//	@Tags	Groups
//	@Accept	json
//	@Produce	json
//	@Param	body body GroupRequest true "Group; name is required"
//	@Success	201 {object} db.HostGroup
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/groups [post]
//	@ID	createGroup
func (h *GroupHandler) CreateGroup(w http.ResponseWriter, r *http.Request) {
	var req GroupRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if req.Name == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("group name is required"))
		return
	}

	input := db.CreateGroupInput{
		Name:        req.Name,
		Description: req.Description,
		Color:       req.Color,
	}

	group, err := h.service.CreateGroup(r.Context(), input)
	if err != nil {
		handleDatabaseError(w, r, err, "create", "group", h.logger)
		return
	}

	writeJSON(w, r, http.StatusCreated, group)
}

// GetGroup handles GET /api/v1/groups/{id}.
// Returns a single group by its UUID.
//
//	@Summary	Get a host group
//	@Tags	Groups
//	@Produce	json
//	@Param	groupId path string true "Group ID" format(uuid)
//	@Success	200 {object} db.HostGroup
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/groups/{groupId} [get]
//	@ID	getGroup
func (h *GroupHandler) GetGroup(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid group ID: %w", err))
		return
	}

	group, err := h.service.GetGroup(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "group", h.logger)
		return
	}

	writeJSON(w, r, http.StatusOK, group)
}

// UpdateGroup handles PUT /api/v1/groups/{id}.
// Applies a partial update to an existing group.
//
//	@Summary	Update a host group
//	@Tags	Groups
//	@Accept	json
//	@Produce	json
//	@Param	groupId path string true "Group ID" format(uuid)
//	@Param	body body GroupUpdateRequest true "Fields to change; omitted fields are kept"
//	@Success	200 {object} db.HostGroup
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/groups/{groupId} [put]
//	@ID	updateGroup
func (h *GroupHandler) UpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid group ID: %w", err))
		return
	}

	var req GroupUpdateRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	input := db.UpdateGroupInput{
		Name:        req.Name,
		Description: req.Description,
		Color:       req.Color,
	}

	group, err := h.service.UpdateGroup(r.Context(), id, input)
	if err != nil {
		handleDatabaseError(w, r, err, "update", "group", h.logger)
		return
	}

	writeJSON(w, r, http.StatusOK, group)
}

// DeleteGroup handles DELETE /api/v1/groups/{id}.
// Removes a host group and returns 204 No Content.
//
//	@Summary	Delete a host group
//	@Description	Deletes the group. Its hosts are kept.
//	@Tags	Groups
//	@Param	groupId path string true "Group ID" format(uuid)
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/groups/{groupId} [delete]
//	@ID	deleteGroup
func (h *GroupHandler) DeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid group ID: %w", err))
		return
	}

	if err := h.service.DeleteGroup(r.Context(), id); err != nil {
		handleDatabaseError(w, r, err, "delete", "group", h.logger)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// ListGroupMembers handles GET /api/v1/groups/{id}/hosts.
// Returns a paginated list of hosts belonging to the group.
//
//	@Summary	List the hosts in a group
//	@Tags	Groups
//	@Produce	json
//	@Param	groupId path string true "Group ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	search query string false "Substring of a member's IP address or of any name the host search matches: custom name, stored hostname, mDNS, SNMP and PTR names, DNS zone names and certificate names that DNS resolves to the host"
//	@Success	200 {object} PaginatedResponse{data=[]groupMemberResponse}
//	@Failure	400 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/groups/{groupId}/hosts [get]
//	@ID	listGroupMembers
func (h *GroupHandler) ListGroupMembers(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid group ID: %w", err))
		return
	}

	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	search := strings.TrimSpace(r.URL.Query().Get("search"))
	hosts, total, err := h.service.GetGroupMembers(r.Context(), id, params.Offset, params.PageSize, search)
	if err != nil {
		handleDatabaseError(w, r, err, "list members of", "group", h.logger)
		return
	}

	members := make([]groupMemberResponse, 0, len(hosts))
	for _, host := range hosts {
		m := groupMemberResponse{
			ID:        host.ID.String(),
			IPAddress: host.IPAddress.String(),
			Status:    host.Status,
			LastSeen:  host.LastSeen.Format(time.RFC3339),
			Tags:      host.Tags,
		}
		if host.Hostname != nil {
			m.Hostname = *host.Hostname
		}
		if host.Device != nil {
			for _, a := range host.Device.Members {
				m.Addresses = append(m.Addresses,
					DeviceAddress{ID: a.ID.String(), IPAddress: a.IPAddress.String(), Status: a.Status})
			}
		}
		members = append(members, m)
	}
	named := make([]services.NamedHost, 0, len(hosts))
	for i, host := range hosts {
		named = append(named, services.NamedHost{
			ID: host.ID, IPAddress: members[i].IPAddress, Name: &members[i].HostName,
		})
	}
	if err := h.names.SetNames(r.Context(), named); err != nil {
		handleDatabaseError(w, r, err, "name members of", "group", h.logger)
		return
	}

	writePaginatedResponse(w, r, members, params, total)
}

// modifyGroupMembers is a shared helper for the add/remove membership endpoints.
// It parses and validates the request, calls serviceOp, then writes a JSON
// response with resultKey set to the number of memberships it changed, which
// leaves out repeated IDs and hosts already in (or already out of) the group.
func (h *GroupHandler) modifyGroupMembers(
	w http.ResponseWriter,
	r *http.Request,
	opName string,
	resultKey string,
	serviceOp func(ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID) (int64, error),
) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid group ID: %w", err))
		return
	}

	var req GroupMembershipRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if len(req.HostIDs) == 0 {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("host_ids must not be empty"))
		return
	}

	hostIDs, err := parseHostIDs(req.HostIDs)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	changed, err := serviceOp(r.Context(), id, hostIDs)
	if err != nil {
		// The missing side may be the group or a host, so report the
		// error's own message instead of handleDatabaseError's "group not found".
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		handleDatabaseError(w, r, err, opName+" members", "group", h.logger)
		return
	}

	count := int(changed)
	response := GroupMembershipResponse{}
	if resultKey == groupResultAdded {
		response.Added = &count
	} else {
		response.Removed = &count
	}
	writeJSON(w, r, http.StatusOK, response)
}

// AddGroupMembers handles POST /api/v1/groups/{id}/hosts.
// Adds one or more hosts to the group.
//
//	@Summary	Add hosts to a group
//	@Description	Hosts already in the group are left as they are and not counted.
//	@Description	If any host ID belongs to no host, the answer is 404 naming those IDs and no host is added.
//	@Tags	Groups
//	@Accept	json
//	@Produce	json
//	@Param	groupId path string true "Group ID" format(uuid)
//	@Param	body body GroupMembershipRequest true "Hosts to add"
//	@Success	200 {object} GroupMembershipResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/groups/{groupId}/hosts [post]
//	@ID	addGroupMembers
func (h *GroupHandler) AddGroupMembers(w http.ResponseWriter, r *http.Request) {
	h.modifyGroupMembers(w, r, "add", groupResultAdded, h.service.AddHostsToGroup)
}

// RemoveGroupMembers handles DELETE /api/v1/groups/{id}/hosts.
// Removes one or more hosts from the group.
//
//	@Summary	Remove hosts from a group
//	@Description	Hosts that are not in the group are not counted: a removal can be repeated while the hosts exist.
//	@Description	If any host ID belongs to no host, the answer is 404 naming those IDs and no host is removed.
//	@Tags	Groups
//	@Accept	json
//	@Produce	json
//	@Param	groupId path string true "Group ID" format(uuid)
//	@Param	body body GroupMembershipRequest true "Hosts to remove"
//	@Success	200 {object} GroupMembershipResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/groups/{groupId}/hosts [delete]
//	@ID	removeGroupMembers
func (h *GroupHandler) RemoveGroupMembers(w http.ResponseWriter, r *http.Request) {
	h.modifyGroupMembers(w, r, "remove", groupResultRemoved, h.service.RemoveHostsFromGroup)
}

// parseHostIDs converts a slice of raw UUID strings into []uuid.UUID.
// Returns the first parse error encountered, if any.
func parseHostIDs(raw []string) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0, len(raw))
	for _, s := range raw {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, fmt.Errorf("invalid host ID %q: %w", s, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// The two outcomes modifyGroupMembers reports.
const (
	groupResultAdded   = "added"
	groupResultRemoved = "removed"
)

// GroupListResponse is the body of GET /groups.
type GroupListResponse struct {
	Groups []*db.HostGroup `json:"groups"`
	Total  int             `json:"total"`
}

// GroupMembershipResponse reports how many hosts were added to or removed
// from a group; only the field for the operation performed is present.
type GroupMembershipResponse struct {
	Added   *int `json:"added,omitempty"`
	Removed *int `json:"removed,omitempty"`
}
