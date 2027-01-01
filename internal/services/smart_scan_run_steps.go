package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/discovery"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
)

const runServicePortLimit = 256
const runCommonUDPPorts = "53,67,69,123,137,138,161,500,1900,4500,5353,5355"

func (s *SmartRunService) read(ctx context.Context, id uuid.UUID, attempts []db.ScanDecision) (
	host *db.Host, knowledge db.ScanKnowledge, decision db.ScanDecision, facts runFacts, err error,
) {
	err = retrySmartRun(ctx, func() error {
		host, knowledge, decision, facts, err = s.readOnce(ctx, id, attempts)
		return err
	})
	return
}

func (s *SmartRunService) readOnce(ctx context.Context, id uuid.UUID, attempts []db.ScanDecision) (
	*db.Host, db.ScanKnowledge, db.ScanDecision, runFacts, error,
) {
	v, err := db.NewIdentityRepository(s.smart.database).BeginInventory(ctx)
	if err != nil {
		return nil, db.ScanKnowledge{}, db.ScanDecision{}, runFacts{}, err
	}
	defer v.Close()
	ctx = v.Context(ctx)
	if err := v.PrepareDevice(ctx); err != nil {
		return nil, db.ScanKnowledge{}, db.ScanDecision{}, runFacts{}, err
	}
	host, err := s.smart.hostRepo.GetHost(ctx, id)
	if err != nil {
		return nil, db.ScanKnowledge{}, db.ScanDecision{}, runFacts{}, err
	}
	hosts := []*db.Host{host}
	plan, err := s.smart.plan(ctx, hosts)
	if err != nil {
		return nil, db.ScanKnowledge{}, db.ScanDecision{}, runFacts{}, err
	}
	excluded, err := s.smart.loadExclusions(ctx, hosts)
	if err != nil {
		return nil, db.ScanKnowledge{}, db.ScanDecision{}, runFacts{}, err
	}
	address := *host
	facts, err := readRunFacts(ctx, v, host, s.smart.logger, s.smart.database)
	if err != nil {
		return nil, db.ScanKnowledge{}, db.ScanDecision{}, runFacts{}, err
	}
	k := plan.knowledge[id]
	k.NoOSScan = v.RunOSBlock(id)
	k.OSDue = k.NoOSScan == ""
	plan.knowledge[id] = k
	d := plan.decide(&address, excluded, db.ScanRequest{Intent: db.IntentRun, RunAttempts: attempts})
	return &address, k, d, facts, nil
}

func readRunFacts(
	ctx context.Context, v *db.InventoryRead, h *db.Host, logger *slog.Logger, database *db.DB,
) (runFacts, error) {
	identities, err := v.Identities(ctx, []uuid.UUID{h.ID})
	if err != nil {
		return runFacts{}, err
	}
	ports := h.Ports
	if err := v.DeviceDetail(ctx, h); err != nil {
		return runFacts{}, err
	}
	var name db.HostName
	ranking := NewIdentityRanking(db.NewSettingsRepository(database), logger)
	namer := NewHostNamer(db.NewHostRepository(database), ranking)
	if err := namer.SetNames(ctx, []NamedHost{{ID: h.ID, IPAddress: h.IPAddress.String(), Name: &name}}); err != nil {
		return runFacts{}, err
	}
	view := v.DeviceIdentity(h, identities[h.ID])
	h.Ports = ports
	facts := snapshotRunFacts(h, view, name)
	confirmed, err := db.NewSmartRunRepository(database).ConfirmedServices(ctx, h.ID)
	if err != nil {
		return runFacts{}, err
	}
	facts.confirmed = make(map[portKey]string, len(confirmed))
	for _, p := range confirmed {
		facts.confirmed[portKey{p.Port, p.Protocol}] = p.Service
	}
	return facts, nil
}

