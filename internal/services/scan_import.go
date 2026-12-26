package services

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
)

// importStoreTimeout bounds how long an imported scan's results may take to
// store. The request that brought them has returned by then.
const importStoreTimeout = 10 * time.Minute

// importPanicMessage is the failure reason of an imported scan whose
// storing panicked.
const importPanicMessage = "storing the imported results failed unexpectedly"

// ErrScanImportUnavailable is returned by ImportScan on a server that cannot
// store imported scans: one without a database.
var ErrScanImportUnavailable = stderrors.New("scan import is not available")

// ImportScanInput is a scan another machine ran with its own nmap: what it
// scanned, as the scanner describes it, and nmap's XML report.
type ImportScanInput struct {
	// Name is the scan's name; empty names it after its targets.
	Name        string
	Targets     []string
	Ports       string // empty: nmap's default ports
	ScanType    string
	OSDetection bool
	// Report is nmap's XML output (-oX).
	Report []byte
	// Snapshot is what ImportSnapshot gave the scanner before it ran nmap.
	Snapshot string
}

// scanImporter checks a report, and the snapshot its scanner was given, and
// creates the scan job for it. It returns the job's ID and the function that
// stores the results and ends the job.
type scanImporter func(
	ctx context.Context, cfg *scanning.ScanConfig, report []byte, snapshot string,
) (uuid.UUID, func(context.Context) error, error)

// databaseImporter imports into database with scanning.PrepareImport.
func databaseImporter(database *db.DB) scanImporter {
	return func(ctx context.Context, cfg *scanning.ScanConfig, report []byte, snapshot string) (
		uuid.UUID, func(context.Context) error, error,
	) {
		imported, err := scanning.PrepareImport(ctx, database, cfg, report, snapshot)
		if err != nil {
			return uuid.Nil, nil, err
		}
		return imported.JobID, imported.Store, nil
	}
}

// ImportSnapshot returns the mark of this server's inventory that a scanner
// on another machine takes before it runs nmap and sends back with its
// report (ImportScanInput.Snapshot). A server that cannot store imported
// scans returns ErrScanImportUnavailable.
func (s *ScanService) ImportSnapshot(ctx context.Context) (string, error) {
	if s.importSnapshot == nil {
		return "", ErrScanImportUnavailable
	}
	snapshot, err := s.importSnapshot(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to take a scan snapshot: %w", err)
	}
	return snapshot, nil
}

// ImportScan records a scan that another machine ran (scanorama scan
// --local) from nmap's XML report. The scan gets the source "remote".
//
// input.Snapshot must be what ImportSnapshot returned before the scan ran.
// Results for an address that has changed hands since then are left out,
// however long the report took to arrive, and after the results are stored
// this server does not probe the hosts itself (see scanning.PrepareImport).
//
// The report is checked and the scan created before ImportScan returns; the
// scan is then running. Its results are stored in the background, because a
// large report takes longer to store than a request may take, and the scan
// ends completed or failed as one run here does. Hosts an enabled exclusion
// covers are left out.
//
// Invalid input, a missing or foreign snapshot, a report that is not nmap
// XML or one with hosts outside the targets returns CodeValidation; a server that cannot store imported scans
// returns ErrScanImportUnavailable.
func (s *ScanService) ImportScan(ctx context.Context, input ImportScanInput) (*db.Scan, error) {
	if input.Name == "" {
		input.Name = truncateScanName("Remote scan of " + strings.Join(input.Targets, ", "))
	}
	if err := validateImportInput(input); err != nil {
		return nil, err
	}
	if s.importScan == nil {
		return nil, ErrScanImportUnavailable
	}

	cfg := &scanning.ScanConfig{
		Targets:     input.Targets,
		Ports:       input.Ports,
		ScanType:    input.ScanType,
		OSDetection: input.OSDetection,
		Source:      db.ScanSourceRemote,
		Name:        input.Name,
	}
	id, store, err := s.importScan(ctx, cfg, input.Report, input.Snapshot)
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			return nil, err
		}
		return nil, fmt.Errorf("failed to import scan: %w", err)
	}
	// Read the scan before its results change it, so the caller sees it running.
	scan, err := s.repo.GetScan(ctx, id)
	if err != nil {
		// The scan exists and its results are about to be stored: an error
		// here would have the scanner send the same report again.
		s.logger.Warn("Imported scan could not be read back", "scan_id", id, "error", err)
		scan = runningImport(id, cfg)
	}

	s.importsInFlight.Add(1)
	go s.storeImport(id, store)
	return scan, nil
}

// runningImport describes an imported scan from what its scanner sent, for
// when the scan just created cannot be read from the database.
func runningImport(id uuid.UUID, cfg *scanning.ScanConfig) *db.Scan {
	now := time.Now()
	source := cfg.Source
	return &db.Scan{
		ID:        id,
		Name:      cfg.Name,
		Targets:   cfg.Targets,
		ScanType:  cfg.ScanType,
		Ports:     cfg.Ports,
		Status:    db.ScanJobStatusRunning,
		Source:    &source,
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// WaitForImports waits until the imported scans whose results are being
// stored have been stored. When ctx ends first it stops them, so that each
// is marked failed instead of being left running, and returns ctx's error.
// A server calls it while stopping, once it takes no more requests.
func (s *ScanService) WaitForImports(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.importsInFlight.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
	}
	s.stopImportsOnce.Do(func() { close(s.stopImports) })
	<-done
	return ctx.Err()
}

// storeImport stores an imported scan's results. Failures are logged: the
// scan itself is marked failed by store, or here when store panicked.
func (s *ScanService) storeImport(id uuid.UUID, store func(context.Context) error) {
	defer s.importsInFlight.Done()
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		s.logger.Error("Panic while storing an imported scan", "scan_id", id, "panic", r)
		// Nothing else ends the scan: left running, it would stay so until
		// the next start.
		if err := s.repo.StopScan(context.Background(), id, importPanicMessage); err != nil {
			s.logger.Error("Failed to mark an imported scan failed", "scan_id", id, "error", err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), importStoreTimeout)
	defer cancel()
	// WaitForImports closes stopImports when the server stops before the
	// results are stored.
	go func() {
		select {
		case <-s.stopImports:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := store(ctx); err != nil {
		s.logger.Error("Failed to store imported scan results", "scan_id", id, "error", err)
		return
	}
	s.logger.Info("Stored imported scan results", "scan_id", id)
}

// validateImportInput checks what the scanner says about its scan. Ports may
// be empty: the scanner then ran nmap's default ports.
func validateImportInput(input ImportScanInput) error {
	if err := validateScanNameAndTargets(input.Name, input.Targets); err != nil {
		return err
	}
	if !validScanTypes[input.ScanType] {
		return errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("invalid scan type: %s", input.ScanType))
	}
	if input.Ports != "" {
		if err := ParsePortSpec(input.Ports); err != nil {
			return errors.NewScanError(errors.CodeValidation, err.Error())
		}
	}
	if len(input.Report) == 0 {
		return errors.NewScanError(errors.CodeValidation, "the nmap report is empty")
	}
	if input.Snapshot == "" {
		return errors.NewScanError(errors.CodeValidation,
			"the scan snapshot is missing: the scanner asks the server for one before it runs nmap")
	}
	return nil
}

// truncateScanName cuts name to MaxScanNameLength bytes on a character boundary.
func truncateScanName(name string) string {
	if len(name) <= MaxScanNameLength {
		return name
	}
	cut := MaxScanNameLength
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return name[:cut]
}
