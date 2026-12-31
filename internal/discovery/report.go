package discovery

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

const (
	// ImportStoreTimeout bounds the storing of an imported sweep. It is not
	// the request's: a client that hangs up must not leave the results half
	// stored and the job running.
	ImportStoreTimeout = 5 * time.Minute

	// importFinishTimeout bounds the saving of an import's outcome. It is
	// not what is left of the store's time: a store that used all of it must
	// still end its job, or the network takes no discovery until a restart.
	importFinishTimeout = 30 * time.Second

	// maxSweepAge is how long ago an imported sweep may have begun. An older
	// report (one sent again, a clock set back) is refused: its hosts would
	// be stored as seen now.
	maxSweepAge = time.Hour

	// maxNamedReportHosts is how many offending hosts a rejected report's
	// error names.
	maxNamedReportHosts = 5

	// defaultMaxHosts is how many addresses of a network one sweep probes.
	defaultMaxHosts = 10000
)

// ErrImportUnavailable is returned by ImportReport on an engine that cannot
// store a sweep: one without a database.
var ErrImportUnavailable = stderrors.New("discovery import is not available")

// ErrImportHostLookup is safe to store on the job and report to clients.
var ErrImportHostLookup = stderrors.New("could not check for newer host state, so no hosts were saved")

// ErrImportHostWrite means the server could save only part or none of the report.
var ErrImportHostWrite = stderrors.New("could not save all reported hosts")

// ErrNetworkDiscoveryDisabled is wrapped by the error ImportReport returns
// for a sweep of a registered network that has discovery disabled.
var ErrNetworkDiscoveryDisabled = stderrors.New("the network has discovery disabled")

// SweepReport is a host-discovery sweep run on this machine, for a scanorama
// server to store with ImportReport.
type SweepReport struct {
	// XML is nmap's XML report. It is nil when there was nothing to probe:
	// every address of the network is excluded.
	XML []byte
	// Unprivileged is set when nmap ran without raw sockets, so it sent TCP
	// connect probes only and reported no MAC addresses.
	Unprivileged bool
	// Partial is set when the network has more addresses than were probed.
	Partial bool
	// Hosts is how many hosts answered, and MACs how many of them showed a
	// MAC address.
	Hosts, MACs int
}

// SweepReport sweeps cfg's network with this machine's nmap, as a discovery
// run by the server does, and returns nmap's report. Nothing is stored, and
// the addresses excluded covers are not probed: the caller reads them from
// the server the report is for.
func (e *Engine) SweepReport(ctx context.Context, cfg *Config, excluded db.ExclusionList) (*SweepReport, error) {
	method, err := sweepMethod(cfg.Method)
	if err != nil {
		return nil, err
	}
	local := *cfg
	local.Method = method
	ipnet, err := sweepNetwork(cfg.Network)
	if err != nil {
		return nil, err
	}
	if err := validateDiscoveryConfig(*ipnet, &local); err != nil {
		return nil, errors.NewScanError(errors.CodeValidation, err.Error())
	}

	maxHosts := cfg.MaxHosts
	if maxHosts <= 0 {
		maxHosts = defaultMaxHosts
	}

	found, err := e.nmapScan(ctx, *ipnet, maxHosts, &local, excluded)
	if err != nil {
		return nil, err
	}
	report := &SweepReport{Unprivileged: found.unprivileged, Partial: found.truncated, Hosts: len(found.hosts)}
	for i := range found.hosts {
		if found.hosts[i].MACAddress != "" {
			report.MACs++
		}
	}
	if found.run == nil {
		return report, nil
	}
	if report.XML, err = io.ReadAll(found.run.ToReader()); err != nil {
		return nil, fmt.Errorf("read nmap report: %w", err)
	}
	if len(report.XML) == 0 {
		return nil, fmt.Errorf("nmap returned no report")
	}
	return report, nil
}

// A report requires an explicit method. A DNS sweep has no nmap report.
func sweepMethod(method string) (string, error) {
	canonical, _ := db.NormalizeDiscoveryMethod(method)
	switch canonical {
	case methodTCP, methodPing, methodICMP, methodARP:
		return canonical, nil
	case methodDNS:
		return "", errors.NewScanError(errors.CodeValidation,
			"the dns method has no nmap report: use ping, tcp, arp or icmp")
	default:
		return "", errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("invalid discovery method %q: use ping, tcp, arp or icmp", method))
	}
}

// sweepNetwork parses the CIDR of a network to sweep.
func sweepNetwork(network string) (*net.IPNet, error) {
	if err := nmapexec.RejectZoneID(network); err != nil {
		return nil, errors.NewScanError(errors.CodeValidation, err.Error())
	}
	if network == "" {
		return nil, errors.NewScanError(errors.CodeValidation, "no network specified for discovery")
	}
	_, ipnet, err := net.ParseCIDR(network)
	if err != nil {
		return nil, errors.NewScanError(errors.CodeValidation, fmt.Sprintf("invalid network CIDR %q", network))
	}
	return ipnet, nil
}

