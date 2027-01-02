// Package db provides scan-related database operations for scanorama.
package db

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// ScanJobRepository handles scan job operations.
type ScanJobRepository struct {
	db *DB
}

// NewScanJobRepository creates a new scan job repository.
func NewScanJobRepository(db *DB) *ScanJobRepository {
	return &ScanJobRepository{db: db}
}

// Create creates a new scan job. A job stored with a start time, such as the
// record of a scheduled host scan written once the scan has run, is created
// at that time, so created_at is never later than started_at; any other job
// is created now.
func (r *ScanJobRepository) Create(ctx context.Context, job *ScanJob) error {
	query := `
		INSERT INTO scan_jobs (
			id, network_id, status, created_at,
			started_at, completed_at, scan_stats, execution_details, source, started_by
		)
		VALUES (
			:id, :network_id, :status, COALESCE(CAST(:started_at AS timestamptz), NOW()),
			:started_at, :completed_at, :scan_stats, :execution_details, :source, :started_by
		)
		RETURNING created_at`

	if job.ID == uuid.Nil {
		job.ID = uuid.New()
	}
	job.StartedBy = StarterFrom(ctx)

	rows, err := r.db.NamedQueryContext(ctx, query, job)
	if err != nil {
		return sanitizeDBError("create scan job", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close rows", "error", err)
		}
	}()

	if rows.Next() {
		if err := rows.Scan(&job.CreatedAt); err != nil {
			return sanitizeDBError("scan created scan job", err)
		}
	}

	return nil
}

// RecordFailed stores job as failed, with its completion time and error
// message, in one statement. It creates the row, at the job's start time as
// Create does, or ends the job's running row, which keeps its other columns.
// A job that already ended is left as it is.
func (r *ScanJobRepository) RecordFailed(ctx context.Context, job *ScanJob) error {
	job.Status = ScanJobStatusFailed
	job.StartedBy = StarterFrom(ctx)
	_, err := r.db.NamedExecContext(ctx, `
		INSERT INTO scan_jobs (
			id, network_id, status, created_at,
			started_at, completed_at, error_message, execution_details, source, started_by
		)
		VALUES (
			:id, :network_id, :status, :started_at,
			:started_at, :completed_at, :error_message, :execution_details, :source, :started_by
		)
		ON CONFLICT (id) DO UPDATE SET
			status        = EXCLUDED.status,
			completed_at  = EXCLUDED.completed_at,
			error_message = EXCLUDED.error_message
		WHERE scan_jobs.status = '`+ScanJobStatusRunning+`'`, job)
	if err != nil {
		return sanitizeDBError("record failed scan job", err)
	}
	return nil
}

// UpdateStatus updates a scan job status.
func (r *ScanJobRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string, errorMsg *string) error {
	var query string
	var args []interface{}

	now := time.Now()

	switch status {
	case ScanJobStatusRunning:
		query = `
			UPDATE scan_jobs
			SET
			    status = $1,
			    started_at = $2
			WHERE id = $3`
		args = []interface{}{status, now, id}
	case ScanJobStatusCompleted, ScanJobStatusFailed:
		if errorMsg != nil {
			query = `
				UPDATE scan_jobs
				SET
				    status = $1,
				    completed_at = $2,
				    error_message = $3
				WHERE id = $4`
			args = []interface{}{status, now, *errorMsg, id}
		} else {
			query = `
				UPDATE scan_jobs
				SET
				    status = $1,
				    completed_at = $2
				WHERE id = $3`
			args = []interface{}{status, now, id}
		}
	default:
		query = `UPDATE scan_jobs SET status = $1 WHERE id = $2`
		args = []interface{}{status, id}
	}

	_, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return sanitizeDBError("update scan job status", err)
	}

	return nil
}

// GetByID retrieves a scan job by ID.
func (r *ScanJobRepository) GetByID(ctx context.Context, id uuid.UUID) (*ScanJob, error) {
	var job ScanJob
	query := `
		SELECT *
		FROM scan_jobs
		WHERE id = $1`

	if err := r.db.GetContext(ctx, &job, query, id); err != nil {
		return nil, sanitizeDBError("get scan job", err)
	}

	return &job, nil
}

