// Package db provides typed input structs for all database mutating methods.
// These replace the previous interface{}/map[string]interface{} parameters,
// giving callers compile-time safety and making the available fields explicit.
package db

import (
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
)

// ── Scan inputs ───────────────────────────────────────────────────────────────

// StageKey identifies smart work for one ownership period of one address.
// An empty stage denotes an ordinary scan.
type StageKey struct {
	Address string
	Period  int64
	Stage   string
	Variant string
}

// CreateScanInput holds the data required to create a new scan record.
type CreateScanInput struct {
	Smart       StageKey
	ExcludeSlow bool
	Name        string
	Description string
	Targets     []string
	ScanType    string
	Ports       string
	ProfileID   *string
	OSDetection bool
	// OSDetectionSet marks OSDetection as given by the caller. When false and
	// ProfileID is set, the profile's os_detection option applies.
	OSDetectionSet bool
	NetworkID      *uuid.UUID // optional: caller-supplied FK to an existing networks row
	Source         *string    // optional: one of the ScanSource* constants
	// TargetHostIDs binds selected IPs to their host IDs for this run.
	TargetHostIDs map[string]uuid.UUID
	// RunOptions holds the nmap tuning taken from the scan's profile. It is
	// snapshotted at creation so later profile edits don't change the scan.
	RunOptions *ScanRunOptions
	// SmartScanID puts a Smart Scan step into this Smart Scan; FollowsScan into
	// the one of the scan it follows up. Without either, a step starts a new one.
	SmartScanID *uuid.UUID
	FollowsScan *uuid.UUID
}

// UpdateScanInput holds the optional fields that may be changed on an existing
// scan.  A nil pointer means "leave this field unchanged".
type UpdateScanInput struct {
	Name        *string
	Description *string
	ScanType    *string
	Ports       *string
	ProfileID   *string
	Status      *string
	// UpdateScan stores none of Targets, Options and OSDetection, but a
	// started scan refuses a value that differs from its own, as for the
	// other fields that say what a scan does.
	Targets     []string
	Options     map[string]string
	OSDetection *bool
}

// sendsDefinition reports whether the input sends anything that says what
// the scan does, as opposed to its name, description or status.
func (in UpdateScanInput) sendsDefinition() bool {
	return in.ScanType != nil || in.Ports != nil || in.ProfileID != nil ||
		len(in.Targets) > 0 || len(in.Options) > 0 || in.OSDetection != nil
}

// changesDefinition reports whether a value the input sends about what the
// scan does differs from the stored scan's. An empty value changes nothing.
func (in UpdateScanInput) changesDefinition(stored *Scan) bool {
	differs := func(sent *string, kept string) bool { return sent != nil && *sent != kept }
	profile := ""
	if stored.ProfileID != nil {
		profile = *stored.ProfileID
	}
	if differs(in.ScanType, stored.ScanType) || differs(in.Ports, stored.Ports) || differs(in.ProfileID, profile) {
		return true
	}
	if len(in.Targets) > 0 && !slices.Equal(in.Targets, stored.Targets) {
		return true
	}
	osDetection, _ := stored.Options[colOSDetection].(bool)
	if in.OSDetection != nil && *in.OSDetection != osDetection {
		return true
	}
	// Options are compared as a scan reports them: its values as strings.
	for name, value := range in.Options {
		kept, ok := stored.Options[name]
		if value != "" && (!ok || value != fmt.Sprint(kept)) {
			return true
		}
	}
	return false
}

// ── Host inputs ───────────────────────────────────────────────────────────────

// CreateHostInput holds the data required to create a new host record.
type CreateHostInput struct {
	IPAddress      string
	Hostname       string
	Vendor         string
	OSFamily       string
	OSName         string
	OSVersion      string
	IgnoreScanning bool
	Status         string
	// Tags is the initial list of labels to assign to this host.
	Tags []string
}

