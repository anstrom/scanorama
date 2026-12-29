// Package handlers — tag management endpoints.
// These methods are added to HostHandler since tags are a property of hosts.
package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// tagModifyRequest is the body for PUT/POST/DELETE /api/v1/hosts/{id}/tags.
type tagModifyRequest struct {
	// Tags are case-insensitive: they are stored in lowercase, without
	// surrounding whitespace.
	Tags []string `json:"tags"`
}

// Tag actions, as sent in a bulk request and named in error messages.
const (
	tagActionAdd    = "add"
	tagActionRemove = "remove"
	tagActionSet    = "set"
)

// bulkTagRequest is the body for POST /api/v1/hosts/bulk/tags.
type bulkTagRequest struct {
	// HostIDs lists the hosts to change, at most 500.
	HostIDs []string `json:"host_ids" validate:"required,min=1" maxItems:"500"`
	// Tags must not be empty for "add"; an empty list with "set" clears the tags.
	// They are case-insensitive and stored in lowercase.
	Tags   []string `json:"tags"`
	Action string   `json:"action" validate:"required" enums:"add,remove,set"`
}

// ListTags handles GET /api/v1/tags.
// Returns a deduplicated, sorted list of all tags in use across all hosts.
//
//	@Summary	List tags
//	@Description	Returns every distinct tag in use on hosts. Tags are stored in lowercase.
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
		handleDatabaseError(w, r, err, "list", "tags", h.logger)
		return
	}
	if tags == nil {
		tags = []string{}
	}
	writeJSON(w, r, http.StatusOK, TagListResponse{Tags: tags})
}

// applyTagsOp is a shared helper for tag-mutation endpoints that parse the
// request body, validate the tag list, call serviceOp, then return the
// refreshed host. opName names the operation in error messages (e.g. "update");
// "add" also requires at least one tag.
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
	if opName == tagActionAdd {
		tags = db.NormalizeHostTags(tags)
		if err := requireTags(tags); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}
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
	h.writeHost(w, r, http.StatusOK, host, false)
}

// ReplaceHostTags handles PUT /api/v1/hosts/{id}/tags.
// Replaces the host's entire tag list.
//
//	@Summary	Replace a host's tags
//	@Description	Tags are stored in lowercase. A list that names a tag twice, also in different
//	@Description	case, is refused. A host can have at most 100 tags of at most 50 characters; a list
//	@Description	that breaks a limit is refused with 400 unless it adds no tag the host does not have.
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
//	@Failure	503 {object} ErrorResponse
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
//	@Description	Tags are stored in lowercase. A tag the host already has, or that is named twice, is
//	@Description	added once. Fails with 400, adding nothing, when a new tag would leave the host with
//	@Description	more than 100 tags or with any tag longer than 50 characters, also one it already has.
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
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/tags [post]
//	@ID	addHostTags
func (h *HostHandler) AddHostTags(w http.ResponseWriter, r *http.Request) {
	h.applyTagsOp(w, r, tagActionAdd, h.service.AddHostTags)
}

// DeleteHostTags handles DELETE /api/v1/hosts/{id}/tags.
// Removes the specified tags from the host's tag list.
//
//	@Summary	Remove tags from a host
//	@Description	Tags match without regard to case.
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
//	@Failure	503 {object} ErrorResponse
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
	h.writeHost(w, r, http.StatusOK, host, false)
}

// BulkUpdateTags handles POST /api/v1/hosts/bulk/tags.
// Applies an add/remove/set tag operation to multiple hosts at once.
//
//	@Summary	Change tags on several hosts
//	@Description	Adds, removes or sets the given tags on every listed host, at most 500.
//	@Description	"add" needs at least one tag. Tags are stored in lowercase and match without regard
//	@Description	to case; "set" refuses a list that names a tag twice. Fails with 400, changing no host,
//	@Description	when it adds a new tag to any host and leaves that host with more than 100 tags or with any
//	@Description	tag longer than 50 characters, also one it already has.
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

	ids, err := parseBulkHostIDs(req.HostIDs)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if req.Action != tagActionAdd && req.Action != tagActionRemove && req.Action != tagActionSet {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf(`action must be "add", "remove", or "set"`))
		return
	}

	tags := normaliseTags(req.Tags)
	if req.Action != tagActionSet {
		tags = db.NormalizeHostTags(tags)
	}
	if req.Action == tagActionAdd {
		if err := requireTags(tags); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}
	if req.Action != tagActionRemove {
		if err := validateTagList(tags); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}

	updated, err := h.service.BulkUpdateTags(r.Context(), ids, tags, req.Action)
	if err != nil {
		handleDatabaseError(w, r, err, "bulk update", "tags", h.logger)
		return
	}

	writeJSON(w, r, http.StatusOK, BulkTagResponse{Updated: int(updated), Action: req.Action})
}

// normaliseTags puts tags in the form they are stored in and drops blank ones.
// It keeps repeats, unlike db.NormalizeHostTags, so validateTagList can refuse
// them when the tag list is replaced.
func normaliseTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if t = db.NormalizeHostTag(t); t != "" {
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

// requireTags rejects adding no tags: array_agg over the empty union is NULL,
// which the tags column refuses.
func requireTags(tags []string) error {
	if len(tags) == 0 {
		return errors.NewScanError(errors.CodeValidation, "tags must not be empty")
	}
	return nil
}

// validateTagList refuses repeated and automatic tags in a normalised list. The
// limits on their number and length depend on the tags a host has, so the
// repository checks those.
func validateTagList(tags []string) error {
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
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
