// Package services provides business logic for Scanorama operations.
// This file implements scan management, including input validation, profile
// verification, and enriched state-transition methods.
package services

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/scanning"
)

// -- Validation constants --

// MaxScanNameLength is the maximum allowed length for a scan name.
const MaxScanNameLength = 100

// MaxTargetLength is the maximum allowed length for a single target string.
const MaxTargetLength = 200

// MaxTargetCount is the maximum number of targets allowed per scan.
const MaxTargetCount = 100

// AllTargetsExcludedMessage rejects a scan whose targets are all covered by
// network exclusions. The CLI matches it to skip such a batch of hosts.
const AllTargetsExcludedMessage = "every target is covered by a network exclusion; there is nothing to scan"

// MaxScanAddresses caps how many addresses one CIDR or octet range target, and
// all targets of one scan together, may cover. It is 65,536: an IPv4 /16, the largest
// network discovery accepts (maxNetworkSizeBits in internal/discovery).
// An IP address or hostname counts as one address.
const MaxScanAddresses = 1 << scanning.MaxTargetHostBits

// maxScanAddressBits is log2(MaxScanAddresses): the most host bits a CIDR
// target may have.
const maxScanAddressBits = scanning.MaxTargetHostBits

const (
	scanTypeConnect       = "connect"
	scanTypeSYN           = "syn"
	scanTypeACK           = "ack"
	scanTypeUDP           = "udp"
	scanTypeAggressive    = "aggressive"
	scanTypeComprehensive = "comprehensive"
)