// UpdateStats replaces the scan_stats JSON of an existing scan job.
func (r *ScanJobRepository) UpdateStats(ctx context.Context, id uuid.UUID, stats JSONB) error {
	if _, err := r.db.ExecContext(ctx,
		`UPDATE scan_jobs SET scan_stats = $1 WHERE id = $2`, stats, id,
	); err != nil {
		return fmt.Errorf("failed to update scan job stats: %w", err)
	}
	return nil
}

// FindContainingNetworkSQL is exported so the scanning package's tests can
// match the exact string under sqlmock.QueryMatcherEqual.
const FindContainingNetworkSQL = `SELECT id FROM networks WHERE $1::inet <<= cidr ORDER BY masklen(cidr) DESC LIMIT 1`

// FindContainingNetwork returns the ID of the most-specific registered
// network whose CIDR contains target (any valid PostgreSQL inet literal: a
// bare IP, /32, /128, or a broader CIDR), for use as scan_jobs.network_id.
// It returns uuid.Nil and no error when no registered network contains the
// target, which is the common case for ad-hoc scans.
//
// Longest-prefix-match semantics: if both 10.0.0.0/16 and 10.0.0.0/24 are
// registered and target is 10.0.0.5, the /24 wins.
func (r *ScanJobRepository) FindContainingNetwork(ctx context.Context, target string) (uuid.UUID, error) {
	var id uuid.UUID
	err := r.db.QueryRowContext(ctx, FindContainingNetworkSQL, target).Scan(&id)
	if err == nil {
		return id, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, nil
	}
	return uuid.Nil, fmt.Errorf("failed to look up containing network for %q: %w", target, err)
}

// PortScanRepository handles port scan operations.
type PortScanRepository struct {
	db *DB
}

// NewPortScanRepository creates a new port scan repository.
func NewPortScanRepository(db *DB) *PortScanRepository {
	return &PortScanRepository{db: db}
}

// inPortOrder sorts a batch, so that two scans of one address lock the rows of
// address_ports (migration 102) in one order.
func inPortOrder(scans []*PortScan) []*PortScan {
	return slices.SortedStableFunc(slices.Values(scans), func(a, b *PortScan) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.Protocol, b.Protocol))
	})
}

// CreateBatch stores what a scan found at the ports of one host. ip is the address
// that was scanned, and read says when and who answered. It returns false, and
// writes nothing, when the result may not be the host's (see evidenceOwner).
//
// Storing the results of a job again changes only what differs.
func (r *PortScanRepository) CreateBatch(
	ctx context.Context, hostID uuid.UUID, ip string, read EvidenceRead, scans []*PortScan,
) (bool, error) {
	return r.storeHostPorts(ctx, hostID, ip, read, scans, uuid.Nil, 0)
}

// RegularPortScanMinPorts distinguishes a broad scan from a targeted probe
// when the stored Smart Scan stage does not establish broad coverage.
const RegularPortScanMinPorts = 100

// StoreRegularScan records coverage if this job probed enough ports or is a
// regular Smart Scan stage. Port count includes results summarized by nmap.
func (r *PortScanRepository) StoreRegularScan(
	ctx context.Context, hostID uuid.UUID, ip string, read EvidenceRead, scans []*PortScan, job uuid.UUID, probed int,
) (bool, error) {
	return r.storeHostPorts(ctx, hostID, ip, read, scans, job, probed)
}

