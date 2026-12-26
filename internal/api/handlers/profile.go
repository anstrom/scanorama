// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements scan profile management endpoints including CRUD operations
// and profile configurations for different scan types.
package handlers

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/services"
)

// Duration is a custom type that can unmarshal duration strings from JSON
type Duration time.Duration

// UnmarshalJSON implements json.Unmarshaler for Duration
func (d *Duration) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s == "" {
		*d = Duration(0)
		return nil
	}
	duration, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration format: %s", s)
	}
	*d = Duration(duration)
	return nil
}

// MarshalJSON implements json.Marshaler for Duration
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// ToDuration converts custom Duration to time.Duration
func (d Duration) ToDuration() time.Duration {
	return time.Duration(d)
}

// NewDuration creates a Duration from time.Duration
func NewDuration(d time.Duration) Duration {
	return Duration(d)
}

const entityTypeProfiles = "profiles"

// Profile validation constants.
const (
	maxProfileNameLength = 255
	// A profile's ID is made from its name when it is created or cloned, so a
	// new name is limited by the ID column. An update keeps the ID.
	maxProfileIDLength    = 100
	maxProfileDescLength  = 1000
	maxProfileHostTimeout = 30 * time.Minute
	maxProfileScanDelay   = 60 * time.Second
	maxProfileRetries     = 10
	maxProfileRatePPS     = 10000
	maxProfileTagLength   = 50

	scanTypeComprehensive = "comprehensive"
	scanTypeAggressive    = "aggressive"
	scanTypeConnect       = "connect"
	scanTypeSYN           = "syn"
	scanTypeACK           = "ack"
	scanTypeUDP           = "udp"

	timingParanoid = "paranoid"
	timingSneaky   = "sneaky"
	timingPolite   = "polite"
	timingNormal   = "normal"
	timingInsane   = "insane"
)

// ProfileHandler handles profile-related API endpoints.
type ProfileHandler struct {
	service ProfileServicer
	logger  *slog.Logger
	metrics *metrics.Registry
}

// NewProfileHandler creates a new profile handler.
func NewProfileHandler(service ProfileServicer, logger *slog.Logger, metricsManager *metrics.Registry) *ProfileHandler {
	return &ProfileHandler{
		service: service,
		logger:  logger.With("handler", "profile"),
		metrics: metricsManager,
	}
}

// NewProfileRequest documents the body of POST /profiles: a ProfileRequest
// whose name has less room, because the new profile's ID is made from it.
type NewProfileRequest struct {
	ProfileRequest
	// Name is required, and at most 100 characters as the ID is made from it.
	Name string `json:"name" validate:"required,min=1" maxLength:"100"`
}

// ProfileRequest represents a profile creation/update request.
type ProfileRequest struct {
	// Name and ScanType are required on create; an update may omit them.
	// An update keeps the ID, so it allows a name of up to 255 characters.
	Name             string            `json:"name" validate:"omitempty,min=1,max=255"`
	Description      string            `json:"description,omitempty"`
	ScanType         string            `json:"scan_type" enums:"connect,syn,ack,aggressive,comprehensive"`
	Ports            string            `json:"ports,omitempty"`
	Options          map[string]string `json:"options,omitempty"`
	Timing           TimingProfile     `json:"timing,omitempty"`
	ServiceDetection bool              `json:"service_detection"`
	OSDetection      bool              `json:"os_detection"`
	ScriptScan       bool              `json:"script_scan"`
	UDPScan          bool              `json:"udp_scan"`
	MaxRetries       int               `json:"max_retries,omitempty"`
	HostTimeout      Duration          `json:"host_timeout,omitempty"`
	ScanDelay        Duration          `json:"scan_delay,omitempty"`
	MaxRatePPS       int               `json:"max_rate_pps,omitempty"`
	MaxHostGroupSize int               `json:"max_host_group_size,omitempty"`
	MinHostGroupSize int               `json:"min_host_group_size,omitempty"`
	Tags             []string          `json:"tags,omitempty"`
	Default          bool              `json:"default"`
	// OSFamily makes automatic scans use this profile for hosts of these families.
	OSFamily []string `json:"os_family,omitempty" enums:"Linux,Windows,macOS,iOS,Android,BSD,Embedded,Other"`
}