// ImportInput describes a sweep that another machine ran.
type ImportInput struct {
	// Network is the CIDR that was swept.
	Network string
	// Method is the discovery method nmap ran: ping, tcp, arp or icmp.
	Method string
	// Unprivileged says that nmap ran without raw sockets.
	Unprivileged bool
	// Partial says that the sweep did not probe every address of Network
	// that is not excluded, so a host it did not find may still be there.
	Partial bool
	// Report is nmap's XML report.
	Report []byte
}

// ImportReport stores a host-discovery sweep that another machine ran, from
// nmap's XML report, as a discovery job of this server marked remote. The
// hosts are stored as after a sweep run here: with their MAC addresses and
// vendors, and with the hosts of the network that did not answer marked gone
// when the sweep could have seen them (see goneSkipReason and
// importIsPartial).
//
// A report with hosts outside in.Network is refused, as is a sweep of a
// registered network with discovery disabled (ErrNetworkDiscoveryDisabled).
// Hosts that an enabled exclusion covers are dropped, so an excluded address
// does not enter the inventory through an import; when the exclusions cannot
// be read nothing is imported. A sweep without answers never counts as a
// silent one: the report does not show whether its sender could reach the
// network.
//
// It returns the job as stored. An error wrapping db.ErrDiscoveryAlreadyRunning
// means that a discovery of the network is running, one wrapping
// ErrJobNotRunning that the job was stopped or deleted before its results
// were stored. Once the job is saved the import no longer follows ctx: a
// client that hangs up does not leave the results half stored.
func (e *Engine) ImportReport(ctx context.Context, in ImportInput) (*db.DiscoveryJob, error) {
	if e.db == nil {
		return nil, ErrImportUnavailable
	}
	method, err := sweepMethod(in.Method)
	if err != nil {
		return nil, err
	}
	ipnet, err := sweepNetwork(in.Network)
	if err != nil {
		return nil, err
	}
	if err := ValidateNetworkMethod(*ipnet, method); err != nil {
		return nil, errors.NewScanError(errors.CodeValidation, err.Error())
	}
	run, err := parseSweepReport(in.Report)
	if err != nil {
		return nil, err
	}
	started, err := sweepStart(run, time.Now())
	if err != nil {
		return nil, err
	}
	hosts := e.convertNmapResultsToDiscovery(run, method)
	if err := checkSweepHosts(hosts, ipnet); err != nil {
		return nil, err
	}
	excluded, err := e.loadExclusions(ctx, *ipnet)
	if err != nil {
		return nil, fmt.Errorf("failed to load exclusions: %w", err)
	}
	hosts = slices.DeleteFunc(hosts, func(h Result) bool { return excluded.Contains(h.IPAddress) })
	partial, err := e.importIsPartial(*ipnet, excluded, run, in.Partial)
	if err != nil {
		return nil, err
	}
	if err := e.checkDiscoveryEnabled(ctx, ipnet); err != nil {
		return nil, err
	}

	storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ImportStoreTimeout)
	defer cancel()
	now := time.Now()
	job := &db.DiscoveryJob{
		ID:           uuid.New(),
		Network:      db.NetworkAddr{IPNet: *ipnet},
		Method:       method,
		Status:       db.DiscoveryJobStatusRunning,
		CreatedAt:    now,
		UpdatedAt:    now,
		Unprivileged: in.Unprivileged,
		Remote:       true,
	}
	if err := e.saveDiscoveryJob(storeCtx, job); err != nil {
		return nil, err
	}
	found := sweep{hosts: hosts, excluded: excluded, unprivileged: in.Unprivileged, truncated: partial,
		remote: true, started: started}
	return e.storeImport(storeCtx, job, started, found)
}

// importIsPartial reports whether an imported sweep left addresses of the
// network unprobed that are not excluded, so that a host it did not find may
// still be there. That is so when its sender says it (declared), when the
// network has more addresses than one sweep probes, and when nmap's report
// counts fewer hosts than the network has to probe: the report of a sweep of
// part of it, or of one that skipped an exclusion this server no longer has.
func (e *Engine) importIsPartial(
	ipnet net.IPNet, excluded db.ExclusionList, run *nmap.Run, declared bool,
) (bool, error) {
	targets, err := e.generateTargetsFromCIDR(ipnet, defaultMaxHosts+1)
	if err != nil {
		return false, fmt.Errorf("failed to generate targets: %w", err)
	}
	if declared || len(targets) > defaultMaxHosts {
		return true, nil
	}
	toProbe := len(dropExcludedTargets(targets, excluded))
	if probed := run.Stats.Hosts.Total; probed < toProbe {
		slog.Warn("imported sweep probed only part of the network; hosts it did not find are left as they are",
			"network", ipnet.String(), "probed", probed, "to_probe", toProbe)
		return true, nil
	}
	return false, nil
}

// checkDiscoveryEnabled refuses a sweep of a registered network that has
// discovery disabled, as a discovery of it run by this server is refused.
func (e *Engine) checkDiscoveryEnabled(ctx context.Context, ipnet *net.IPNet) error {
	registered, active, _, err := db.NewSchedulerRepository(e.db).RegisteredNetworkFlags(ctx, ipnet.String())
	if err != nil {
		return fmt.Errorf("failed to look up network %s: %w", ipnet, err)
	}
	if registered && !active {
		return fmt.Errorf("network %s: %w", ipnet, ErrNetworkDiscoveryDisabled)
	}
	return nil
}