func (r *PortScanRepository) storeHostPorts(
	ctx context.Context, hostID uuid.UUID, ip string, read EvidenceRead, scans []*PortScan, job uuid.UUID, probed int,
) (bool, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, sanitizeDBError("begin transaction", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, origin, held, err := lockEvidenceOwner(ctx, tx, hostID, ip, read)
	if err != nil || !held {
		return false, err
	}

	if err := insertPortScans(ctx, tx, hostID, origin, scans); err != nil {
		return false, err
	}
	if job != uuid.Nil && probed > 0 && origin.Valid {
		noOpen := !slices.ContainsFunc(scans, func(p *PortScan) bool { return p.State == PortStateOpen })
		if err := recordRegularScan(ctx, tx, hostID, origin, job, probed, noOpen); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, sanitizeDBError("commit transaction", err)
	}
	return true, nil
}

func recordRegularScan(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, origin sql.NullString, job uuid.UUID, probed int, noOpen bool,
) error {
	const query = `
		UPDATE hosts h SET regular_port_scan=$2::evidence_origin, regular_port_scan_no_open=$5
		FROM scan_jobs j WHERE h.id=$1 AND j.id=$3
		  AND $4::int > 0
		  AND (j.smart_stage IN ('` + StagePorts + `','` + StageFullTCP + `')
		    OR ($4 >= $6 AND COALESCE(j.smart_stage, '') NOT IN
		      ('` + StageOS + `','` + StageIdentity + `','` + StageIdentify + `','` + StageServices + `')))
		  AND ((h.regular_port_scan).observed_at IS NULL
		    OR (h.regular_port_scan).observed_at < ($2::evidence_origin).observed_at)`
	_, err := tx.ExecContext(ctx, query, hostID, origin, job, probed, noOpen, RegularPortScanMinPorts)
	return sanitizeDBError("record regular port scan", err)
}

// insertPortScans stores the results of one host. The statement is planned once, because
// a host can have a thousand closed ports.
func insertPortScans(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, origin sql.NullString,
	scans []*PortScan,
) error {
	if len(scans) == 0 {
		return nil
	}
	// The trigger capture_address_ports keeps the state of the listener.
	const query = `
		INSERT INTO port_scans (
			id, job_id, host_id, port, protocol, state,
			service_name, service_version, service_product, banner,
			scan_duration_ms, origin, scanned_at, service_method, service_tls, service_os, service_cpes
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12,
			COALESCE(($12::evidence_origin).observed_at, NOW()), NULLIF($13, ''), $14,
			NULLIF($15, ''), NULLIF($16::text[], '{}'))
		ON CONFLICT (job_id, host_id, port, protocol)
		DO UPDATE SET
			state = EXCLUDED.state,
			service_name = EXCLUDED.service_name,
			service_version = EXCLUDED.service_version,
			service_product = EXCLUDED.service_product,
			banner = EXCLUDED.banner,
			scan_duration_ms = EXCLUDED.scan_duration_ms,
			origin = EXCLUDED.origin,
			scanned_at = EXCLUDED.scanned_at,
			service_method = EXCLUDED.service_method,
			service_tls = EXCLUDED.service_tls,
			service_os = EXCLUDED.service_os,
			service_cpes = EXCLUDED.service_cpes
		WHERE (port_scans.state, port_scans.service_name, port_scans.service_version, port_scans.service_product,
				port_scans.banner, port_scans.scan_duration_ms, port_scans.origin, port_scans.service_method,
				port_scans.service_tls, port_scans.service_os, port_scans.service_cpes)
			IS DISTINCT FROM (EXCLUDED.state, EXCLUDED.service_name, EXCLUDED.service_version,
				EXCLUDED.service_product, EXCLUDED.banner, EXCLUDED.scan_duration_ms, EXCLUDED.origin,
				EXCLUDED.service_method, EXCLUDED.service_tls, EXCLUDED.service_os, EXCLUDED.service_cpes)`

	insert, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return sanitizeDBError("prepare port scan insert", err)
	}
	defer func() { _ = insert.Close() }()
	for _, scan := range inPortOrder(scans) {
		if scan.ID == uuid.Nil {
			scan.ID = uuid.New()
		}
		if _, err := insert.ExecContext(ctx, scan.ID, scan.JobID, hostID, scan.Port, scan.Protocol, scan.State,
			scan.ServiceName, scan.ServiceVersion, scan.ServiceProduct, scan.Banner,
			scan.ScanDurationMs, origin, scan.ServiceMethod, scan.ServiceTLS,
			scan.ServiceOS, pq.Array(scan.ServiceCPEs)); err != nil {
			return sanitizeDBError("insert port scan", err)
		}
	}
	return nil
}