// UpdateHostInput holds the optional fields that may be changed on an existing
// host.  A nil pointer means "leave this field unchanged".
type UpdateHostInput struct {
	HardwareOverride *string // empty restores automatic inference
	// Hostname sets the hostname when non-nil, as one a user entered; a pointer
	// to "" clears it.
	Hostname *string
	Vendor   *string
	// OS sets the OS by hand, as SetManualOS does, together with the other fields.
	OS *ManualOS
	// The OS fields are what a client sent. HostService.UpdateHost makes them the OS
	// above, and HostRepository.UpdateHost does not store them.
	OSFamily              *string
	OSName                *string
	OSVersion             *string
	IgnoreScanning        *bool
	ExcludeScheduledScans *bool
	IsVIP                 *bool
	detectedVIP           bool
	VIPReason             *string
	Status                *string
	// Tags replaces the host's entire tag list when non-nil.
	// A pointer to an empty slice clears all tags; nil means "leave unchanged".
	Tags *[]string
	// Notes sets the host's notes when non-nil; a pointer to "" clears them.
	Notes *string
	// ExpectedNotes, when non-nil, makes the whole update a conflict unless the
	// stored notes are exactly these; "" stands for no notes.
	ExpectedNotes *string
}

// MaxHostNotesLength is how many characters a host's notes may have.
const MaxHostNotesLength = 10000

// ── Profile inputs ────────────────────────────────────────────────────────────

// CreateProfileInput holds the data required to create a new scan profile.
type CreateProfileInput struct {
	Name        string
	Description string
	ScanType    string
	Ports       string
	Options     map[string]interface{}
	Timing      string
	// OSFamily makes automatic scans use the profile for hosts of these families.
	OSFamily []string
}

// UpdateProfileInput holds the optional fields that may be changed on an
// existing profile.  A nil pointer / nil map means "leave this field
// unchanged".  Options are merged into the stored options key by key.
type UpdateProfileInput struct {
	Name        *string
	Description *string
	ScanType    *string
	Ports       *string
	Timing      *string
	Scripts     []string
	Options     map[string]interface{}
	Priority    *int
	OSFamily    []string // nil keeps the stored families, empty clears them
}

// ── Schedule inputs ───────────────────────────────────────────────────────────

// CreateScheduleInput holds the data required to create a new scheduled job.
type CreateScheduleInput struct {
	Name           string
	JobType        string
	CronExpression string
	JobConfig      map[string]interface{}
	Enabled        bool
	// NextRun is when the schedule first fires; nil stores NULL.
	NextRun *time.Time
}

// UpdateScheduleInput holds the optional fields that may be changed on an
// existing schedule.  A nil pointer / nil map means "leave this field
// unchanged".
type UpdateScheduleInput struct {
	Name           *string
	JobType        *string
	CronExpression *string
	JobConfig      map[string]interface{}
	Enabled        *bool
	NextRun        *time.Time
}

// ── Discovery job inputs ──────────────────────────────────────────────────────

// CreateDiscoveryJobInput holds the data required to create a new discovery
// job.  Networks must contain at least one CIDR; only the first is used when
// creating the underlying DB row.  NetworkID, when set, links the job to a
// registered network in the networks table so discovery history and stats can
// be surfaced from the network detail view.
type CreateDiscoveryJobInput struct {
	Networks  []string
	Method    string
	NetworkID *uuid.UUID // optional FK to registered network
}

// UpdateDiscoveryJobInput holds the optional fields that may be changed on an
// existing discovery job.  A nil pointer means "leave this field unchanged".
type UpdateDiscoveryJobInput struct {
	Method          *string
	Status          *string
	HostsDiscovered *int
	HostsResponsive *int
	StartedAt       *time.Time
	CompletedAt     *time.Time
	Unprivileged    *bool
	// OnlyIfRunning leaves a job that is no longer running as it is; the update
	// then returns not found.
	OnlyIfRunning bool
}

// statusGuard is the extra WHERE condition OnlyIfRunning asks for.
func (in UpdateDiscoveryJobInput) statusGuard() string {
	if in.OnlyIfRunning {
		return " AND status = 'running'"
	}
	return ""
}

// ── Group inputs ──────────────────────────────────────────────────────────────

// CreateGroupInput holds the data required to create a new host group.
type CreateGroupInput struct {
	Name        string
	Description string
	FilterRule  *JSONB // optional stored FilterExpr (not enforced in v0.24)
	Color       string // hex color, e.g. "#3b82f6"
}

// UpdateGroupInput holds the optional fields that may be changed on an existing
// host group. A nil pointer means "leave this field unchanged".
type UpdateGroupInput struct {
	Name        *string
	Description *string
	FilterRule  *JSONB // set to non-nil to update; ignored unless ClearFilter is true or non-nil
	ClearFilter bool   // when true, sets filter_rule to NULL regardless of FilterRule value
	Color       *string
}