func (s *SmartRunService) scanStage(
	ctx context.Context, run db.SmartRun, d db.ScanDecision, k db.ScanKnowledge, host *db.Host,
) *ScanStage {
	var stage *ScanStage
	switch d.Stage {
	case db.StagePorts:
		stage = s.runPortSweep(ctx, host)
	case db.StageServices:
		stage = runServicesStage(host.OpenPortKeys)
	case db.StageIdentity:
		stage = &ScanStage{Stage: d.Stage, ScanType: scanTypeConnect, Ports: identityEnrichmentPorts,
			runOptions: &db.ScanRunOptions{ProbeIdentitySNMP: true}}
	case db.StageIdentify:
		stage = s.smart.identificationFor(ctx, d.Variant)
		if d.Variant == db.VariantFull {
			stage.ScanType = withoutOSDetection(stage.ScanType)
			stage.resolvePortsForScanner(discovery.RawSocketsAvailable)
		}
	case db.StageOS:
		stage = &ScanStage{Stage: d.Stage, ScanType: scanTypeSYN, OSDetection: true,
			Ports: scanning.IncludeTCPPorts(osDetectionPorts, k.OpenTCPPorts, runServicePortLimit)}
	}
	stage.period = k.Period
	if stage.runOptions == nil {
		stage.runOptions = &db.ScanRunOptions{}
	}
	stage.runOptions.SmartRunID = &run.ID
	stage.runOptions.SmartRunStage = d.Stage
	if d.Stage == db.StageIdentify && d.Variant != db.VariantFull {
		stage.runOptions.SmartRunPlugin = d.Variant
	}
	return stage
}

func (s *SmartRunService) applyStep(
	ctx context.Context, run db.SmartRun, host *db.Host, knowledge db.ScanKnowledge,
	report *SmartRunReport, decision *db.ScanDecision, before, current runFacts,
) error {
	for _, skipped := range decision.Skipped {
		report.skip(skipped, current, knowledge.Evidence)
	}
	if decision.Stage == db.StageOS {
		report.finishPlugins()
	}
	if decision.Stage == db.StageSkip {
		switch decision.Reason {
		case db.ReasonNoReply:
			report.silent = true
			report.endUnfinished("", db.RunDone, time.Now().UTC())
		case db.ReasonComplete:
			report.finishPlugins()
		case db.ReasonInFlight:
		default:
			report.endUnfinished(runBlockReason(decision.Reason), db.RunFailed, time.Now().UTC())
		}
		return nil
	}
	stage, step, job, err := s.queueRunStage(ctx, run, host, knowledge, report, *decision, before, current)
	if step == nil {
		return err
	}
	if job != uuid.Nil && err == nil {
		err = s.waitJob(ctx, run.ID, job, report)
	}

	if ctx.Err() != nil {
		s.cancelJob(job)
	}
	return s.completeRunStep(ctx, run, report, decision, step, stage, job, err, before)
}

func (s *SmartRunService) completeRunStep(
	ctx context.Context, run db.SmartRun, report *SmartRunReport, decision *db.ScanDecision,
	step *SmartRunStage, stage *ScanStage, job uuid.UUID, stepErr error, before runFacts,
) error {
	outcome := db.RunDone
	if stepErr != nil {
		s.smart.logger.Warn("Smart Scan step failed", "run_id", run.ID, "stage", stage.Stage, "error", stepErr)
		outcome = db.RunFailed
	}
	if err := s.finishStep(ctx, run, stage, outcome); err != nil {
		return err
	}
	latestHost, latestKnowledge, _, latest, err := s.read(ctx, run.HostID, nil)
	if err != nil {
		return err
	}
	if !matchesRunAddress(run, latestHost, latestKnowledge) {
		return nil
	}
	// The view for a completed stage comes from the resolver after the worker and its enrichment ended.
	report.know(latest)
	step.portTally = nil
	if err := s.recordStep(ctx, report, step, stage, job, stepErr, before, latest); err != nil {
		return err
	}
	if stepErr == nil && s.confirmRunSilence(ctx, run, latestHost, report, step.portTally) {
		decision.Reason = db.ReasonNoReply
		if stage.runOptions.SmartRunPlugin != "" {
			report.finishPlugins()
		}
		step.Result, step.Change = "The host did not answer. It may be off or asleep.", ""
		return nil
	}
	return s.save(ctx, run.ID, db.RunRunning, report)
}

func (s *SmartRunService) confirmRunSilence(
	ctx context.Context, run db.SmartRun, host *db.Host, report *SmartRunReport, tally *scanning.RunPortTally,
) bool {
	if tally == nil || tally.TimedOut || tally.Answered || report.presenceChecked || ctx.Err() != nil {
		return false
	}
	repo := db.NewSmartRunRepository(s.smart.database)
	allowed, err := repo.CanScan(ctx, run.ID)
	if err != nil || !allowed {
		return false
	}
	report.presenceChecked = true
	silent, err := s.probeSilence(ctx, host.IPAddress.IP)
	if err != nil {
		s.smart.logger.Warn("Smart Scan could not check whether the host is present",
			"run_id", run.ID, "error", err)
		return false
	}
	if !silent {
		return false
	}
	allowed, err = repo.CanScan(ctx, run.ID)
	return err == nil && allowed
}