// KnownPort is a port that a later result can say something new about.
type KnownPort struct {
	Port     int    `db:"port"`
	Protocol string `db:"protocol"`
	Open     bool   `db:"open"` // the latest observation; otherwise only a closure is news
}

// knownPortsSQL selects the KnownPorts of the host $1.
var knownPortsSQL = `
	SELECT port, protocol, bool_or(open) AS open FROM (
		SELECT port, protocol, true AS open FROM ` + currentPortScans + ` cps WHERE host_id = $1 AND state = 'open'
		UNION ALL
		SELECT port, transport, false FROM current_ports WHERE host_id = $1
		UNION ALL
		SELECT port, protocol, false FROM port_banners
		WHERE host_id = $1 AND (` + originAt("origin", "protocol", "port_banners.port").current() + `
			OR ` + originAt("script_origin", "protocol", "port_banners.port").current() + `)
		UNION ALL
		SELECT port, 'tcp', false FROM certificates
		WHERE host_id = $1 AND ` + originAt("origin", "'tcp'", "certificates.port").current() + `
		UNION ALL
		SELECT 161, 'udp', false FROM host_snmp_data
		WHERE host_id = $1 AND ` + originAt("origin", "'udp'", "161").current() + `
		UNION ALL
		SELECT port, transport, false FROM identity_observations o
		WHERE host_id = $1 AND state = 'collected' AND port > 0 AND ` + evidenceAt{
	address: "o.address", observed: "o.observed_at", period: "o.period", transport: "o.transport", port: "o.port",
}.current() + `
	) known GROUP BY port, protocol ORDER BY port, protocol`

// KnownPorts returns the ports of a host that were last seen open, those that a scan
// found in any state in the current period, and those with a banner, title, certificate,
// reply or SNMP answer that a closure would end. A closed port stays known: only the time
// of its last closure tells that a late report of an open port is outdated.
func (r *PortScanRepository) KnownPorts(ctx context.Context, hostID uuid.UUID) ([]KnownPort, error) {
	ports := []KnownPort{}
	if err := r.db.SelectContext(ctx, &ports, knownPortsSQL, hostID); err != nil {
		return nil, sanitizeDBError("get known ports", err)
	}
	return ports, nil
}

// GetByHost retrieves all port scans for a host.
func (r *PortScanRepository) GetByHost(ctx context.Context, hostID uuid.UUID) ([]*PortScan, error) {
	var scans []*PortScan
	query := `
		SELECT id, job_id, host_id, port, protocol, state, service_name,
		       ` + nmapProductFieldsSQL("$2") + `,
		       banner, scanned_at, scan_duration_ms
		FROM port_scans
		WHERE host_id = $1
		ORDER BY port`

	if err := r.db.SelectContext(ctx, &scans, query, hostID, ignoredNmapProductArg); err != nil {
		return nil, sanitizeDBError("get port scans", err)
	}

	return scans, nil
}

// RecordHostTiming stores a host's elapsed time once, independent of port rows.
func (r *ScanJobRepository) RecordHostTiming(ctx context.Context, jobID, hostID uuid.UUID, ms, ports int) error {
	_, err := r.db.ExecContext(ctx, `
        INSERT INTO host_scan_timings (job_id, host_id, duration_ms, port_count)
        VALUES ($1, $2, $3, NULLIF($4, 0))
        ON CONFLICT (job_id, host_id) DO UPDATE SET
            duration_ms = EXCLUDED.duration_ms, port_count = EXCLUDED.port_count`, jobID, hostID, ms, ports)
	if err != nil {
		return sanitizeDBError("record host timing", err)
	}
	return nil
}

// SkippedTarget is a target the scan skipped, as stored in scan_stats.
type SkippedTarget struct {
	Target string `json:"target" example:"nosuch.example"`
	Reason string `json:"reason" example:"host name does not resolve"`
}