// hostnameLabel matches a single DNS label: 1–63 chars, alphanumeric plus
// interior hyphens, not starting or ending with a hyphen (RFC 1123).
var hostnameLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?$`)

// numericLabel matches a number or a numeric range. nmap expands four of them
// joined by dots as an octet range, so they never form a hostname.
var numericLabel = regexp.MustCompile(`^\d+(-\d+)?$`)

// IsValidScanTarget reports whether s is an acceptable scan target:
// a plain IP address, a CIDR range, an nmap octet range such as
// 192.0.2.10-20, or an RFC 1123 hostname.
func IsValidScanTarget(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	if _, _, err := net.ParseCIDR(s); err == nil {
		return true
	}
	if db.OctetRangeSize(s) > 0 {
		return true
	}
	// Hostname: dot-separated labels, total length ≤ 253.
	s = strings.TrimRight(s, ".") // strip optional trailing dot
	if s == "" || len(s) > 253 {
		return false
	}
	numeric := true
	for _, label := range strings.Split(s, ".") {
		if !hostnameLabel.MatchString(label) {
			return false
		}
		numeric = numeric && numericLabel.MatchString(label)
	}
	return !numeric
}

// leadingZeros matches the zeros in front of a number.
var leadingZeros = regexp.MustCompile(`\b0+(\d)`)

// CanonicalTargets returns targets with the leading zeros removed from IPv4
// addresses and octet ranges, so that everything that reads the stored
// targets recognizes them.
func CanonicalTargets(targets []string) []string {
	out := make([]string, len(targets))
	for i, target := range targets {
		if db.OctetRangeSize(target) > 0 {
			target = leadingZeros.ReplaceAllString(target, "$1")
		}
		out[i] = target
	}
	return out
}

// validScanTypes lists the scan-type values accepted by the service layer.
var validScanTypes = map[string]bool{
	scanTypeConnect:       true,
	scanTypeSYN:           true,
	scanTypeACK:           true,
	scanTypeUDP:           true,
	scanTypeAggressive:    true,
	scanTypeComprehensive: true,
}

// -- Repository interface --

// scanRepository is the DB-facing interface consumed by ScanService.
type scanRepository interface {
	ListScans(ctx context.Context, filters db.ScanFilters, offset, limit int) ([]*db.Scan, int64, error)
	ListScanRows(ctx context.Context, filters *db.ScanRowFilters, offset, limit int) ([]*db.ScanRow, int64, error)
	ListScanRowSteps(ctx context.Context, filters *db.ScanRowFilters, offset, limit int) ([]*db.Scan, int64, error)
	CreateScan(ctx context.Context, input db.CreateScanInput) (*db.Scan, error)
	GetScan(ctx context.Context, id uuid.UUID) (*db.Scan, error)
	UpdateScan(ctx context.Context, id uuid.UUID, input db.UpdateScanInput) (*db.Scan, error)
	DeleteScan(ctx context.Context, id uuid.UUID) error
	StartScan(ctx context.Context, id uuid.UUID) error
	StopScan(ctx context.Context, id uuid.UUID, errMsg ...string) error
	CompleteScan(ctx context.Context, id uuid.UUID) error
	GetScanResults(
		ctx context.Context, scanID uuid.UUID, offset, limit int, state string,
	) ([]*db.ScanResult, int64, error)
	GetAllScanResults(ctx context.Context, scanID uuid.UUID) ([]*db.ScanResult, error)
	GetScanSummary(ctx context.Context, scanID uuid.UUID) (*db.ScanSummary, error)
	GetProfile(ctx context.Context, id string) (*db.ScanProfile, error)
	GetScanActivity(ctx context.Context, since time.Time) ([]db.ScanActivityDay, error)
}

// -- Service --

// ScanService provides business logic for scan lifecycle operations.
type ScanService struct {
	repo   scanRepository
	logger *slog.Logger
	// exclusionsFn returns the network exclusions that apply to targets;
	// nil (a mock repository) checks none.
	exclusionsFn  func(ctx context.Context, targets []string) (db.ExclusionList, error)
	slowTargetIPs func(context.Context, []string) ([]string, error)
	// runs cancels the run of a stopped scan; nil when scans do not run in
	// this process.
	runs ScanRunCanceller
	// importScan creates the job of an imported scan; nil without a database.
	importScan scanImporter
	// importSnapshot marks the inventory before a scan elsewhere; nil without a database.
	importSnapshot func(ctx context.Context) (string, error)
	// importsInFlight counts imported scans whose results are being stored.
	importsInFlight sync.WaitGroup
	// stopImports is closed, once, to stop the storing of imported scans.
	stopImports     chan struct{}
	stopImportsOnce sync.Once
}

// ScanRunCanceller cancels the run of a scan that is executing, killing its
// nmap, and waits for the run to end or ctx to be done. It reports whether
// the scan had a run.
type ScanRunCanceller interface {
	CancelRun(ctx context.Context, id uuid.UUID) bool
}

// stopRunTimeout bounds how long StopScan waits for a stopped scan's run to
// end. nmap has up to 5 s to exit once killed (nmapexec's WaitDelay); the
// bound stays well under the API's default 10 s write timeout, so the stop's
// response is still delivered when the run is slow to end.
const stopRunTimeout = 7 * time.Second

// WithRunCanceller makes StopScan cancel a running scan's run, so stopping
// a scan kills its nmap and stores no further results.
func (s *ScanService) WithRunCanceller(c ScanRunCanceller) *ScanService {
	s.runs = c
	return s
}

// NewScanService creates a new ScanService backed by the given repository.
func NewScanService(repo scanRepository, logger *slog.Logger) *ScanService {
	s := &ScanService{
		repo:        repo,
		logger:      logger,
		stopImports: make(chan struct{}),
	}
	if database := s.database(); database != nil {
		s.exclusionsFn = db.NewNetworkRepository(database).ApplicableExclusions
		s.slowTargetIPs = db.NewHostRepository(database).SlowTargetIPs
		s.importScan = databaseImporter(database)
		s.importSnapshot = db.NewHostRepository(database).ScanSnapshot
	}
	return s
}

// database returns the repository's *db.DB connection, or nil when the
// repository is not a concrete *db.ScanRepository (e.g. a mock in tests).
func (s *ScanService) database() *db.DB {
	if repo, ok := s.repo.(*db.ScanRepository); ok {
		return repo.DB()
	}
	return nil
}

// ListScans retrieves scans with optional filtering and pagination.
func (s *ScanService) ListScans(
	ctx context.Context,
	filters db.ScanFilters,
	offset, limit int,
) ([]*db.Scan, int64, error) {
	return s.repo.ListScans(ctx, filters, offset, limit)
}

// ListScanRows lists scans with the steps of one Smart Scan as one row.
func (s *ScanService) ListScanRows(
	ctx context.Context, filters *db.ScanRowFilters, offset, limit int,
) ([]*db.ScanRow, int64, error) {
	return s.repo.ListScanRows(ctx, filters, offset, limit)
}

// ListScanRowSteps lists the single scans behind the rows of ListScanRows.
func (s *ScanService) ListScanRowSteps(
	ctx context.Context, filters *db.ScanRowFilters, offset, limit int,
) ([]*db.Scan, int64, error) {
	return s.repo.ListScanRowSteps(ctx, filters, offset, limit)
}

// CreateScan creates a scan. When input.ProfileID names a profile, the
// profile fills in what the input leaves out: scan type, ports, and OS
// detection unless OSDetectionSet. Its timing, scripts and nmap options are
// snapshotted onto the scan as run options. A profile with no ports leaves
// ports empty, which runs nmap's default top 1000 TCP ports.
//
// An unknown profile returns a CodeNotFound error; invalid input returns
// CodeValidation.
func (s *ScanService) CreateScan(ctx context.Context, input db.CreateScanInput) (*db.Scan, error) {
	if input.ProfileID != nil && *input.ProfileID != "" {
		profile, err := s.repo.GetProfile(ctx, *input.ProfileID)
		if err != nil {
			if errors.IsNotFound(err) {
				return nil, errors.NewScanError(
					errors.CodeNotFound,
					fmt.Sprintf("profile %q not found", *input.ProfileID),
				)
			}
			return nil, fmt.Errorf("failed to verify profile: %w", err)
		}
		input = applyProfileDefaults(input, profile)
	}

	if err := validateScanInput(input); err != nil {
		return nil, err
	}
	input.Targets = CanonicalTargets(input.Targets)
	for ip, id := range input.TargetHostIDs {
		if net.ParseIP(ip) == nil || id == uuid.Nil || !slices.Contains(input.Targets, ip) {
			return nil, errors.NewScanError(errors.CodeValidation,
				"target_host_ids must map target IP addresses to host IDs")
		}
	}
	if input.ExcludeSlow {
		if err := s.excludeSlowTargets(ctx, &input); err != nil {
			return nil, err
		}
	}
	if err := s.rejectExcludedTargets(ctx, input.Targets); err != nil {
		return nil, err
	}

	return s.repo.CreateScan(ctx, input)
}

// excludeSlowTargets removes explicit slow targets from the stored list.
// Keep the IPs in this job's run options too, so a CIDR or hostname can't
// put an excluded address back in scope when the job runs.
func (s *ScanService) excludeSlowTargets(ctx context.Context, input *db.CreateScanInput) error {
	if s.slowTargetIPs == nil {
		return fmt.Errorf("slow target lookup unavailable")
	}
	ips, err := s.slowTargetIPs(ctx, input.Targets)
	if err != nil {
		return fmt.Errorf("look up slow targets: %w", err)
	}
	if len(ips) == 0 {
		return nil
	}
	excluded := db.ParseExclusionList(ips)
	kept := make([]string, 0, len(input.Targets))
	for _, target := range input.Targets {
		if !excluded.CoversTarget(target) {
			kept = append(kept, target)
		}
	}
	if len(kept) == 0 {
		return errors.NewScanError(errors.CodeValidation, "every target is excluded as slow")
	}
	input.Targets = kept
	var opts db.ScanRunOptions
	if input.RunOptions != nil {
		opts = *input.RunOptions
	}
	opts.ExcludedIPs = ips
	input.RunOptions = &opts
	return nil
}

// rejectExcludedTargets returns a validation error when network exclusions
// cover every target, so the scan would have nothing to probe. Targets that
// are only partly excluded are allowed: the scan skips the excluded part.
func (s *ScanService) rejectExcludedTargets(ctx context.Context, targets []string) error {
	if s.exclusionsFn == nil || len(targets) == 0 {
		return nil
	}
	excluded, err := s.exclusionsFn(ctx, targets)
	if err != nil {
		return fmt.Errorf("failed to load exclusions: %w", err)
	}
	for _, target := range targets {
		if !excluded.CoversTarget(target) {
			return nil
		}
	}
	return errors.NewScanError(errors.CodeValidation, AllTargetsExcludedMessage)
}

// GetScan retrieves a single scan by its ID.
func (s *ScanService) GetScan(ctx context.Context, id uuid.UUID) (*db.Scan, error) {
	return s.repo.GetScan(ctx, id)
}

// UpdateScan applies the given mutations to an existing scan. The fields it
// sets are validated as on create; invalid input returns CodeValidation.
func (s *ScanService) UpdateScan(
	ctx context.Context,
	id uuid.UUID,
	input db.UpdateScanInput,
) (*db.Scan, error) {
	if err := validateScanUpdate(input); err != nil {
		return nil, err
	}
	if (input.ScanType == nil) != (input.Ports == nil) {
		stored, err := s.repo.GetScan(ctx, id)
		if err != nil {
			return nil, err
		}
		scanType, ports := stored.ScanType, stored.Ports
		if input.ScanType != nil {
			scanType = *input.ScanType
		}
		if input.Ports != nil {
			ports = *input.Ports
		}
		if err := scanning.ValidatePortSpecForScan(scanType, ports); err != nil {
			return nil, err
		}
	}
	return s.repo.UpdateScan(ctx, id, input)
}

// DeleteScan removes a scan record by ID.
func (s *ScanService) DeleteScan(ctx context.Context, id uuid.UUID) error {
	return s.repo.DeleteScan(ctx, id)
}

// StopScan halts a running scan, optionally recording an error message.
// The scan is marked failed first, so its run, once cancelled, keeps the stop
// reason and counts as stopped; then its run is cancelled, and StopScan
// waits (up to stopRunTimeout) for it to end, so the scan can be deleted
// right after without racing its nmap.
func (s *ScanService) StopScan(ctx context.Context, id uuid.UUID, errMsg ...string) error {
	if err := s.repo.StopScan(ctx, id, errMsg...); err != nil {
		return err
	}
	if s.runs != nil {
		waitCtx, cancel := context.WithTimeout(ctx, stopRunTimeout)
		defer cancel()
		s.runs.CancelRun(waitCtx, id)
	}
	return nil
}

// CompleteScan marks a scan as successfully completed.
func (s *ScanService) CompleteScan(ctx context.Context, id uuid.UUID) error {
	return s.repo.CompleteScan(ctx, id)
}

// GetScanResults retrieves paginated port-scan results for a given scan.
func (s *ScanService) GetScanResults(
	ctx context.Context,
	scanID uuid.UUID,
	offset, limit int,
	state string,
) ([]*db.ScanResult, int64, error) {
	return s.repo.GetScanResults(ctx, scanID, offset, limit, state)
}

// GetScanSummary retrieves aggregated statistics for a given scan.
func (s *ScanService) GetScanSummary(ctx context.Context, scanID uuid.UUID) (*db.ScanSummary, error) {
	return s.repo.GetScanSummary(ctx, scanID)
}

// GetProfile retrieves a scan profile by its string ID.
func (s *ScanService) GetProfile(ctx context.Context, id string) (*db.ScanProfile, error) {
	return s.repo.GetProfile(ctx, id)
}

// portKey is used to index port scan results by (port, protocol).
type portKey struct {
	port     int
	protocol string
}

// diffStatusOrder maps a diff status to a sort priority (lower = first).
var diffStatusOrder = map[string]int{
	db.DiffStatusNew:       0,
	db.DiffStatusClosed:    1,
	db.DiffStatusChanged:   2,
	db.DiffStatusUnchanged: 3,
}

// GetScanDiff computes the diff between two scans of the same host.
// It returns all ports classified as new, closed, changed, or unchanged.
func (s *ScanService) GetScanDiff(ctx context.Context, scanAID, scanBID, hostID uuid.UUID) (*db.ScanDiff, error) {
	byHostA, emptyA, err := s.diffResultsByHost(ctx, scanAID)
	if err != nil {
		return nil, fmt.Errorf("get scan A results: %w", err)
	}
	byHostB, emptyB, err := s.diffResultsByHost(ctx, scanBID)
	if err != nil {
		return nil, fmt.Errorf("get scan B results: %w", err)
	}

	hostID, err = diffHost(byHostA, byHostB, hostID)
	if err != nil {
		return nil, err
	}
	resultsA, resultsB := byHostA[hostID], byHostB[hostID]
	if targetsExcludeDiffHost(emptyA, resultsB) || targetsExcludeDiffHost(emptyB, resultsA) {
		return nil, errors.NewScanError(errors.CodeValidation, "scans belong to different hosts")
	}
	indexA, indexB := indexResults(resultsA), indexResults(resultsB)

	diff := &db.ScanDiff{
		ScanAID: scanAID,
		ScanBID: scanBID,
		HostID:  hostID,
		Ports:   make([]db.ScanDiffEntry, 0),
	}

	// Ports present in scan B.
	for key, b := range indexB {
		entry := buildDiffEntry(b, indexA[key])
		diff.Ports = append(diff.Ports, entry)
		incrementCount(diff, entry.Status)
	}

	// Ports present only in scan A → closed.
	for key, a := range indexA {
		if _, inB := indexB[key]; !inB {
			svcName := ptrString(a.Service)
			entry := db.ScanDiffEntry{
				Port:               a.Port,
				Protocol:           a.Protocol,
				State:              a.State,
				ServiceName:        nil,
				ServiceVersion:     nil,
				Status:             db.DiffStatusClosed,
				PrevState:          ptrString(a.State),
				PrevServiceName:    svcName,
				PrevServiceVersion: nil,
			}
			diff.Ports = append(diff.Ports, entry)
			diff.ClosedCount++
		}
	}

	// Sort: new → closed → changed → unchanged, then by port number.
	sortDiffEntries(diff.Ports)

	// OS diff: compare OS from first result in each scan.
	diff.OSChanged, diff.PrevOSName, diff.CurrOSName = computeOSDiff(resultsA, resultsB)

	return diff, nil
}

// diffResultsByHost verifies the scan exists even when it has no port rows.
func (s *ScanService) diffResultsByHost(
	ctx context.Context, id uuid.UUID,
) (map[uuid.UUID][]*db.ScanResult, *db.Scan, error) {
	results, err := s.repo.GetAllScanResults(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if len(results) == 0 {
		scan, err := s.repo.GetScan(ctx, id)
		return nil, scan, err
	}
	groups := make(map[uuid.UUID][]*db.ScanResult)
	for _, result := range results {
		groups[result.HostID] = append(groups[result.HostID], result)
	}
	return groups, nil, nil
}

// targetsExcludeDiffHost checks the targets of an empty scan when they are all
// known addresses or CIDRs. Names might have resolved to the host at scan time.
func targetsExcludeDiffHost(scan *db.Scan, results []*db.ScanResult) bool {
	if scan == nil || len(scan.Targets) == 0 || len(results) == 0 {
		return false
	}
	ip := net.ParseIP(results[0].HostIP)
	if ip == nil {
		return false
	}
	for _, target := range scan.Targets {
		if addr := net.ParseIP(target); addr != nil {
			if addr.Equal(ip) {
				return false
			}
			continue
		}
		_, network, err := net.ParseCIDR(target)
		if err != nil || network.Contains(ip) {
			return false
		}
	}
	return true
}

// diffHost selects a host with results in both scans. An empty scan can still
// be compared, using the explicitly requested or only available host.
func diffHost(a, b map[uuid.UUID][]*db.ScanResult, requested uuid.UUID) (uuid.UUID, error) {
	if requested != uuid.Nil {
		if (len(a) > 0 && len(a[requested]) == 0) || (len(b) > 0 && len(b[requested]) == 0) {
			return uuid.Nil, errors.NewScanError(errors.CodeValidation,
				"selected host has no results in one of the scans")
		}
		return requested, nil
	}
	if len(a) == 0 {
		a, b = b, a
	}
	var hostID uuid.UUID
	for id := range a {
		if len(b) > 0 && len(b[id]) == 0 {
			continue
		}
		if hostID != uuid.Nil {
			return uuid.Nil, errors.NewScanError(errors.CodeValidation,
				"multiple hosts match. Compare from a host's Scan History or specify host_id")
		}
		hostID = id
	}
	if hostID == uuid.Nil && len(a) > 0 {
		return uuid.Nil, errors.NewScanError(errors.CodeValidation, "scans belong to different hosts")
	}
	return hostID, nil
}

// indexResults builds a map from (port, protocol) → *ScanResult.
func indexResults(results []*db.ScanResult) map[portKey]*db.ScanResult {
	idx := make(map[portKey]*db.ScanResult, len(results))
	for _, r := range results {
		idx[portKey{r.Port, r.Protocol}] = r
	}
	return idx
}

// ptrString returns a non-nil pointer to s, or nil when s is empty.
func ptrString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// buildDiffEntry constructs a ScanDiffEntry comparing b (current) against a (previous).
// a may be nil when the port is new.
func buildDiffEntry(b, a *db.ScanResult) db.ScanDiffEntry {
	entry := db.ScanDiffEntry{
		Port:        b.Port,
		Protocol:    b.Protocol,
		State:       b.State,
		ServiceName: ptrString(b.Service),
	}

	if a == nil {
		entry.Status = db.DiffStatusNew
		return entry
	}

	// Compare state and service.
	if a.State != b.State || a.Service != b.Service {
		entry.Status = db.DiffStatusChanged
		entry.PrevState = ptrString(a.State)
		entry.PrevServiceName = ptrString(a.Service)
	} else {
		entry.Status = db.DiffStatusUnchanged
	}
	return entry
}

// incrementCount updates the appropriate counter on diff.
func incrementCount(diff *db.ScanDiff, status string) {
	switch status {
	case db.DiffStatusNew:
		diff.NewCount++
	case db.DiffStatusClosed:
		diff.ClosedCount++
	case db.DiffStatusChanged:
		diff.ChangedCount++
	case db.DiffStatusUnchanged:
		diff.UnchangedCount++
	}
}

// sortDiffEntries sorts entries by status priority then port number.
func sortDiffEntries(entries []db.ScanDiffEntry) {
	n := len(entries)
	for i := 1; i < n; i++ {
		for j := i; j > 0; j-- {
			a, b := entries[j-1], entries[j]
			aOrd := diffStatusOrder[a.Status]
			bOrd := diffStatusOrder[b.Status]
			if aOrd > bOrd || (aOrd == bOrd && a.Port > b.Port) {
				entries[j-1], entries[j] = entries[j], entries[j-1]
			} else {
				break
			}
		}
	}
}

// computeOSDiff compares the OS observed in two scan result sets.
func computeOSDiff(resultsA, resultsB []*db.ScanResult) (changed bool, prevOS, currOS *string) {
	prevName := ""
	currName := ""
	if len(resultsA) > 0 {
		prevName = resultsA[0].OSName
	}
	if len(resultsB) > 0 {
		currName = resultsB[0].OSName
	}
	if prevName == currName {
		return false, nil, nil
	}
	return true, ptrString(prevName), ptrString(currName)
}

// -- Input validation --

// validateScanInput checks all fields of a CreateScanInput before the record
// is persisted. Returns a *errors.ScanError with CodeValidation on failure.
func validateScanInput(input db.CreateScanInput) error {
	if err := validateScanNameAndTargets(input.Name, input.Targets); err != nil {
		return err
	}

	if !validScanTypes[input.ScanType] {
		return errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("invalid scan type: %s", input.ScanType))
	}

	if input.Ports == "" {
		// A profile without ports runs nmap's default port set.
		if hasProfile(input) {
			return nil
		}
		return errors.NewScanError(errors.CodeValidation, "ports is required")
	}
	if err := ParsePortSpec(input.Ports); err != nil {
		return errors.NewScanError(errors.CodeValidation, err.Error())
	}

	return scanning.ValidatePortSpecForScan(input.ScanType, input.Ports)
}

// validateScanNameAndTargets checks a scan's name and its targets: their
// number, length and format, and how many addresses they cover. Returns a
// *errors.ScanError with CodeValidation on failure.
func validateScanNameAndTargets(name string, targets []string) error {
	if name == "" {
		return errors.NewScanError(errors.CodeValidation, "scan name is required")
	}
	if utf8.RuneCountInString(name) > MaxScanNameLength {
		return errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("scan name too long (max %d characters)", MaxScanNameLength))
	}

	if len(targets) == 0 {
		return errors.NewScanError(errors.CodeValidation, "at least one target is required")
	}
	if len(targets) > MaxTargetCount {
		return errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("too many targets (max %d)", MaxTargetCount))
	}

	for i, target := range targets {
		if err := nmapexec.RejectZoneID(target); err != nil {
			return errors.NewScanError(errors.CodeValidation, err.Error())
		}
		if target == "" {
			return errors.NewScanError(errors.CodeValidation,
				fmt.Sprintf("target %d is empty", i+1))
		}
		if utf8.RuneCountInString(target) > MaxTargetLength {
			return errors.NewScanError(errors.CodeValidation,
				fmt.Sprintf("target %d too long (max %d characters)", i+1, MaxTargetLength))
		}
		if !IsValidScanTarget(target) {
			return errors.NewScanError(errors.CodeValidation,
				fmt.Sprintf("target %d: %q is not a valid IP address, octet range, CIDR, or hostname", i+1, target))
		}
	}

	if err := ValidateTargetAddressCount(targets); err != nil {
		return errors.NewScanError(errors.CodeValidation, err.Error())
	}
	return nil
}

// ValidateTargetAddressCount rejects a CIDR or octet range target covering more
// than MaxScanAddresses addresses, and targets that together cover more than
// MaxScanAddresses. Targets are assumed to be syntactically valid; an IP
// address or hostname counts as one address.
func ValidateTargetAddressCount(targets []string) error {
	total := 0
	for i, target := range targets {
		if err := nmapexec.RejectZoneID(target); err != nil {
			return err
		}
		count := TargetAddressCount(target)
		if count > MaxScanAddresses {
			return fmt.Errorf("target %d: %q is too large (max %d addresses: IPv4 /%d or IPv6 /%d)",
				i+1, target, MaxScanAddresses, net.IPv4len*8-maxScanAddressBits, net.IPv6len*8-maxScanAddressBits)
		}
		total += count
		if total > MaxScanAddresses {
			return fmt.Errorf("targets cover more than %d addresses in total", MaxScanAddresses)
		}
	}
	return nil
}

// TargetAddressCount counts a single target, up to one above the scan limit.
func TargetAddressCount(target string) int {
	if _, ipnet, err := net.ParseCIDR(target); err == nil {
		ones, bits := ipnet.Mask.Size()
		hostBits := bits - ones
		if hostBits > maxScanAddressBits {
			return MaxScanAddresses + 1
		}
		return 1 << hostBits
	}
	if count := db.OctetRangeSize(target); count > 0 {
		return min(count, MaxScanAddresses+1)
	}
	return 1
}

// validateScanUpdate checks the fields an UpdateScanInput sets, with the
// rules validateScanInput applies on create. Returns a *errors.ScanError with
// CodeValidation on failure.
func validateScanUpdate(input db.UpdateScanInput) error {
	if err := ValidateTargetAddressCount(input.Targets); err != nil {
		return errors.NewScanError(errors.CodeValidation, err.Error())
	}
	if input.Name != nil {
		if *input.Name == "" {
			return errors.NewScanError(errors.CodeValidation, "scan name is required")
		}
		if utf8.RuneCountInString(*input.Name) > MaxScanNameLength {
			return errors.NewScanError(errors.CodeValidation,
				fmt.Sprintf("scan name too long (max %d characters)", MaxScanNameLength))
		}
	}
	if input.ScanType != nil && !validScanTypes[*input.ScanType] {
		return errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("invalid scan type: %s", *input.ScanType))
	}
	if input.Ports != nil {
		if err := ParsePortSpec(*input.Ports); err != nil {
			return errors.NewScanError(errors.CodeValidation, err.Error())
		}
	}
	if input.ScanType != nil && input.Ports != nil {
		return scanning.ValidatePortSpecForScan(*input.ScanType, *input.Ports)
	}
	return nil
}

// -- Port-spec parsing (exported so handlers and tests can reuse) --

// ParsePortSpec validates a port specification string.
// The spec is comma-separated with optional T:/U: protocol prefixes and
// optional hyphenated ranges (e.g. "T:80,U:53,1024-9999").
// Every individual port value must be in the range 1-65535.
// An empty entry is rejected, except the one a single trailing comma leaves.
func ParsePortSpec(ports string) error {
	if err := scanning.CheckPortEntries(ports); err != nil {
		return err
	}
	for _, token := range strings.Split(ports, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if err := parsePortToken(token); err != nil {
			return err
		}
	}
	return nil
}

// parsePortToken validates a single port token (after comma-splitting).
// It strips an optional T:/U: prefix, rejects whitespace, then validates the
// port number or range.
func parsePortToken(token string) error {
	// Strip optional protocol prefix (T: or U:).
	if len(token) >= 2 && (token[0] == 'T' || token[0] == 'U') && token[1] == ':' {
		token = token[2:]
	}
	// Reject tokens containing whitespace (e.g. "80 - 443").
	if strings.ContainsAny(token, " 	") {
		return fmt.Errorf("invalid port spec %q: whitespace not allowed", token)
	}
	// nmap refuses a "+", which strconv.Atoi would take.
	if strings.Contains(token, "+") {
		return fmt.Errorf("invalid port %q: must be a number without a sign", token)
	}
	parts := strings.SplitN(token, "-", 2)
	if len(parts) == 2 {
		return parsePortRange(parts[0], parts[1])
	}
	return validatePortNumber(parts[0])
}

// parsePortRange validates that start and end are valid ports and start <= end.
func parsePortRange(startStr, endStr string) error {
	startNum, err := strconv.Atoi(startStr)
	if err != nil {
		return fmt.Errorf("invalid port %q: must be a number", startStr)
	}
	if startNum < 1 || startNum > 65535 {
		return fmt.Errorf("invalid port %d: must be between 1 and 65535", startNum)
	}
	endNum, err := strconv.Atoi(endStr)
	if err != nil {
		return fmt.Errorf("invalid port %q: must be a number", endStr)
	}
	if endNum < 1 || endNum > 65535 {
		return fmt.Errorf("invalid port %d: must be between 1 and 65535", endNum)
	}
	if startNum > endNum {
		return fmt.Errorf("invalid port range %d-%d: start must be <= end", startNum, endNum)
	}
	return nil
}

// validatePortNumber checks that s is a valid port-number string (1-65535).
func validatePortNumber(s string) error {
	portNum, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("invalid port %q: must be a number", s)
	}
	if portNum < 1 || portNum > 65535 {
		return fmt.Errorf("invalid port %d: must be between 1 and 65535", portNum)
	}
	return nil
}

// Bounds for the scan activity window, in days.
const (
	MinScanActivityDays = 1
	MaxScanActivityDays = 90
)

// GetScanActivity returns per-status scan counts for each of the last days
// UTC calendar days, oldest first and ending today. Days without scans are
// included with zero counts.
func (s *ScanService) GetScanActivity(ctx context.Context, days int) ([]db.ScanActivityDay, error) {
	if days < MinScanActivityDays || days > MaxScanActivityDays {
		return nil, errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("days must be between %d and %d", MinScanActivityDays, MaxScanActivityDays))
	}
	today := time.Now().UTC().Truncate(hoursPerDay * time.Hour)
	since := today.AddDate(0, 0, -(days - 1))

	rows, err := s.repo.GetScanActivity(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("get scan activity: %w", err)
	}
	return fillScanActivityDays(rows, since, days), nil
}

const hoursPerDay = 24

// fillScanActivityDays returns one entry per day starting at since, taking
// counts from rows and zeros for days rows does not mention.
func fillScanActivityDays(rows []db.ScanActivityDay, since time.Time, days int) []db.ScanActivityDay {
	byDate := make(map[string]db.ScanActivityDay, len(rows))
	for _, r := range rows {
		byDate[r.Date] = r
	}
	out := make([]db.ScanActivityDay, 0, days)
	for i := 0; i < days; i++ {
		date := since.AddDate(0, 0, i).Format(time.DateOnly)
		day, ok := byDate[date]
		if !ok {
			day = db.ScanActivityDay{Date: date}
		}
		out = append(out, day)
	}
	return out
}