func (s *SmartRunService) queueRunStage(
	ctx context.Context, run db.SmartRun, host *db.Host, knowledge db.ScanKnowledge,
	report *SmartRunReport, decision db.ScanDecision, before, current runFacts,
) (*ScanStage, *SmartRunStage, uuid.UUID, error) {
	lock := s.smart.autoQueueLock(run.Address)
	lock.Lock()
	defer lock.Unlock()
	// Automatic full TCP scans and timing samples can take too long to hold up this run.
	jobs, err := retryRunRead(ctx, func() ([]uuid.UUID, error) { return s.jobs.Jobs(ctx, []uuid.UUID{run.HostID}) })
	if err != nil {
		return nil, nil, uuid.Nil, err
	}
	if len(jobs) > 0 {
		return nil, nil, uuid.Nil, errSmartRunBusy
	}
	stage := s.scanStage(ctx, run, decision, knowledge, host)
	step := report.stage(decision)
	if step.StartedAt == nil {
		step.StartedAt = new(time.Now().UTC())
	}
	step.State = db.RunRunning
	step.Reason = runStepReason(decision, before, current, time.Now())
	asked := askedPorts(stage)
	if decision.Stage == db.StageServices {
		step.Reason = strings.TrimSpace(step.Reason + " " + report.earlierPorts(asked))
	}
	step.Result = runningText(decision, len(asked), report)
	if err := s.save(ctx, run.ID, db.RunRunning, report); err != nil {
		return nil, nil, uuid.Nil, err
	}
	job, err := s.smart.createAndQueueScan(ctx, host, stage, db.ScanSourceAPI)
	if job != uuid.Nil {
		step.ScanIDs = append(step.ScanIDs, job)
	}
	return stage, step, job, err
}

// runningText says what a stage is doing while its job runs.
func runningText(d db.ScanDecision, ports int, report *SmartRunReport) string {
	switch d.Stage {
	case db.StagePorts:
		return "Checking which ports are open."
	case db.StageServices:
		if ports == 1 {
			return "Asking 1 port what runs on it. This can take a few minutes."
		}
		return fmt.Sprintf("Asking %d ports what runs on them. This can take a few minutes.", ports)
	case db.StageIdentity:
		return "Asking DNS, mDNS and SNMP for the name of this host."
	case db.StageIdentify:
		if d.Variant != db.VariantFull {
			return "Running the direct check for " + report.plugin(d.Variant).Name + "."
		}
		return "Checking ports that help tell what kind of device this is. This can take a few minutes."
	case db.StageOS:
		return "Comparing network replies with known operating systems."
	}
	return ""
}

// askedPorts lists the numbers in a services stage's port list, once for TCP and UDP.
func askedPorts(stage *ScanStage) []int {
	if stage.Stage != db.StageServices {
		return nil
	}
	var ports []int
	for entry := range strings.SplitSeq(stage.Ports, ",") {
		port, err := strconv.Atoi(strings.TrimLeft(entry, "TU:"))
		if err == nil && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	return ports
}

// earlierPorts explains why the services stage asks more ports than this run found open.
func (r *SmartRunReport) earlierPorts(asked []int) string {
	sweep := r.stage(db.ScanDecision{Stage: db.StagePorts})
	earlier := 0
	for _, port := range asked {
		if !slices.Contains(sweep.TCP.Open, port) && !slices.Contains(sweep.UDP.Open, port) {
			earlier++
		}
	}
	switch earlier {
	case 0:
		return ""
	case len(asked):
		return "Asks " + countOf(earlier, "port") + " found open in an earlier scan."
	}
	return "Also asks " + countOf(earlier, "port") + " found open in an earlier scan."
}

func (s *SmartRunService) waitJob(
	ctx context.Context, run, id uuid.UUID, report *SmartRunReport,
) error {
	if err := s.save(ctx, run, db.RunRunning, report); err != nil {
		s.cancelJob(id)
		return err
	}
	deadline := time.Now().Add(smartRunQueueLimit)
	started := false
	for {
		var states map[uuid.UUID]string
		err := retrySmartRun(ctx, func() error {
			var err error
			states, err = s.jobs.ScanStates(ctx, []uuid.UUID{id})
			return err
		})
		if err != nil {
			s.cancelJob(id)
			return err
		}
		switch states[id] {
		case db.ScanJobStatusCompleted:
			return nil
		case db.ScanJobStatusPending, db.ScanJobStatusRunning:
			if !started && states[id] == db.ScanJobStatusRunning {
				started, deadline = true, time.Now().Add(smartRunWorkLimit)
			}
			if time.Now().After(deadline) {
				s.cancelJob(id, "scan stage timed out")
				return errSmartRunStageLimit
			}
			if err := waitSmartRun(ctx); err != nil {
				return err
			}
		default:
			return fmt.Errorf("scan finished in state %q", states[id])
		}
	}
}

func (s *SmartRunService) cancelJob(id uuid.UUID, reason ...string) {
	if id == uuid.Nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), smartRunCleanup)
	defer cancel()
	if err := s.stopJob(ctx, id, reason...); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
		s.smart.logger.Warn("Smart Scan could not stop its job", "scan_id", id, "error", err)
	}
}