// Scan represents a scan configuration and execution state.
type Scan struct {
	Smart        StageKey               `json:"-" db:"-"` // Stored stage and address period for execution.
	ID           uuid.UUID              `json:"id" db:"id"`
	Name         string                 `json:"name" db:"name"`
	Description  string                 `json:"description" db:"description"`
	Targets      []string               `json:"targets" db:"targets"`
	ScanType     string                 `json:"scan_type" db:"scan_type"`
	Ports        string                 `json:"ports" db:"ports"`
	ProfileID    *string                `json:"profile_id" db:"profile_id"`
	Options      map[string]interface{} `json:"options" db:"options"`
	ScheduleID   *uuid.UUID             `json:"schedule_id" db:"schedule_id"`
	Status       string                 `json:"status" db:"status"`
	CreatedAt    time.Time              `json:"created_at" db:"created_at"`
	UpdatedAt    time.Time              `json:"updated_at" db:"updated_at"`
	StartedAt    *time.Time             `json:"started_at" db:"started_at"`
	CompletedAt  *time.Time             `json:"completed_at" db:"completed_at"`
	ErrorMessage *string                `json:"error_message,omitempty" db:"error_message"`
	DurationStr  *string                `json:"duration,omitempty" db:"-"`
	DurationMs   *int64                 `json:"duration_ms,omitempty" db:"-"`
	// Only host history includes measurements for a particular host.
	HostDurationMs *int `json:"host_duration_ms,omitempty" db:"-"`
	HostPortCount  *int `json:"host_port_count,omitempty" db:"-"`
	// Source, NetworkID, HostsUp and OpenPorts are filled by ListScans,
	// GetHostScans and GetScan.
	// Source is what started the scan (ScanSource*); NetworkID is set for a
	// scan started for a network; HostsUp comes from the scan's stats and is
	// nil until it has any; OpenPorts counts the scan's open-port results.
	Source       *string    `json:"source,omitempty" db:"-"`
	NetworkID    *uuid.UUID `json:"network_id,omitempty" db:"-"`
	HostsUp      *int       `json:"hosts_up,omitempty" db:"-"`
	OpenPorts    *int       `json:"open_ports,omitempty" db:"-"`
	PortsScanned *string    `json:"ports_scanned,omitempty" db:"-"`
	// NmapVersion is the version of the nmap that ran the scan, recorded in
	// its stats; nil for a scan that has not finished or that predates the
	// recording.
	NmapVersion *string `json:"nmap_version,omitempty" db:"-"`
	// SkippedTargets are the targets skipped while scanning the
	// others, recorded in the scan's stats up to a limit; SkippedTargetCount
	// counts all of them.
	SkippedTargets     []SkippedTarget `json:"skipped_targets,omitempty" db:"-"`
	SkippedTargetCount int             `json:"skipped_target_count,omitempty" db:"-"`
	// TargetHostIDs preserves the selected owners of individual IP targets.
	TargetHostIDs map[string]uuid.UUID `json:"-" db:"-"`
	// RunOptions holds the scan's profile settings and one-run exclusions.
	// ListScans, GetHostScans and GetScan fill it; nil means the scan has none.
	RunOptions *ScanRunOptions `json:"-" db:"-"`
}

// DurationMs returns the milliseconds between start and end, or nil while
// either is unset or end precedes start.
func DurationMs(start, end *time.Time) *int64 {
	if start == nil || end == nil || end.Before(*start) {
		return nil
	}
	ms := end.Sub(*start).Milliseconds()
	return &ms
}

