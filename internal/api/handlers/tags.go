// Package handlers — tag management endpoints.
// These methods are added to HostHandler since tags are a property of hosts.
package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/errors"
)

// tagModifyRequest is the body for PUT/POST/DELETE /api/v1/hosts/{id}/tags.
type tagModifyRequest struct {
	Tags []string `json:"tags"`
}

// bulkTagRequest is the body for POST /api/v1/hosts/bulk/tags.
type bulkTagRequest struct {
	HostIDs []string `json:"host_ids" validate:"required,min=1"`
	Tags    []string `json:"tags"`
	Action  string   `json:"action" validate:"required" enums:"add,remove,set"`
}

// ListTags handles GET /api/v1/tags.
// Returns a deduplicated, sorted list of all tags in use across all hosts.
//
//	@Summary	List tags
//	@Description	Returns every distinct tag in use on hosts.
//	@Tags	Tags
//	@Produce	json
//	@Success	200 {object} TagListResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/tags [get]
//	@ID	listTags
func (h *HostHandler) ListTags(w http.ResponseWriter, r *http.Request) {
	tags, err := h.service.ListTags(r.Context())
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to list tags: %w", err))
		return
	}
	if tags == nil {
		tags = []string{}
	}
	writeJSON(w, r, http.StatusOK, TagListResponse{Tags: tags})
}

// applyTagsOp is a shared helper for tag-mutation endpoints that parse the
// request body, validate the tag list, call serviceOp, then return the
// refreshed host. opName is used only in error messages (e.g. "update").
func (h *HostHandler) applyTagsOp(
	w http.ResponseWriter,
	r *http.Request,
	opName string,
	serviceOp func(ctx context.Context, id uuid.UUID, tags []string) error,
) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid host ID: %w", err))
		return
	}

	var req tagModifyRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	tags := normaliseTags(req.Tags)
	if err := validateTagList(tags); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	if err := serviceOp(r.Context(), id, tags); err != nil {
		handleDatabaseError(w, r, err, opName+" tags for", entityTypeHost, h.logger)
		return
	}

	host, err := h.service.GetHost(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, h.hostToResponse(host))
}

// ReplaceHostTags handles PUT /api/v1/hosts/{id}/tags.
// Replaces the host's entire tag list.
//
//	@Summary	Replace a host's tags
//	@Tags	Tags
//	@Accept	json
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	body body tagModifyRequest true "Tags"
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/tags [put]
//	@ID	replaceHostTags
func (h *HostHandler) ReplaceHostTags(w http.ResponseWriter, r *http.Request) {
	h.applyTagsOp(w, r, "update", h.service.UpdateHostTags)
}

// AddHostTags handles POST /api/v1/hosts/{id}/tags.
// Appends tags to the host's tag list (deduplicating the result).
//
//	@Summary	Add tags to a host
//	@Tags	Tags
//	@Accept	json
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	body body tagModifyRequest true "Tags"
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/tags [post]
//	@ID	addHostTags
func (h *HostHandler) AddHostTags(w http.ResponseWriter, r *http.Request) {
	h.applyTagsOp(w, r, "add", h.service.AddHostTags)
}

// DeleteHostTags handles DELETE /api/v1/hosts/{id}/tags.
// Removes the specified tags from the host's tag list.
//
//	@Summary	Remove tags from a host
//	@Tags	Tags
//	@Accept	json
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	body body tagModifyRequest true "Tags"
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/tags [delete]
//	@ID	deleteHostTags
func (h *HostHandler) DeleteHostTags(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid host ID: %w", err))
		return
	}

	var req tagModifyRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if err := h.service.RemoveHostTags(r.Context(), id, req.Tags); err != nil {
		handleDatabaseError(w, r, err, "remove tags for", entityTypeHost, h.logger)
		return
	}

	host, err := h.service.GetHost(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", entityTypeHost, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, h.hostToResponse(host))
}

// BulkUpdateTags handles POST /api/v1/hosts/bulk/tags.
// Applies an add/remove/set tag operation to multiple hosts at once.
//
//	@Summary	Change tags on several hosts
//	@Description	Adds, removes or sets the given tags on every listed host.
//	@Tags	Tags
//	@Accept	json
//	@Produce	json
//	@Param	body body bulkTagRequest true "Hosts, tags and action"
//	@Success	200 {object} BulkTagResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/bulk/tags [post]
//	@ID	bulkUpdateTags
func (h *HostHandler) BulkUpdateTags(w http.ResponseWriter, r *http.Request) {
	var req bulkTagRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if len(req.HostIDs) == 0 {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("host_ids must not be empty"))
		return
	}
	if req.Action != "add" && req.Action != "remove" && req.Action != "set" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf(`action must be "add", "remove", or "set"`))
		return
	}

	ids := make([]uuid.UUID, 0, len(req.HostIDs))
	for _, raw := range req.HostIDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid host ID %q: %w", raw, err))
			return
		}
		ids = append(ids, id)
	}

	tags := normaliseTags(req.Tags)
	if req.Action != "remove" {
		if err := validateTagList(tags); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}

	updated, err := h.service.BulkUpdateTags(r.Context(), ids, tags, req.Action)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("bulk tag update failed: %w", err))
		return
	}

	writeJSON(w, r, http.StatusOK, BulkTagResponse{Updated: int(updated), Action: req.Action})
}

// normaliseTags trims whitespace and filters empty strings.
func normaliseTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

const slowScanTag = "slow-scan"

func validateManualTags(tags []string) error {
	for _, tag := range tags {
		if strings.EqualFold(strings.TrimSpace(tag), slowScanTag) {
			return errors.NewScanError(errors.CodeValidation, "slow-scan is assigned automatically from scan times")
		}
	}
	return nil
}

// validateTagList validates a normalised tag list against the same rules as
// the host request validator (max count, max length, no duplicates).
func validateTagList(tags []string) error {
	if len(tags) > maxHostTagCount {
		return errors.NewScanError(errors.CodeValidation,
			"too many tags: maximum is 100")
	}
	seen := make(map[string]struct{}, len(tags))
	for i, tag := range tags {
		if len(tag) > maxHostTagLength {
			return errors.NewScanError(errors.CodeValidation,
				fmt.Sprintf("tag %d exceeds maximum length of %d characters", i+1, maxHostTagLength))
		}
		if _, dup := seen[tag]; dup {
			return errors.NewScanError(errors.CodeValidation,
				fmt.Sprintf("duplicate tag %q", tag))
		}
		seen[tag] = struct{}{}
	}
	return validateManualTags(tags)
}

// TagListResponse lists every distinct tag in use.
type TagListResponse struct {
	Tags []string `json:"tags"`
}

// BulkTagResponse reports how many existing hosts a bulk tag update matched;
// unknown and repeated IDs do not count.
type BulkTagResponse struct {
	Updated int    `json:"updated"`
	Action  string `json:"action" enums:"add,remove,set"`
}