func (s *SmartRunService) finishStep(
	ctx context.Context, run db.SmartRun, stage *ScanStage, outcome string,
) error {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), smartRunCleanup)
	defer cancel()
	key := stage.key(run.Address)
	save := func() error { return s.store.FinishStep(saveCtx, run.ID, key, outcome) }
	if err := retrySmartRun(saveCtx, save); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *SmartRunService) recordStep(
	ctx context.Context, report *SmartRunReport, step *SmartRunStage, stage *ScanStage,
	job uuid.UUID, stepErr error, before, after runFacts,
) error {
	now := time.Now().UTC()
	step.DurationMS = new(now.Sub(*step.StartedAt).Milliseconds())
	if plugin := stage.runOptions.SmartRunPlugin; plugin != "" {
		return s.recordProductStep(ctx, step, stage, report.plugin(plugin), job, stepErr, before, after)
	}

	step.State, step.FinishedAt = db.RunDone, &now
	failure := ""
	if stepErr != nil {
		step.State, step.timedOut = db.RunFailed, s.ranOutOfTime(ctx, job, stepErr)
		failure = s.runFailure(ctx, stage.Stage, job, step.timedOut)
		step.Result = failure
		if !step.timedOut {
			return nil
		}
		step.Result = ""
	} else {
		step.Result, step.Change = stepAnswer(stage.Stage, before, after)
		step.observed = &after
	}
	var checks map[string]string
	switch stage.Stage {
	case db.StageIdentity, db.StageServices, db.StageOS:
		var err error
		checks, err = s.checkOutcomes(ctx, job)
		if err != nil {
			return err
		}
	}
	step.describeChecks(after, checks)
	if stage.Stage == db.StageServices && stepErr == nil {
		step.Change = step.serviceChange(before)
	}
	if err := s.recordStepPorts(ctx, step, stage, job, before); err != nil {
		return err
	}
	if failure != "" {
		if stage.Stage == db.StagePorts && step.noPortResults() {
			step.Result = ""
		}
		step.Change, step.Result = "", strings.TrimSpace(failure+" "+step.Result)
	}
	if step.timedOut {
		step.explainTimeout()
	}
	return nil
}

// ranOutOfTime reports whether a stage failed for taking too long, by the
// run's own limit or by the scanner's, which the worker records by its type.
func (s *SmartRunService) ranOutOfTime(ctx context.Context, job uuid.UUID, stepErr error) bool {
	if errors.Is(stepErr, errSmartRunStageLimit) {
		return true
	}
	if stepErr == nil || job == uuid.Nil {
		return false
	}
	checks, err := s.checkOutcomes(ctx, job)
	if err != nil {
		s.smart.logger.Warn("Smart Scan could not read why its job failed", "scan_id", job, "error", err)
	}
	return checks[scanning.RunCheckTimedOut] != ""
}