// TimingProfile represents timing configuration for scans.
type TimingProfile struct {
	// Template is the nmap timing template.
	Template          string   `json:"template,omitempty" enums:"paranoid,sneaky,polite,normal,aggressive,insane"`
	MinRTTTimeout     Duration `json:"min_rtt_timeout,omitempty"`
	MaxRTTTimeout     Duration `json:"max_rtt_timeout,omitempty"`
	InitialRTTTimeout Duration `json:"initial_rtt_timeout,omitempty"`
	MaxRetries        int      `json:"max_retries,omitempty"`
	HostTimeout       Duration `json:"host_timeout,omitempty"`
	ScanDelay         Duration `json:"scan_delay,omitempty"`
	MaxScanDelay      Duration `json:"max_scan_delay,omitempty"`
}

// ProfileResponse represents a profile response.
type ProfileResponse struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Description      string            `json:"description,omitempty"`
	ScanType         string            `json:"scan_type" enums:"connect,syn,ack,udp,aggressive,comprehensive"`
	Ports            string            `json:"ports,omitempty"`
	Options          map[string]string `json:"options,omitempty"`
	Timing           TimingProfile     `json:"timing,omitempty"`
	ServiceDetection bool              `json:"service_detection"`
	OSDetection      bool              `json:"os_detection"`
	ScriptScan       bool              `json:"script_scan"`
	UDPScan          bool              `json:"udp_scan"`
	MaxRetries       int               `json:"max_retries,omitempty"`
	HostTimeout      time.Duration     `json:"host_timeout,omitempty"`
	ScanDelay        time.Duration     `json:"scan_delay,omitempty"`
	MaxRatePPS       int               `json:"max_rate_pps,omitempty"`
	MaxHostGroupSize int               `json:"max_host_group_size,omitempty"`
	MinHostGroupSize int               `json:"min_host_group_size,omitempty"`
	Tags             []string          `json:"tags,omitempty"`
	// OSFamily and OSPattern say which hosts the profile suits; empty means any.
	OSFamily  []string `json:"os_family"`
	OSPattern []string `json:"os_pattern,omitempty"`
	// Priority orders profiles that match the same host; higher wins.
	Priority int `json:"priority"`
	// Scripts are the NSE scripts the profile runs.
	Scripts    []string   `json:"scripts"`
	Default    bool       `json:"default"`
	UsageCount int        `json:"usage_count"`
	LastUsed   *time.Time `json:"last_used,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	CreatedBy  string     `json:"created_by,omitempty"`
}

// ListProfiles handles GET /api/v1/profiles - list all profiles with pagination.
//
//	@Summary	List profiles
//	@Description	Get paginated list of scan profiles
//	@Tags	Profiles
//	@Produce	json
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	scan_type query string false "Filter by scan type"
//	@Param	search query string false "Match any part of the profile name, ignoring case"
//	@Param	sort_by query string false "Sort column"
//	@Param	sort_order query string false "Sort direction" Enums(asc,desc)
//	@Success	200 {object} PaginatedResponse{data=[]ProfileResponse}
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/profiles [get]
//	@ID	listProfiles
func (h *ProfileHandler) ListProfiles(w http.ResponseWriter, r *http.Request) {
	listOp := &ListOperation[*db.ScanProfile, db.ProfileFilters]{
		EntityType: entityTypeProfiles,
		MetricName: "api_profiles_listed_total",
		Logger:     h.logger,
		Metrics:    h.metrics,
		GetFilters: h.getProfileFilters,
		ListFromDB: h.service.ListProfiles,
		ToResponse: func(profile *db.ScanProfile) interface{} {
			return h.profileToResponse(profile)
		},
	}
	listOp.Execute(w, r)
}

// CreateProfile handles POST /api/v1/profiles - create a new profile.
//
//	@Summary	Create profile
//	@Description	Create a new scan profile
//	@Tags	Profiles
//	@Accept	json
//	@Produce	json
//	@Param	profile body NewProfileRequest true "Profile configuration"
//	@Success	201 {object} ProfileResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/profiles [post]
//	@ID	createProfile
func (h *ProfileHandler) CreateProfile(w http.ResponseWriter, r *http.Request) {
	CreateEntity[db.ScanProfile, db.CreateProfileInput](
		w, r,
		"profile",
		h.logger,
		h.metrics,
		func(r *http.Request) (db.CreateProfileInput, error) {
			var req ProfileRequest
			if err := parseJSON(r, &req); err != nil {
				return db.CreateProfileInput{}, err
			}
			if err := h.validateProfileRequest(&req); err != nil {
				return db.CreateProfileInput{}, err
			}
			return h.requestToCreateProfile(&req), nil
		},
		h.service.CreateProfile,
		func(profile *db.ScanProfile) interface{} {
			return h.profileToResponse(profile)
		},
		"api_profiles_created_total")
}

// GetProfile handles GET /api/v1/profiles/{id} - get a specific profile.
//
//	@Summary	Get profile
//	@Description	Get scan profile details by ID
//	@Tags	Profiles
//	@Produce	json
//	@Param	profileId path string true "Profile ID"
//	@Success	200 {object} ProfileResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/profiles/{profileId} [get]
//	@ID	getProfile
func (h *ProfileHandler) GetProfile(w http.ResponseWriter, r *http.Request) {
	profileID, err := extractStringFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Getting profile", "request_id", requestID, "profile_id", profileID)

	// Get profile from database
	profile, err := h.service.GetProfile(r.Context(), profileID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("profile not found"))
			return
		}
		h.logger.Error("Failed to get profile", "request_id", requestID, "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to get profile: %w", err))
		return
	}

	response := h.profileToResponse(profile)
	writeJSON(w, r, http.StatusOK, response)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_profiles_retrieved_total", nil)
	}
}

// UpdateProfile handles PUT /api/v1/profiles/{id} - update a profile.
//
//	@Summary	Update profile
//	@Description	Update scan profile configuration. Fields that are sent are validated as on create;
//	@Description	an invalid value returns 400. Fields the body leaves out keep their stored values.
//	@Description	An empty string clears description or ports (no ports runs nmap's default set),
//	@Description	and the options sent are merged into the stored options: an option can be changed
//	@Description	but not removed. A sent os_family replaces the list; an empty list clears it.
//	@Tags	Profiles
//	@Accept	json
//	@Produce	json
//	@Param	profileId path string true "Profile ID"
//	@Param	profile body ProfileRequest true "Updated profile configuration"
//	@Success	200 {object} ProfileResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/profiles/{profileId} [put]
//	@ID	updateProfile
func (h *ProfileHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	profileID, err := extractStringFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Updating profile", "request_id", requestID, "profile_id", profileID)

	// Parse request body
	var req ProfileRequest
	fields, err := parseJSONWithFields(r, &req)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.validateProfileUpdateRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	invalid, err := h.validateStoredHostGroupSizes(r.Context(), profileID, &req, fields)
	if err != nil {
		h.writeProfileUpdateError(w, r, err)
		return
	}
	if invalid != nil {
		writeError(w, r, http.StatusBadRequest, invalid)
		return
	}

	// Update profile in database
	profile, err := h.service.UpdateProfile(r.Context(), profileID, h.requestToUpdateProfile(&req, fields))
	if err != nil {
		h.writeProfileUpdateError(w, r, err)
		return
	}

	response := h.profileToResponse(profile)
	writeJSON(w, r, http.StatusOK, response)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_profiles_updated_total", nil)
	}
}

// writeProfileUpdateError maps an error from reading or updating a profile
// during PUT /profiles/{id} to its HTTP status.
func (h *ProfileHandler) writeProfileUpdateError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.IsNotFound(err):
		writeError(w, r, http.StatusNotFound, fmt.Errorf("profile not found"))
	case errors.IsForbidden(err):
		writeError(w, r, http.StatusForbidden, err)
	default:
		h.logger.Error("Failed to update profile",
			"request_id", getRequestIDFromContext(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to update profile: %w", err))
	}
}

// validateStoredHostGroupSizes checks an update that sends only one of the
// host group sizes against the stored size it pairs with, which the options
// merge keeps. It returns invalid for a pair that create would reject, and err
// when the stored profile cannot be read.
func (h *ProfileHandler) validateStoredHostGroupSizes(
	ctx context.Context, id string, req *ProfileRequest, fields map[string]json.RawMessage,
) (invalid, err error) {
	_, minSent := fields[optMinHostGroupSize]
	_, maxSent := fields[optMaxHostGroupSize]
	if minSent == maxSent {
		// Both sent: validateHostGroupSizes has checked the pair. Neither: nothing changes.
		return nil, nil
	}
	profile, err := h.service.GetProfile(ctx, id)
	if err != nil {
		return nil, err
	}
	_, stored := parseProfileOptions(string(profile.Options))
	minSize, maxSize := req.MinHostGroupSize, req.MaxHostGroupSize
	if minSent {
		maxSize = storedInt(stored[optMaxHostGroupSize])
	} else {
		minSize = storedInt(stored[optMinHostGroupSize])
	}
	if maxSize > 0 && minSize > maxSize {
		return errMinAboveMaxHostGroup, nil
	}
	return nil, nil
}

// storedInt reads an integer option, which JSON holds as a number.
func storedInt(v interface{}) int {
	if n, ok := v.(float64); ok {
		return int(n)
	}
	return 0
}

// DeleteProfile handles DELETE /api/v1/profiles/{id} - delete a profile.
//
//	@Summary	Delete profile
//	@Description	Delete scan profile
//	@Tags	Profiles
//	@Param	profileId path string true "Profile ID"
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	403 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/profiles/{profileId} [delete]
//	@ID	deleteProfile
func (h *ProfileHandler) DeleteProfile(w http.ResponseWriter, r *http.Request) {
	profileID, err := extractStringFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Deleting profile", "request_id", requestID, "profile_id", profileID)

	// Delete profile from database
	err = h.service.DeleteProfile(r.Context(), profileID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("profile not found"))
			return
		}
		if errors.IsForbidden(err) {
			writeError(w, r, http.StatusForbidden, err)
			return
		}
		h.logger.Error("Failed to delete profile", "request_id", requestID, "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to delete profile: %w", err))
		return
	}

	w.WriteHeader(http.StatusNoContent)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_profiles_deleted_total", nil)
	}
}

// ProfileStatsResponse represents effectiveness statistics for a scan profile.
type ProfileStatsResponse struct {
	ProfileID     string     `json:"profile_id"`
	TotalScans    int        `json:"total_scans"`
	UniqueHosts   int        `json:"unique_hosts"`
	LastUsed      *time.Time `json:"last_used"`
	AvgHostsFound *float64   `json:"avg_hosts_found"`
}

// GetProfileStats handles GET /api/v1/profiles/{id}/stats — scan effectiveness stats.
//
//	@Summary	Get profile stats
//	@Description	Get scan effectiveness statistics for a profile
//	@Tags	Profiles
//	@Produce	json
//	@Param	profileId path string true "Profile ID"
//	@Success	200 {object} ProfileStatsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/profiles/{profileId}/stats [get]
//	@ID	getProfileStats
func (h *ProfileHandler) GetProfileStats(w http.ResponseWriter, r *http.Request) {
	profileID, err := extractStringFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Getting profile stats", "request_id", requestID, "profile_id", profileID)

	stats, err := h.service.GetProfileStats(r.Context(), profileID)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("profile not found"))
			return
		}
		h.logger.Error("Failed to get profile stats", "request_id", requestID, "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to get profile stats: %w", err))
		return
	}

	writeJSON(w, r, http.StatusOK, ProfileStatsResponse{
		ProfileID:     stats.ProfileID,
		TotalScans:    stats.TotalScans,
		UniqueHosts:   stats.UniqueHosts,
		LastUsed:      stats.LastUsed,
		AvgHostsFound: stats.AvgHostsFound,
	})
}

// CloneProfile handles POST /api/v1/profiles/{id}/clone — create a copy of an existing profile.
// The JSON body must contain {"name": "<new name>"}.
//
//	@Summary	Clone a scan profile
//	@Description	Creates a copy of the profile under a new name. POST /profiles/{id}/fork does the same.
//	@Tags	Profiles
//	@Accept	json
//	@Produce	json
//	@Param	profileId path string true "Profile ID"
//	@Param	body body CloneProfileRequest true "Name of the copy"
//	@Success	201 {object} ProfileResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/profiles/{profileId}/clone [post]
//	@ID	cloneProfile
func (h *ProfileHandler) CloneProfile(w http.ResponseWriter, r *http.Request) {
	profileID, err := extractStringFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Cloning profile", "request_id", requestID, "profile_id", profileID)

	var body CloneProfileRequest
	if err := parseJSON(r, &body); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	// Before the source is looked up, so a bad name is 400 whether it exists or not.
	if err := validateNewProfileName(body.Name); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	profile, err := h.service.CloneProfile(r.Context(), profileID, body.Name)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("profile not found"))
			return
		}
		if errors.IsConflict(err) {
			writeError(w, r, http.StatusConflict, err)
			return
		}
		h.logger.Error("Failed to clone profile", "request_id", requestID, "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to clone profile: %w", err))
		return
	}

	writeJSON(w, r, http.StatusCreated, h.profileToResponse(profile))

	if h.metrics != nil {
		h.metrics.Counter("api_profiles_cloned_total", nil)
	}
}

// ForkProfile handles POST /api/v1/profiles/{id}/fork, an alias of CloneProfile.
//
//	@Summary	Fork a scan profile
//	@Description	Alias of POST /profiles/{profileId}/clone: creates a copy of the profile under a new name.
//	@Tags	Profiles
//	@Accept	json
//	@Produce	json
//	@Param	profileId path string true "Profile ID"
//	@Param	body body CloneProfileRequest true "Name of the copy"
//	@Success	201 {object} ProfileResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/profiles/{profileId}/fork [post]
//	@ID	forkProfile
func (h *ProfileHandler) ForkProfile(w http.ResponseWriter, r *http.Request) {
	h.CloneProfile(w, r)
}

// Helper methods

// validateProfileRequest validates a profile create request.
func (h *ProfileHandler) validateProfileRequest(req *ProfileRequest) error {
	if err := h.validateBasicProfileFields(req); err != nil {
		return err
	}
	if err := h.validateProfileScanType(req.ScanType); err != nil {
		return err
	}
	return h.validateProfileSettings(req)
}

// validateProfileUpdateRequest validates a profile update request. Name and
// scan type may be omitted, which keeps the stored value; a value that is
// sent is checked as on create.
func (h *ProfileHandler) validateProfileUpdateRequest(req *ProfileRequest) error {
	if utf8.RuneCountInString(req.Name) > maxProfileNameLength {
		return fmt.Errorf("profile name too long (max %d characters)", maxProfileNameLength)
	}
	if utf8.RuneCountInString(req.Description) > maxProfileDescLength {
		return fmt.Errorf("description too long (max %d characters)", maxProfileDescLength)
	}
	if req.ScanType != "" {
		if err := h.validateProfileScanType(req.ScanType); err != nil {
			return err
		}
	}
	return h.validateProfileSettings(req)
}

// validateProfileOSFamily rejects names that are not an OS family hosts can have.
func validateProfileOSFamily(families []string) error {
	for _, name := range families {
		if _, known := osfamily.Known(name); !known {
			return fmt.Errorf("unknown OS family %q (use one of %s)", name, strings.Join(osfamily.Families(), ", "))
		}
	}
	return nil
}

// canonicalOSFamilies returns families by their stored names, without repeats.
func canonicalOSFamilies(families []string) []string {
	result := []string{}
	for _, name := range families {
		if family := osfamily.Canonical(name); !slices.Contains(result, family) {
			result = append(result, family)
		}
	}
	return result
}

// validateProfileSettings checks the fields that create and update validate
// alike: ports, timing, rate limits, host group sizes and tags. Empty ports
// are allowed and run nmap's default port set.
func (h *ProfileHandler) validateProfileSettings(req *ProfileRequest) error {
	if req.Ports != "" {
		if err := services.ParsePortSpec(req.Ports); err != nil {
			return err
		}
	}
	if err := validateProfileOSFamily(req.OSFamily); err != nil {
		return err
	}
	if err := h.validateTimingTemplate(req.Timing.Template); err != nil {
		return err
	}
	if err := h.validateProfileTimeouts(req); err != nil {
		return err
	}
	if err := h.validateProfileRateLimiting(req); err != nil {
		return err
	}
	if err := h.validateHostGroupSizes(req); err != nil {
		return err
	}
	return h.validateProfileTags(req.Tags)
}

// validateNewProfileName checks the name of a profile that is created or
// cloned. The profile's ID is made from it, which sets the limit.
func validateNewProfileName(name string) error {
	if name == "" {
		return fmt.Errorf("profile name is required")
	}
	if utf8.RuneCountInString(name) > maxProfileIDLength {
		return fmt.Errorf("profile name too long (max %d characters)", maxProfileIDLength)
	}
	return nil
}

func (h *ProfileHandler) validateBasicProfileFields(req *ProfileRequest) error {
	if err := validateNewProfileName(req.Name); err != nil {
		return err
	}
	if utf8.RuneCountInString(req.Description) > maxProfileDescLength {
		return fmt.Errorf("description too long (max %d characters)", maxProfileDescLength)
	}
	return nil
}

func (h *ProfileHandler) validateProfileScanType(scanType string) error {
	validScanTypes := map[string]bool{
		scanTypeConnect:       true,
		scanTypeSYN:           true,
		scanTypeACK:           true,
		scanTypeAggressive:    true,
		scanTypeComprehensive: true,
	}
	if !validScanTypes[scanType] {
		return fmt.Errorf("invalid scan type: %s", scanType)
	}
	return nil
}

func (h *ProfileHandler) validateTimingTemplate(template string) error {
	if template == "" {
		return nil
	}
	validTimingTemplates := map[string]bool{
		timingParanoid:     true,
		timingSneaky:       true,
		timingPolite:       true,
		timingNormal:       true,
		scanTypeAggressive: true,
		timingInsane:       true,
	}
	if !validTimingTemplates[template] {
		return fmt.Errorf("invalid timing template: %s", template)
	}
	return nil
}

func (h *ProfileHandler) validateProfileTimeouts(req *ProfileRequest) error {
	hostTimeout := req.HostTimeout.ToDuration()
	if hostTimeout < 0 {
		return fmt.Errorf("host timeout cannot be negative")
	}
	if hostTimeout > maxProfileHostTimeout {
		return fmt.Errorf("host timeout too large (max %s)", maxProfileHostTimeout)
	}
	scanDelay := req.ScanDelay.ToDuration()
	if scanDelay < 0 {
		return fmt.Errorf("scan delay cannot be negative")
	}
	if scanDelay > maxProfileScanDelay {
		return fmt.Errorf("scan delay too large (max %s)", maxProfileScanDelay)
	}

	// Validate timing profile durations
	if req.Timing.MinRTTTimeout.ToDuration() < 0 {
		return fmt.Errorf("min RTT timeout cannot be negative")
	}
	if req.Timing.MaxRTTTimeout.ToDuration() < 0 {
		return fmt.Errorf("max RTT timeout cannot be negative")
	}
	minRTT := req.Timing.MinRTTTimeout.ToDuration()
	maxRTT := req.Timing.MaxRTTTimeout.ToDuration()
	if minRTT > maxRTT && maxRTT > 0 {
		return fmt.Errorf("min RTT timeout cannot be greater than max RTT timeout")
	}
	return nil
}

func (h *ProfileHandler) validateProfileRateLimiting(req *ProfileRequest) error {
	if req.MaxRetries < 0 {
		return fmt.Errorf("max retries cannot be negative")
	}
	if req.MaxRetries > maxProfileRetries {
		return fmt.Errorf("max retries too high (max %d)", maxProfileRetries)
	}
	if req.MaxRatePPS < 0 {
		return fmt.Errorf("max rate PPS cannot be negative")
	}
	if req.MaxRatePPS > maxProfileRatePPS {
		return fmt.Errorf("max rate PPS too high (max %d)", maxProfileRatePPS)
	}
	return nil
}

func (h *ProfileHandler) validateHostGroupSizes(req *ProfileRequest) error {
	if req.MaxHostGroupSize < 0 {
		return fmt.Errorf("max host group size cannot be negative")
	}
	if req.MinHostGroupSize < 0 {
		return fmt.Errorf("min host group size cannot be negative")
	}
	if req.MinHostGroupSize > req.MaxHostGroupSize && req.MaxHostGroupSize > 0 {
		return errMinAboveMaxHostGroup
	}
	return nil
}

func (h *ProfileHandler) validateProfileTags(tags []string) error {
	for i, tag := range tags {
		if tag == "" {
			return fmt.Errorf("tag %d is empty", i+1)
		}
		if utf8.RuneCountInString(tag) > maxProfileTagLength {
			return fmt.Errorf("tag %d too long (max %d characters)", i+1, maxProfileTagLength)
		}
	}
	return nil
}

// getProfileFilters extracts filter parameters from request.
func (h *ProfileHandler) getProfileFilters(r *http.Request) db.ProfileFilters {
	filters := db.ProfileFilters{}

	if scanType := r.URL.Query().Get("scan_type"); scanType != "" {
		filters.ScanType = scanType
	}
	filters.Search = strings.TrimSpace(r.URL.Query().Get("search"))

	if sortBy := r.URL.Query().Get("sort_by"); sortBy != "" {
		filters.SortBy = sortBy
	}
	if sortOrder := r.URL.Query().Get("sort_order"); sortOrder != "" {
		filters.SortOrder = sortOrder
	}

	return filters
}

// buildProfileOptions assembles the options map from a ProfileRequest, merging
// user-provided key/value pairs with the boolean scan flags.
func buildProfileOptions(req *ProfileRequest) map[string]interface{} {
	options := make(map[string]interface{})
	for k, v := range req.Options {
		options[k] = v
	}
	options["service_detection"] = req.ServiceDetection
	options["os_detection"] = req.OSDetection
	options["script_scan"] = req.ScriptScan
	options["udp_scan"] = req.UDPScan
	options["max_retries"] = req.MaxRetries
	options["host_timeout"] = req.HostTimeout.ToDuration()
	options["scan_delay"] = req.ScanDelay.ToDuration()
	options["max_rate_pps"] = req.MaxRatePPS
	options["max_host_group_size"] = req.MaxHostGroupSize
	options["min_host_group_size"] = req.MinHostGroupSize
	options["default"] = req.Default
	return options
}

// Option keys for the host group sizes, which are validated as a pair.
const (
	optMinHostGroupSize = "min_host_group_size"
	optMaxHostGroupSize = "max_host_group_size"
)

// errMinAboveMaxHostGroup rejects a min host group size above the max.
var errMinAboveMaxHostGroup = stderrors.New("min host group size cannot be greater than max host group size")

// profileOptionKeys are the request fields that are stored in a profile's
// options column, by their JSON names.
var profileOptionKeys = []string{
	"service_detection", "os_detection", "script_scan", "udp_scan",
	"max_retries", "host_timeout", "scan_delay", "max_rate_pps",
	optMaxHostGroupSize, optMinHostGroupSize, "default",
}

// buildProfileUpdateOptions returns the options an update changes: the
// request's free-form options plus each option field the body contains. The
// repository merges them into the stored options, so a field the client left
// out keeps its stored value. It returns nil when the update changes none.
func buildProfileUpdateOptions(req *ProfileRequest, fields map[string]json.RawMessage) map[string]interface{} {
	all := buildProfileOptions(req)
	options := make(map[string]interface{})
	for k, v := range req.Options {
		options[k] = v
	}
	for _, key := range profileOptionKeys {
		if _, sent := fields[key]; sent {
			options[key] = all[key]
		} else {
			// A free-form option never stands in for an option field, as on create.
			delete(options, key)
		}
	}
	if len(options) == 0 {
		return nil
	}
	return options
}

// requestToCreateProfile converts a ProfileRequest to a typed CreateProfileInput for the DB layer.
func (h *ProfileHandler) requestToCreateProfile(req *ProfileRequest) db.CreateProfileInput {
	return db.CreateProfileInput{
		Name:        req.Name,
		Description: req.Description,
		ScanType:    req.ScanType,
		Ports:       req.Ports,
		Options:     buildProfileOptions(req),
		Timing:      req.Timing.Template,
		OSFamily:    canonicalOSFamilies(req.OSFamily),
	}
}

// requestToUpdateProfile converts a ProfileRequest to a typed UpdateProfileInput for the DB layer.
// Only non-empty fields are set, and options only for the fields the body
// contains, so that absent values don't overwrite existing data. Description
// and ports are optional on a profile, so an empty string sent for either one
// clears it.
func (h *ProfileHandler) requestToUpdateProfile(
	req *ProfileRequest, fields map[string]json.RawMessage,
) db.UpdateProfileInput {
	input := db.UpdateProfileInput{
		Options: buildProfileUpdateOptions(req, fields),
	}
	if req.Name != "" {
		input.Name = &req.Name
	}
	if req.Description != "" || sentNonNull(fields, "description") {
		input.Description = &req.Description
	}
	if req.ScanType != "" {
		input.ScanType = &req.ScanType
	}
	if req.Ports != "" || sentNonNull(fields, "ports") {
		input.Ports = &req.Ports
	}
	if req.Timing.Template != "" {
		input.Timing = &req.Timing.Template
	}
	if sentNonNull(fields, "os_family") {
		input.OSFamily = canonicalOSFamilies(req.OSFamily)
	}
	return input
}

// sentNonNull reports whether the body has the field with a value other than
// null, which counts as leaving it out.
func sentNonNull(fields map[string]json.RawMessage, key string) bool {
	raw, ok := fields[key]
	return ok && string(raw) != "null"
}

// parseProfileOptions parses JSON options and converts to string map
func parseProfileOptions(optionsJSON string) (stringOptions map[string]string, parsedOptions map[string]interface{}) {
	stringOptions = make(map[string]string)

	if optionsJSON == "" {
		parsedOptions = make(map[string]interface{})
	} else if err := json.Unmarshal([]byte(optionsJSON), &parsedOptions); err != nil {
		parsedOptions = make(map[string]interface{})
	} else {
		// Convert to map[string]string for response
		for k, v := range parsedOptions {
			if str, ok := v.(string); ok {
				stringOptions[k] = str
			}
		}
	}

	return stringOptions, parsedOptions
}

// extractScanFlags extracts boolean scan flags from options with fallbacks
func extractScanFlags(parsedOptions map[string]interface{}, profile *db.ScanProfile) (service, os, script, udp bool) {
	if val, ok := parsedOptions["service_detection"].(bool); ok {
		service = val
	} else {
		service = profile.ScanType == scanTypeComprehensive
	}

	if val, ok := parsedOptions["os_detection"].(bool); ok {
		os = val
	} else {
		os = profile.ScanType == scanTypeAggressive || profile.ScanType == scanTypeComprehensive
	}

	if val, ok := parsedOptions["script_scan"].(bool); ok {
		script = val
	} else {
		script = len(profile.Scripts) > 0 || profile.ScanType == scanTypeComprehensive
	}

	if val, ok := parsedOptions["udp_scan"].(bool); ok {
		udp = val
	}

	return service, os, script, udp
}

// extractAdditionalOptions extracts numeric and duration options
func extractAdditionalOptions(parsedOptions map[string]interface{}) (
	maxRetries, maxRatePPS int, hostTimeout, scanDelay time.Duration) {
	if val, ok := parsedOptions["max_retries"].(float64); ok {
		maxRetries = int(val)
	}
	if val, ok := parsedOptions["max_rate_pps"].(float64); ok {
		maxRatePPS = int(val)
	}
	hostTimeout = services.OptionDuration(parsedOptions["host_timeout"])
	scanDelay = services.OptionDuration(parsedOptions["scan_delay"])
	return maxRetries, maxRatePPS, hostTimeout, scanDelay
}

// profileToResponse converts a database profile to response format.
func (h *ProfileHandler) profileToResponse(profile *db.ScanProfile) ProfileResponse {
	response := ProfileResponse{
		ID:          profile.ID,
		Name:        profile.Name,
		Description: profile.Description,
		ScanType:    profile.ScanType,
		Ports:       profile.Ports,
		Default:     profile.BuiltIn,
		CreatedAt:   profile.CreatedAt,
		UpdatedAt:   profile.UpdatedAt,
		OSFamily:    append(make([]string, 0, len(profile.OSFamily)), profile.OSFamily...),
		OSPattern:   []string(profile.OSPattern),
		Priority:    profile.Priority,
		Scripts:     append(make([]string, 0, len(profile.Scripts)), profile.Scripts...),
	}

	// Parse options using helper function
	stringOptions, parsedOptions := parseProfileOptions(string(profile.Options))
	response.Options = stringOptions

	// Parse timing information
	if profile.Timing != "" {
		response.Timing = TimingProfile{
			Template: profile.Timing,
		}
	}

	// Extract scan flags using helper function
	response.ServiceDetection, response.OSDetection, response.ScriptScan, response.UDPScan =
		extractScanFlags(parsedOptions, profile)

	// Extract additional options using helper function
	response.MaxRetries, response.MaxRatePPS, response.HostTimeout, response.ScanDelay =
		extractAdditionalOptions(parsedOptions)

	response.MinHostGroupSize = storedInt(parsedOptions[optMinHostGroupSize])
	response.MaxHostGroupSize = storedInt(parsedOptions[optMaxHostGroupSize])

	// Convert scripts array to tags (as placeholder)
	response.Tags = []string(profile.Scripts)

	response.UsageCount = profile.UsageCount
	response.LastUsed = profile.LastUsed

	return response
}

// CloneProfileRequest names the copy made by POST /profiles/{id}/clone.
type CloneProfileRequest struct {
	// Name is at most 100 characters, as the copy's ID is made from it.
	Name string `json:"name" validate:"required" maxLength:"100"`
}