// ScanRunOptions holds profile tuning and one-run exclusions at creation.
type ScanRunOptions struct {
	SmartRunID     *uuid.UUID `json:"smart_run_id,omitempty"`
	SmartRunStage  string     `json:"smart_run_stage,omitempty"`
	SmartRunPlugin string     `json:"smart_run_plugin,omitempty"`
	// ExcludedIPs snapshots the slow targets to skip, including inside CIDRs.
	ExcludedIPs []string `json:"excluded_ips,omitempty"`
	// Timing is the nmap timing template name (paranoid … insane).
	Timing string `json:"timing,omitempty"`
	// Scripts are NSE script names or categories passed to --script.
	Scripts []string `json:"scripts,omitempty"`
	// ServiceDetection adds -sV.
	ServiceDetection bool `json:"service_detection,omitempty"`
	// DefaultScripts adds -sC.
	DefaultScripts bool `json:"script_scan,omitempty"`
	// MaxRetries caps port-probe retransmissions; nil leaves nmap's default.
	MaxRetries *int `json:"max_retries,omitempty"`
	// MaxRatePPS caps packets per second; 0 means no cap.
	MaxRatePPS int `json:"max_rate_pps,omitempty"`
	// UDPScan adds -sU alongside the scan type (profile option udp_scan).
	UDPScan bool `json:"udp_scan,omitempty"`
	// HostTimeout limits each host independently of the scan deadline.
	HostTimeout time.Duration `json:"host_timeout,omitempty"`
	// ScanDelay is a Go duration string for --scan-delay; empty means none.
	ScanDelay string `json:"scan_delay,omitempty"`
	// ProbeIdentitySNMP queries SNMP directly for an identity scan's single IP.
	ProbeIdentitySNMP bool `json:"probe_identity_snmp,omitempty"`
	// ExplicitIdentityRefresh records the per-host Refresh identity now action.
	ExplicitIdentityRefresh bool `json:"explicit_identity_refresh,omitempty"`
}

// IsZero reports whether o carries no settings.
func (o *ScanRunOptions) IsZero() bool {
	return o.SmartRunID == nil && o.Timing == "" && len(o.Scripts) == 0 && !o.ServiceDetection &&
		!o.DefaultScripts && !o.UDPScan &&
		o.MaxRetries == nil && o.MaxRatePPS == 0 && o.ScanDelay == "" && o.HostTimeout == 0 &&
		len(o.ExcludedIPs) == 0 && !o.ProbeIdentitySNMP && !o.ExplicitIdentityRefresh
}

// ScanFilters represents filters for listing scans.
type ScanFilters struct {
	Status    string
	ScanType  string
	ProfileID *string
	// Source restricts the list to scans started by one ScanSource*.
	Source string
	// HideAutomatic leaves out scans queued by smart scan or a schedule,
	// keeping those started through the API.
	HideAutomatic bool
	// Unresolved restricts the list to scans that failed in the last 24 hours,
	// leaving out those a user stopped or canceled and those that a later
	// completed scan of the same targets made up for.
	Unresolved bool
	// Stopped, when set, keeps only the scans stopped on request (true) or
	// leaves them out (false). See Scan.Stopped.
	Stopped *bool
	// Search matches a scan's name or targets, case-insensitively.
	Search    string
	SortBy    string // column to sort by
	SortOrder string // "asc" or "desc"
}

// ScanResult represents a scan result entry.
type ScanResult struct {
	ID             uuid.UUID `json:"id" db:"id"`
	ScanID         uuid.UUID `json:"scan_id" db:"scan_id"`
	HostID         uuid.UUID `json:"host_id" db:"host_id"`
	HostIP         string    `json:"host_ip" db:"host_ip"`
	Port           int       `json:"port" db:"port"`
	Protocol       string    `json:"protocol" db:"protocol"`
	State          string    `json:"state" db:"state"`
	Service        string    `json:"service" db:"service"`
	ScannedAt      time.Time `json:"scanned_at" db:"scanned_at"`
	OSName         string    `json:"os_name,omitempty" db:"os_name"`
	OSFamily       string    `json:"os_family,omitempty" db:"os_family"`
	OSVersion      string    `json:"os_version,omitempty" db:"os_version"`
	OSConfidence   *int      `json:"os_confidence,omitempty" db:"os_confidence"`
	ScanDurationMs *int      `json:"scan_duration_ms,omitempty" db:"scan_duration_ms"`
}

// ScanSummary represents aggregated scan statistics.
type ScanSummary struct {
	ScanID        uuid.UUID `json:"scan_id"`
	TotalHosts    int       `json:"total_hosts"`
	TotalPorts    int       `json:"total_ports"`
	OpenPorts     int       `json:"open_ports"`
	ClosedPorts   int       `json:"closed_ports"`
	FilteredPorts int       `json:"filtered_ports"`
	Duration      int64     `json:"duration_ms"`
}