// storeImport stores what an imported sweep found under its running job and
// ends the job. It returns the job as stored.
func (e *Engine) storeImport(
	ctx context.Context, job *db.DiscoveryJob, startedAt time.Time, found sweep,
) (*db.DiscoveryJob, error) {
	repo := db.NewDiscoveryRepository(e.db)
	started, err := repo.MarkDiscoveryJobStarted(ctx, job.ID, startedAt)
	if err != nil {
		err = fmt.Errorf("failed to record the start of the discovery: %w", err)
		return nil, stderrors.Join(err, e.saveImportOutcome(ctx, job, err))
	}
	if !started {
		// Stopped or deleted since it was saved. The job is left as it is:
		// saving it would undo the stop, or restore a deleted job.
		return nil, fmt.Errorf("nothing of the sweep was stored: %w", ErrJobNotRunning)
	}
	if e.observer != nil {
		e.observer.DiscoveryStarted(job)
	}

	// Exclusions have already been applied. On success the difference
	// between reported and saved is the number skipped for newer state.
	job.HostsResponsive = len(found.hosts)
	var storeErr error
	job.HostsDiscovered, storeErr = e.recordResults(ctx, job.Network.IPNet, job.Method, found, job.ID)
	if storeErr == nil && ctx.Err() != nil {
		storeErr = fmt.Errorf("storing the sweep took longer than %s; its results are partly stored: %w",
			ImportStoreTimeout, ctx.Err())
	}
	saveErr := e.saveImportOutcome(ctx, job, storeErr)
	if err := stderrors.Join(storeErr, saveErr); err != nil {
		if e.observer != nil {
			e.observer.DiscoveryFinished(job, err)
		}
		return nil, err
	}
	if e.observer != nil {
		e.observer.DiscoveryFinished(job, nil)
	}

	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), importFinishTimeout)
	defer cancel()
	stored, err := repo.GetDiscoveryJob(readCtx, job.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the imported discovery job: %w", err)
	}
	return stored, nil
}

// saveImportOutcome ends an import's job as completed, or as failed with
// storeErr as its reason. It has its own time, whatever is left of ctx's.
func (e *Engine) saveImportOutcome(ctx context.Context, job *db.DiscoveryJob, storeErr error) error {
	now := time.Now()
	job.CompletedAt = &now
	job.Status = db.DiscoveryJobStatusCompleted
	if storeErr != nil {
		msg := storeErr.Error()
		job.Status, job.ErrorMessage = db.DiscoveryJobStatusFailed, &msg
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), importFinishTimeout)
	defer cancel()
	if err := e.saveDiscoveryJob(saveCtx, job); err != nil {
		return errors.WrapDatabaseError(errors.CodeDatabaseQuery, "failed to save the outcome of the discovery", err)
	}
	return nil
}

// parseSweepReport reads an nmap XML report. One that is not nmap XML, or
// that nmap ended with an error, gives a validation error.
func parseSweepReport(report []byte) (*nmap.Run, error) {
	run, err := nmapexec.Parse(report)
	if err != nil {
		return nil, errors.WrapScanError(errors.CodeValidation, "the report is not nmap XML", err)
	}
	if msg := run.Stats.Finished.ErrorMsg; msg != "" {
		return nil, errors.NewScanError(errors.CodeValidation, "nmap ended with an error: "+msg)
	}
	return run, nil
}

// checkSweepHosts rejects a report with hosts outside the network its sender
// says it swept: it is the report of another sweep, and storing it would
// change hosts this one does not concern.
func checkSweepHosts(hosts []Result, ipnet *net.IPNet) error {
	var outside []string
	for i := range hosts {
		if !ipnet.Contains(hosts[i].IPAddress) {
			outside = append(outside, hosts[i].IPAddress.String())
		}
	}
	if len(outside) == 0 {
		return nil
	}
	named := outside[:min(len(outside), maxNamedReportHosts)]
	return errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
		"the report has %d host(s) outside %s (%s): it is not the report of a sweep of this network",
		len(outside), ipnet, strings.Join(named, ", ")))
}

// sweepStart is when the sweep of an imported report began: nmap's start
// time, or now when the sender's clock is ahead. A report without a start
// time, or of a sweep that began more than maxSweepAge ago, is refused with a
// validation error: its hosts are stored as seen now, and the hosts it missed
// as gone, which an old sweep does not show.
func sweepStart(run *nmap.Run, now time.Time) (time.Time, error) {
	start := time.Time(run.Start)
	switch {
	case start.IsZero():
		return time.Time{}, errors.NewScanError(errors.CodeValidation,
			"the report does not say when the sweep began")
	case start.Before(now.Add(-maxSweepAge)):
		return time.Time{}, errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
			"the sweep began at %s, more than %s ago: run it again", start.UTC().Format(time.RFC3339), maxSweepAge))
	case start.After(now):
		return now, nil
	}
	return start, nil
}