func (s *SmartRunService) recordProductStep(
	ctx context.Context, step *SmartRunStage, stage *ScanStage, check *SmartRunCheck,
	job uuid.UUID, stepErr error, before, after runFacts,
) error {
	plugin := stage.runOptions.SmartRunPlugin
	if err := s.recordPlugin(ctx, check, plugin, job, stepErr != nil); err != nil {
		return err
	}
	timedOut := s.ranOutOfTime(ctx, job, stepErr)
	if stepErr == nil {
		step.observed = &after
		step.recordProductChange(before.productReplies[plugin], after.productReplies[plugin])
	}
	if job != uuid.Nil {
		if err := s.recordStepPorts(ctx, step, stage, job, before); err != nil {
			return err
		}
		// One product's timeout does not end the stage for the others.
		if step.timedOut {
			timedOut = true
			step.State, step.timedOut = db.RunRunning, false
		}
	}
	if timedOut {
		check.failed = true
		check.Result = strings.TrimSpace("The check ran out of time. " + check.Result)
	}
	return nil
}

func (s *SmartRunService) recordStepPorts(
	ctx context.Context, step *SmartRunStage, stage *ScanStage, job uuid.UUID, before runFacts,
) error {
	results, err := retryRunRead(ctx, func() ([]*db.ScanResult, error) {
		return db.NewScanRepository(s.smart.database).GetAllScanResults(ctx, job)
	})
	if err != nil {
		return err
	}
	checks, err := s.checkOutcomes(ctx, job)
	if err != nil {
		return err
	}
	var tally scanning.RunPortTally
	if raw := checks[scanning.RunCheckPortCounts]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &tally); err != nil {
			return fmt.Errorf("decode reported port counts: %w", err)
		}
		step.portTally = &tally
	}
	step.recordPorts(stage, results, before, tally)
	if stage.Stage == db.StageIdentify && stage.variant == db.VariantFull && tally.TCP+tally.UDP > 0 {
		step.addCheck("identifying_ports", "Identifying ports", scanning.RunIdentificationDescription,
			askedOrAnswered(len(step.TCP.Open)+len(step.UDP.Open)),
			"Checked "+countOf(tally.TCP, "TCP port")+" and "+countOf(tally.UDP, "UDP port")+".")
	}
	if stage.Stage == db.StageIdentity && tally.TCP > 0 {
		const description = "Tries TCP ports 22, 80, and 443 to see whether they accept connections."
		step.addCheck("name_ports", "TCP listeners", description, askedOrAnswered(len(step.TCP.Open)),
			"Checked "+countOf(tally.TCP, "TCP port")+" for listeners.")
	}
	return nil
}

func (s *SmartRunService) recordPlugin(
	ctx context.Context, check *SmartRunCheck, plugin string, job uuid.UUID, failed bool,
) error {
	check.Outcome, check.Reason = runNotAsked, "The scan did not record a request to this product."
	if job != uuid.Nil {
		results, err := s.checkOutcomes(ctx, job)
		if err != nil {
			return err
		}
		check.recordProbe(results[plugin])
		if check.Outcome != runNotAsked {
			check.Reason = ""
		}
	}
	check.failed = failed
	if check.failed && check.Outcome == runNotAsked {
		check.Reason = "The scan failed before it recorded a request to this product."
		check.Result = check.Name + " could not be checked."
	}
	return nil
}

func runStepReason(d db.ScanDecision, before, current runFacts, now time.Time) string {
	switch d.Stage {
	case db.StagePorts:
		if current.lastPorts != nil {
			const day = 24 * time.Hour
			days := int(now.Sub(*current.lastPorts) / day)
			switch {
			case days <= 0:
				return "Last checked today."
			case days == 1:
				return "Last checked one day ago."
			default:
				return fmt.Sprintf("Last checked %d days ago.", days)
			}
		}
	case db.StageServices:
		for _, p := range current.ports {
			if !slices.Contains(before.ports, p) && current.servicesByPort[p] == "" {
				return fmt.Sprintf("Port %d/%s is newly open and its service is unknown.", p.port, p.protocol)
			}
		}
	case db.StageIdentity:
		if current.name != "" {
			return "Checking whether the name " + current.name + " still applies."
		}
	case db.StageOS:
		if current.os == "" {
			return "The operating system is unknown."
		}
	}
	return ""
}

func typeSetByUser(h *db.Host) bool {
	return h.DeviceTypeSource != nil && devicetype.UserDecided(*h.DeviceTypeSource)
}

func deviceTypeAnswer(h *db.Host) string {
	if h.DeviceType == nil || *h.DeviceType == "" || *h.DeviceType == string(devicetype.Unknown) {
		return ""
	}
	return devicetype.Label(devicetype.Type(*h.DeviceType))
}

