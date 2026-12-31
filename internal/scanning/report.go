package scanning

import (
	"context"
	"encoding/xml"
	stderrors "errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// ErrRawSocketsRequired is returned by RunReport when nmap refused the scan
// because it lacks raw-socket rights (root, or CAP_NET_RAW on the nmap binary).
var ErrRawSocketsRequired = stderrors.New("nmap needs raw-socket rights for this scan")

// RunReport runs nmap for config on this machine and returns nmap's XML
// report. Nothing is stored and config's exclusions are used as given: the
// caller sends the report to a scanorama server, which stores it with
// PrepareImport. The nmap options are the ones a scan run by the server gets.
func RunReport(ctx context.Context, config *ScanConfig) ([]byte, error) {
	if err := validateScanConfig(config); err != nil {
		return nil, err
	}

	nmapCtx := ctx
	if config.TimeoutSec > 0 {
		var cancel context.CancelFunc
		nmapCtx, cancel = context.WithTimeout(ctx, time.Duration(config.TimeoutSec)*time.Second)
		defer cancel()
	}

	cfg := *config
	cfg.Exclude(nil)
	if len(cfg.Targets) == 0 {
		return nil, nil
	}
	runs, _, runErr := runScanFamilies(nmapCtx, &cfg)
	if runErr != nil {
		if len(runs) == 0 && isPrivilegeError(runErr) {
			return nil, fmt.Errorf("%w: %w", ErrRawSocketsRequired, runErr)
		}
		runErr = scannerError(nmapCtx, &cfg, runErr, nmapexec.Skipped{})
	}
	if runCancelled(ctx) && runErr == nil {
		return nil, context.Cause(ctx)
	}
	if len(runs) == 0 || runCancelled(ctx) {
		return nil, runErr
	}
	report, err := scanReportXML(runs, runErr)
	if err != nil {
		return nil, fmt.Errorf("read nmap report: %w", err)
	}
	if len(report) == 0 {
		return nil, errors.NewScanError(errors.CodeScanFailed, "nmap returned no report")
	}
	return report, runErr
}

// scanReportXML preserves the original XML for single-family scans. For
// mixed scans it keeps the original host elements, including nmap attributes
// the library doesn't decode, and emits one report with combined statistics.
func scanReportXML(runs []*nmap.Run, runErr error) ([]byte, error) {
	if len(runs) == 1 && runErr == nil {
		return io.ReadAll(runs[0].ToReader())
	}

	type hostXML struct {
		Attrs []xml.Attr `xml:",any,attr"`
		Body  string     `xml:",innerxml"`
	}
	report := struct {
		XMLName xml.Name       `xml:"nmaprun"`
		Scanner string         `xml:"scanner,attr"`
		Version string         `xml:"version,attr"`
		Start   nmap.Timestamp `xml:"start,attr"`
		Hosts   []hostXML      `xml:"host"`
		Stats   nmap.Stats     `xml:"runstats"`
		Failure string         `xml:"scanorama_failure,attr,omitempty"`
	}{
		Scanner: runs[0].Scanner,
		Version: runs[0].Version,
		Start:   runs[0].Start,
		Stats:   runs[len(runs)-1].Stats,
	}
	report.Stats.Hosts = nmap.HostStats{}
	report.Stats.Finished.Summary = ""
	report.Stats.Finished.Elapsed = 0
	if runErr != nil {
		report.Failure = runErr.Error()
	}
	for _, run := range runs {
		raw, err := io.ReadAll(run.ToReader())
		if err != nil {
			return nil, err
		}
		var batch struct {
			Hosts []hostXML `xml:"host"`
		}
		if err := xml.Unmarshal(raw, &batch); err != nil {
			return nil, err
		}
		report.Hosts = append(report.Hosts, batch.Hosts...)
		report.Stats.Hosts.Up += run.Stats.Hosts.Up
		report.Stats.Hosts.Down += run.Stats.Hosts.Down
		report.Stats.Hosts.Total += run.Stats.Hosts.Total
		report.Stats.Finished.Elapsed += run.Stats.Finished.Elapsed
	}
	return xml.Marshal(report)
}

// NeedsRawSockets reports whether nmap needs raw-socket rights (root or
// CAP_NET_RAW) to run config.
func NeedsRawSockets(config *ScanConfig) bool {
	// normalizePortSpec rewrites the port spec, so it gets a copy.
	probe := *config
	return scanNeedsPrivileged(config, normalizePortSpec(&probe))
}

// ParseReport reads an nmap XML report into a ScanResult that carries the
// run's own start time and duration, or marks its time as unknown. A report that is
// not nmap XML, or that nmap ended with an error, gives a validation error.
func ParseReport(report []byte) (*ScanResult, error) {
	return parseReportAt(report, time.Now())
}

// parseReportAt is ParseReport with the current time given.
func parseReportAt(report []byte, now time.Time) (*ScanResult, error) {
	run, err := nmapexec.Parse(report)
	if err != nil {
		return nil, errors.WrapScanError(errors.CodeValidation, "the report is not nmap XML", err)
	}
	if msg := run.Stats.Finished.ErrorMsg; msg != "" {
		return nil, errors.NewScanError(errors.CodeValidation, "nmap ended with an error: "+msg)
	}

	result := &ScanResult{}
	convertNmapResults(run, result)

	var metadata struct {
		Failure string `xml:"scanorama_failure,attr"`
	}
	if err := xml.Unmarshal(report, &metadata); err != nil {
		return nil, errors.WrapScanError(errors.CodeValidation, "the report is not nmap XML", err)
	}
	if metadata.Failure != "" {
		result.Error = fmt.Errorf("%.4096s", metadata.Failure)
	}

	// The scanner's clock may be a little ahead of this one; a start in the
	// future would give the scan a negative duration. Without a plausible start
	// nothing tells when the ports were read.
	elapsed := max(time.Duration(float64(run.Stats.Finished.Elapsed)*float64(time.Second)), 0)
	start := time.Time(run.Start)
	result.timeUnknown = start.Unix() <= 0 || start.After(now.Add(db.MaxClockSkew))
	if result.timeUnknown || start.After(now) {
		start = now.Add(-elapsed)
	}
	result.StartTime = start
	result.Duration = elapsed
	result.EndTime = start.Add(elapsed)
	return result, nil
}

// removeExcludedHosts drops the hosts of result that excluded covers and
// takes them out of its statistics. It returns how many it dropped.
func removeExcludedHosts(result *ScanResult, excluded db.ExclusionList) int {
	before := len(result.Hosts)
	result.Hosts = slices.DeleteFunc(result.Hosts, func(h Host) bool {
		if !excluded.CoversTarget(h.Address) {
			return false
		}
		switch h.Status {
		case db.HostStatusUp:
			result.Stats.Up = max(result.Stats.Up-1, 0)
		case db.HostStatusDown:
			result.Stats.Down = max(result.Stats.Down-1, 0)
		}
		result.Stats.Total = max(result.Stats.Total-1, 0)
		return true
	})
	return before - len(result.Hosts)
}

// maxNamedReportHosts is how many offending hosts a rejected report's error names.
const maxNamedReportHosts = 5

// checkReportHosts rejects a report whose hosts do not belong to the scan
// its sender describes: a host without an IP address, or one outside
// targets. A report for other addresses than the scan names is the wrong
// report, and storing it would change hosts the scan does not mention.
//
// Hosts are checked against targets only when every target is an address or
// a CIDR. A host name or an nmap range (10.0.0.1-20) was resolved by the
// scanner, and what it covers is not known here.
func checkReportHosts(result *ScanResult, targets []string) error {
	prefixes, checkable := targetPrefixes(targets)
	var outside []string
	for i := range result.Hosts {
		address := result.Hosts[i].Address
		addr, err := netip.ParseAddr(address)
		if err != nil {
			return errors.NewScanError(errors.CodeValidation,
				fmt.Sprintf("the report has a host without an IP address: %q", address))
		}
		addr = addr.Unmap()
		if checkable && !slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(addr) }) {
			outside = append(outside, address)
		}
	}
	if len(outside) == 0 {
		return nil
	}
	named := outside[:min(len(outside), maxNamedReportHosts)]
	return errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
		"the report has %d host(s) outside the scan's targets (%s): it is not the report of this scan",
		len(outside), strings.Join(named, ", ")))
}