// Diff status constants for ScanDiffEntry.
const (
	DiffStatusNew       = "new"
	DiffStatusClosed    = "closed"
	DiffStatusChanged   = "changed"
	DiffStatusUnchanged = "unchanged"
)

// ScanDiffEntry represents a single port's state in the scan diff.
type ScanDiffEntry struct {
	Port           int     `json:"port"`
	Protocol       string  `json:"protocol"`
	State          string  `json:"state"`
	ServiceName    *string `json:"service_name,omitempty"`
	ServiceVersion *string `json:"service_version,omitempty"`
	// Status is "new" | "closed" | "changed" | "unchanged"
	Status string `json:"status" enums:"new,closed,changed,unchanged"`
	// Previous values — only set when Status == "changed" or Status == "closed"
	PrevState          *string `json:"prev_state,omitempty"`
	PrevServiceName    *string `json:"prev_service_name,omitempty"`
	PrevServiceVersion *string `json:"prev_service_version,omitempty"`
}

// ScanDiff is the result of comparing two scans of the same host.
type ScanDiff struct {
	ScanAID uuid.UUID       `json:"scan_a_id"`
	ScanBID uuid.UUID       `json:"scan_b_id"`
	HostID  uuid.UUID       `json:"host_id"`
	Ports   []ScanDiffEntry `json:"ports"`
	// OS change between scans
	OSChanged  bool    `json:"os_changed"`
	PrevOSName *string `json:"prev_os_name,omitempty"`
	CurrOSName *string `json:"curr_os_name,omitempty"`
	// Summary counts
	NewCount       int `json:"new_count"`
	ClosedCount    int `json:"closed_count"`
	ChangedCount   int `json:"changed_count"`
	UnchangedCount int `json:"unchanged_count"`
}

// ScanActivityDay holds per-status scan counts for one UTC calendar day.
type ScanActivityDay struct {
	Date      string `json:"date"` // YYYY-MM-DD, UTC
	Completed int    `json:"completed"`
	Failed    int    `json:"failed"`
	Running   int    `json:"running"` // running or pending
}

// networkTargetedByJobSQL is the condition, on a networks row, that scan job
// $1 was a scan of the network itself: the job is linked to the network and
// either a scheduled scan started it, or its CIDR (or the bare address of a
// single-host network) is among the job's scan_targets. A scheduled scan of a
// network runs one job per host, each linked to the network, so each of them
// is part of scanning it. An ad-hoc scan of one host inside the network is
// linked to the network but does not match.
const networkTargetedByJobSQL = `
	networks.id = (SELECT j.network_id FROM scan_jobs j WHERE j.id = $1)
	AND (
		EXISTS (SELECT 1 FROM scan_jobs j WHERE j.id = $1 AND j.source = '` + ScanSourceScheduled + `')
		OR EXISTS (
			SELECT 1
			FROM scan_jobs j,
			     jsonb_array_elements_text(COALESCE(j.execution_details->'scan_targets', '[]'::jsonb)) AS t
			WHERE j.id = $1
			  AND (t = networks.cidr::text
			       OR (t = host(networks.cidr)
			           AND masklen(networks.cidr) = CASE family(networks.cidr) WHEN 4 THEN 32 ELSE 128 END))
		)
	)`

// StampNetworkLastScan sets last_scan on the network scan job id scanned (see
// networkTargetedByJobSQL). It does nothing for a job with no network, or an
// ad-hoc job that scanned only some hosts of its network.
func (r *ScanJobRepository) StampNetworkLastScan(ctx context.Context, id uuid.UUID) error {
	if _, err := r.db.ExecContext(ctx,
		`UPDATE networks SET last_scan = NOW() WHERE `+networkTargetedByJobSQL, id); err != nil {
		return sanitizeDBError("stamp network last_scan", err)
	}
	return nil
}