func (s *SmartRunService) runPortSweep(ctx context.Context, host *db.Host) *ScanStage {
	profile := s.smart.stageWithProfile(ctx, host, stagePortExpansion)
	stage := &ScanStage{Stage: db.StagePorts, ScanType: scanTypeConnect, Ports: includeDiscoveryHints(profile.Ports),
		ProfileID: profile.ProfileID, runOptions: sweepPacing(profile.runOptions)}
	// Smart Scan must never inherit a full-range or unbounded port list.
	if profile.Ports == "" || !scanning.BoundedPortSpec(stage.Ports) ||
		scanning.ValidatePortSpecForScan(scanTypeConnect, stage.Ports) != nil {
		stage.Ports = includeDiscoveryHints(refreshPorts)
	}
	rawSockets := s.smart.rawSockets
	if rawSockets == nil {
		rawSockets = discovery.RawSocketsAvailable
	}
	if rawSockets() {
		stage.ScanType = scanTypeSYN
		if !scanning.HasUDPPorts(stage.Ports) {
			stage.Ports = "T:" + strings.TrimPrefix(stage.Ports, "T:") + ",U:" + runCommonUDPPorts
		}
	}
	return stage
}

func runServicesStage(keys []string) *ScanStage {
	var tcp, udp []string
	for _, key := range keys {
		port, protocol, _ := strings.Cut(key, "/")
		if protocol == db.ProtocolTCP && len(tcp) < runServicePortLimit {
			tcp = append(tcp, port)
		} else if protocol == scanTypeUDP && len(udp) < runServicePortLimit {
			udp = append(udp, port)
		}
	}
	stage := &ScanStage{Stage: db.StageServices, ScanType: scanTypeConnect, Ports: strings.Join(tcp, ","),
		runOptions: &db.ScanRunOptions{ServiceDetection: true}}
	if len(udp) == 0 {
		return stage
	}
	if len(tcp) == 0 {
		stage.ScanType, stage.Ports = scanTypeUDP, strings.Join(udp, ",")
	} else if discovery.RawSocketsAvailable() {
		stage.ScanType, stage.Ports = scanTypeSYN, "T:"+stage.Ports+",U:"+strings.Join(udp, ",")
	}
	return stage
}

func matchesRunAddress(run db.SmartRun, host *db.Host, knowledge db.ScanKnowledge) bool {
	return host.IPAddress.String() == run.Address && knowledge.Period == run.Period
}

func (s *SmartRunService) checkOutcomes(ctx context.Context, job uuid.UUID) (map[string]string, error) {
	return retryRunRead(ctx, func() (map[string]string, error) { return s.store.CheckOutcomes(ctx, job) })
}

func (s *SmartRunService) runFailure(ctx context.Context, stage string, job uuid.UUID, timedOut bool) string {
	messages := map[string]string{
		db.StagePorts:    "Could not check which ports are open.",
		db.StageServices: "Could not identify the services on the open ports.",
		db.StageIdentity: "Could not check the host name.",
		db.StageIdentify: "Could not check the device type.",
		db.StageOS:       "Could not identify the operating system.",
	}
	message := messages[stage]
	if job == uuid.Nil {
		return message + " The check could not be started."
	}
	if timedOut {
		return message + " The check ran out of time."
	}
	scan, err := retryRunRead(ctx, func() (*db.ScanJob, error) {
		return db.NewScanJobRepository(s.smart.database).GetByID(ctx, job)
	})
	if err != nil || scan.ErrorMessage == nil {
		return message
	}
	reason := strings.ToLower(*scan.ErrorMessage)
	switch {
	case strings.Contains(reason, "permission denied") || strings.Contains(reason, "requires root"):
		return message + " The scanner did not have permission."
	case strings.Contains(reason, "executable file not found") || strings.Contains(reason, "failed to start nmap"):
		return message + " The scanner could not start."
	}
	return message
}

func sweepPacing(options *db.ScanRunOptions) *db.ScanRunOptions {
	if options == nil {
		return nil
	}
	return &db.ScanRunOptions{
		Timing: options.Timing, MaxRetries: options.MaxRetries, MaxRatePPS: options.MaxRatePPS,
		HostTimeout: options.HostTimeout, ScanDelay: options.ScanDelay,
	}
}