// targetPrefixes returns targets as address ranges. ok is false when a
// target is neither an address nor a CIDR.
func targetPrefixes(targets []string) (prefixes []netip.Prefix, ok bool) {
	prefixes = make([]netip.Prefix, 0, len(targets))
	for _, target := range targets {
		prefix, isRange := targetPrefix(target)
		if !isRange {
			return nil, false
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, true
}

// targetPrefix returns the address range of a target that is an address or
// a CIDR.
func targetPrefix(target string) (netip.Prefix, bool) {
	target = nmapexec.NormalizeTarget(target)
	if addr, err := netip.ParseAddr(target); err == nil {
		addr = addr.Unmap()
		return netip.PrefixFrom(addr, addr.BitLen()), true
	}
	prefix, err := netip.ParsePrefix(target)
	// Hosts are compared unmapped, which an IPv4-mapped range would not match.
	if err != nil || prefix.Addr().Is4In6() {
		return netip.Prefix{}, false
	}
	return prefix.Masked(), true
}

// importNetwork returns the registered network an imported scan is linked
// to, or uuid.Nil: the most specific one containing the scan's first target
// when that is an address or a CIDR, else the one containing the first host
// nmap reported. The scanner resolved a host name in its own network
// segment, so this server's DNS is not asked what the name means.
func importNetwork(ctx context.Context, database *db.DB, config *ScanConfig, result *ScanResult) (uuid.UUID, error) {
	prefix, ok := targetPrefix(config.Targets[0])
	if !ok {
		if len(result.Hosts) == 0 {
			return uuid.Nil, nil
		}
		if prefix, ok = targetPrefix(result.Hosts[0].Address); !ok {
			return uuid.Nil, nil
		}
	}
	networkID, err := findContainingNetwork(ctx, database, prefix.String())
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to look up containing network: %w", err)
	}
	return networkID, nil
}

// Import is a scan that ran on another machine: its scan job exists and its
// results are waiting to be stored.
type Import struct {
	// JobID is the scan job the results are stored under.
	JobID uuid.UUID

	database *db.DB
	config   *ScanConfig
	result   *ScanResult
}

// PrepareImport checks an nmap XML report made on another machine and
// creates the running scan job its results belong to. config describes the
// scan as the scanner ran it (targets, ports, scan type, name).
//
// A report with hosts outside config's targets is refused (see
// checkReportHosts). Hosts that an enabled exclusion covers are dropped from
// the report, so an excluded address does not enter the inventory through an
// import. When the exclusions cannot be read nothing is imported.
//
// snapshot is what db.HostRepository.ScanSnapshot gave the scanner before it
// ran nmap, and it is required: the report may be minutes or days old, and
// only the snapshot tells which addresses have changed hands since the scan.
// As for a scan run here, a host whose address did is left alone. A value
// that is not a snapshot of this database is a validation error.
//
// A host is also left alone when the MAC that answered the scanner
// contradicts the one stored for it: the scanner then reached another device
// at that address (see db.HostRepository.ForRemoteScan).
//
// The scan gets the source remote whatever config says, which keeps this
// server from probing the hosts after the results are stored (see
// followStoredResults).
//
// Store writes the results and ends the job.
func PrepareImport(
	ctx context.Context, database *db.DB, config *ScanConfig, report []byte, snapshot string,
) (*Import, error) {
	if err := validateScanConfig(config); err != nil {
		return nil, err
	}
	result, err := ParseReport(report)
	if err != nil {
		return nil, err
	}
	if result.Stats.Total == 0 && len(result.Hosts) == 0 {
		return nil, errors.NewScanError(errors.CodeValidation, nmapexec.ErrNoTargets.Error())
	}
	if err := checkReportHosts(result, config.Targets); err != nil {
		return nil, err
	}
	if err := db.NewHostRepository(database).CheckScanSnapshot(ctx, snapshot); err != nil {
		return nil, err
	}
	result.ownershipSnapshot = snapshot
	result.remote = true

	if err := applyImportExclusions(ctx, database, result); err != nil {
		return nil, err
	}

	statsJSON, err := scanStatsJSON(result)
	if err != nil {
		return nil, err
	}
	// The job is created here, so the config must not name an existing one.
	cfg := *config
	cfg.ScanID = nil
	cfg.Source = db.ScanSourceRemote
	networkID, err := importNetwork(ctx, database, &cfg, result)
	if err != nil {
		return nil, err
	}
	jobID, err := insertAdhocScanJob(ctx, db.NewScanJobRepository(database), &cfg, result, statsJSON, networkID)
	if err != nil {
		return nil, err
	}
	return &Import{JobID: jobID, database: database, config: &cfg, result: result}, nil
}

func applyImportExclusions(ctx context.Context, database *db.DB, result *ScanResult) error {
	if len(result.Hosts) == 0 {
		return nil
	}
	addresses := make([]string, len(result.Hosts))
	for i := range result.Hosts {
		addresses[i] = result.Hosts[i].Address
	}
	excluded, err := db.NewNetworkRepository(database).ApplicableExclusions(ctx, addresses)
	if err != nil {
		return fmt.Errorf("failed to load network exclusions: %w", err)
	}
	if dropped := removeExcludedHosts(result, excluded); dropped > 0 {
		logging.Info("Dropped excluded hosts from an imported scan", "excluded", dropped)
		if result.Stats.Total == 0 && len(result.Hosts) == 0 {
			return errors.NewScanError(errors.CodeValidation, allExcludedMessage)
		}
	}

	return nil
}

// Store writes the imported results and marks the scan job completed, or
// failed when they could not all be stored. Nothing that follows reaches out
// to the hosts from this server (see followStoredResults).
func (i *Import) Store(ctx context.Context) error {
	followUp, err := i.store(ctx)
	go followUp()
	return err
}

// store is Store without the follow-up, which it returns for the caller to run.
func (i *Import) store(ctx context.Context) (followUp func(), err error) {
	followUp, err = storeResults(ctx, i.database, i.config, i.result, &i.JobID)
	outcome := stderrors.Join(i.result.Error, err)
	return followUp, finishImport(ctx, db.NewScanRepository(i.database), i.JobID, i.result.EndTime, outcome)
}

// finishImport marks an import's scan job completed when its scan ended, at
// ended, or failed with storeErr.
func finishImport(
	ctx context.Context, repo *db.ScanRepository, jobID uuid.UUID, ended time.Time, storeErr error,
) error {
	if storeErr == nil {
		if storeErr = repo.CompleteScanAt(ctx, jobID, ended); storeErr == nil {
			return nil
		}
		storeErr = fmt.Errorf("failed to mark the imported scan completed: %w", storeErr)
	}
	// Record the failure even if cancellation interrupted the writes.
	if err := repo.StopScan(context.WithoutCancel(ctx), jobID, storeErr.Error()); err != nil {
		return stderrors.Join(storeErr, fmt.Errorf("failed to mark the imported scan failed: %w", err))
	}
	return storeErr
}
