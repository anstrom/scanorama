package services

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/google/uuid"
)

func TestSmartRunReportShowsStageStatesAndCheckResults(t *testing.T) {
	before := runFacts{name: "host.example", role: "server"}
	report := newSmartRunReport(before)
	assert.Equal(t, "Server", report.BestAnswer)
	assert.Equal(t, runWaiting, report.Stages[0].State)
	report.Stages[0].State = db.RunRunning
	report.Stages[0].StartedAt = new(time.Now())
	report.Stages[1].State = db.RunDone
	report.skip(db.ScanDecision{Stage: db.StageIdentity}, before, probe.Evidence{})
	report.Stages[3].Reason = "Waiting for another scan of this host to finish."
	report.endUnfinished("The run was stopped.", db.RunStopped, time.Now().UTC())
	assert.Equal(t, db.RunStopped, report.Stages[0].State)
	assert.Empty(t, report.Stages[0].Result)
	assert.NotNil(t, report.Stages[0].DurationMS)
	assert.Equal(t, runNotStarted, report.Stages[3].State)
	assert.Empty(t, report.Stages[3].Reason)
	assert.Nil(t, report.Stages[3].FinishedAt)
	assert.Equal(t, "The run was stopped.", report.EndReason)
	assert.Equal(t, db.RunDone, report.Stages[1].State)
	assert.Equal(t, runSkipped, report.Stages[2].State)
	assert.Equal(t, "You named this host host.example.", report.Stages[2].Reason)

	check := report.plugin("roon.discovery")
	check.recordProbe(runNoReply)
	assert.Equal(t, "Roon Server did not reply.", check.Result)
	assert.NotContains(t, check.Result, "closed")
	check.recordProbe("answered|version 2.76")
	assert.Equal(t, runAnswered, check.Outcome)
	report.compare(before, false)
	assert.Empty(t, report.Changes)
	assert.Empty(t, report.Unchanged)
	assert.Nil(t, report.Stages[2].DurationMS)
	assert.Equal(t, "Roon Server answered: version 2.76.", check.Result)

	output, err := json.Marshal(report)
	require.NoError(t, err)
	assert.Contains(t, string(output), `"tcp":{"checked":0,"open":[],"new":[]}`)
	assert.Contains(t, string(output), `"scan_ids":[]`)
}

func TestSmartRunInterruptedStageKeepsItsSentence(t *testing.T) {
	report := newSmartRunReport(runFacts{})
	report.Stages[0].State = db.RunRunning
	report.endUnfinished("The server stopped before the run finished.", db.RunFailed, time.Now().UTC())
	assert.Equal(t, db.RunFailed, report.Stages[0].State)
	assert.Equal(t, "The check did not finish.", report.Stages[0].Result)
	assert.Equal(t, runNotStarted, report.Stages[1].State)
	assert.Empty(t, report.Stages[1].Reason)
}

func TestSmartRunPortSweepReportsUDPWithoutAReply(t *testing.T) {
	smart := &SmartScanService{rawSockets: func() bool { return true }}
	svc := &SmartRunService{smart: smart}
	plan := svc.runPortSweep(t.Context(), &db.Host{})
	require.Equal(t, scanTypeSYN, plan.ScanType)
	report := newSmartRunReport(runFacts{})
	step := report.stage(db.ScanDecision{Stage: db.StagePorts})
	step.recordPorts(plan, []*db.ScanResult{
		{Port: 22, Protocol: db.ProtocolTCP, State: db.PortStateOpen},
		{Port: 161, Protocol: db.ProtocolUDP, State: db.PortStateClosed},
	}, runFacts{}, scanning.RunPortTally{Answered: true, Saved: true, TCP: 1025, UDP: 12, UDPNoReply: 12})
	assert.Equal(t, []int{22}, step.TCP.Open)
	assert.Equal(t, []int{22}, step.TCP.New)
	assert.Equal(t, []int{}, step.UDP.Open)
	assert.Equal(t, 12, step.UDP.Checked)
	require.Len(t, step.Checks, 2)
	assert.Equal(t, runNoReply, step.Checks[1].Outcome)
	assert.NotContains(t, step.Result, "closed")
	smart.rawSockets = func() bool { return false }
	assert.Equal(t, scanTypeConnect, svc.runPortSweep(t.Context(), &db.Host{}).ScanType)
}

func TestSmartRunCombinesDirectProductChanges(t *testing.T) {
	report := newSmartRunReport(runFacts{})
	step := report.stage(db.ScanDecision{Stage: runPluginStage})
	step.recordProductChange("", "Product A")
	assert.Equal(t, "new", step.productChange)
	step.recordProductChange("Product B", "Product B")
	assert.Equal(t, "new", step.productChange)
	step.recordProductChange("Product B", "Product B 2")
	assert.Equal(t, runChanged, step.productChange)
}

func TestSmartRunReportsIndividualChanges(t *testing.T) {
	closed, opened := portKey{22, db.ProtocolTCP}, portKey{9330, db.ProtocolTCP}
	before := runFacts{ports: []portKey{closed}, softwareByID: map[string]string{"removed": "Old app", "app": "App 1"}}
	report := newSmartRunReport(before)
	stage := report.stage(db.ScanDecision{Stage: db.StagePorts})
	stage.State = db.RunDone
	stage.TCP.Open = []int{opened.port}
	stage.scanned = []scanning.RunPortRange{
		{Protocol: db.ProtocolTCP, State: db.PortStateClosed, First: closed.port, Last: closed.port},
	}
	report.compare(before, true)
	assert.Equal(t, []SmartRunChange{
		{Label: "Ports", Value: "22/tcp closed", OldValue: new("22/tcp open")},
		{Label: "Ports", Value: "9330/tcp open"},
	}, report.Changes)
}

func TestSmartRunReportsOnlyChecksRecordedForThisJob(t *testing.T) {
	stage := SmartRunStage{ID: db.StageServices}
	stage.describeChecks(runFacts{}, map[string]string{
		"greeting/tcp/22": "answered|OpenSSH 9.2", "service_match/tcp/9330": "asked|No match.",
		"web_page/tcp/80": "answered|Media library", "certificate/tcp/443": "answered|media.example",
	})
	require.Len(t, stage.Checks, 4)
	assert.Equal(t, "OpenSSH 9.2 on port 22 and Media library on port 80. Port 9330 did not say what it is.",
		stage.Result)
	assert.Equal(t, 443, stage.Checks[2].Ports[0].Port)
	name := SmartRunStage{ID: db.StageIdentity}
	names := map[string]string{"dns": "answered|new.example", "snmp": "asked|"}
	name.describeChecks(runFacts{name: "old.example"}, names)
	require.Len(t, name.Checks, 3)
	assert.Equal(t, "new.example", name.Checks[0].Result)
	assert.Equal(t, runNotAsked, name.Checks[1].Outcome)
	assert.Equal(t, "No name was recorded from this check.", name.Checks[2].Result)
	os := SmartRunStage{ID: db.StageOS}
	os.describeChecks(runFacts{}, map[string]string{"os_fingerprint": "answered|Linux"})
	assert.Equal(t, "Linux", os.Checks[0].Result)
	assert.NotEmpty(t, os.Checks[1].Reason)
	silent := SmartRunStage{ID: db.StageOS}
	silent.describeChecks(runFacts{}, nil)
	assert.Equal(t, "The scan recorded no network comparison.", silent.Checks[0].Reason)
}

type runJobStates struct {
	refreshStore
	state string
}

func (r runJobStates) ScanStates(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	return map[uuid.UUID]string{ids[0]: r.state}, nil
}

func TestSmartRunRecognizesItsOwnStageLimit(t *testing.T) {
	for _, state := range []string{db.ScanJobStatusPending, db.ScanJobStatusRunning} {
		synctest.Test(t, func(t *testing.T) {
			stopped := 0
			svc := &SmartRunService{store: &runFaultStore{}, jobs: runJobStates{state: state},
				stopJob: func(context.Context, uuid.UUID, ...string) error { stopped++; return nil }}
			job := uuid.New()
			err := svc.waitJob(t.Context(), uuid.New(), job, &SmartRunReport{})
			require.Error(t, err)
			assert.Equal(t, 1, stopped)
			assert.True(t, svc.ranOutOfTime(t.Context(), job, err))
		})
	}
}

func TestSmartRunSpecificReasonsAndHeading(t *testing.T) {
	now := time.Now()
	previous := now.Add(-72 * time.Hour)
	closed := runFacts{portStates: map[portKey]string{{631, db.ProtocolTCP}: db.PortStateClosed}}
	assert.Equal(t, "TCP port 631 is closed.", pluginSkipReason("hp.printer", closed, probe.Evidence{}))
	assert.Equal(t, "Nothing on this host called for this product check.",
		pluginSkipReason("ubiquiti.discovery", runFacts{}, probe.Evidence{}))
	assert.Equal(t, "Last checked 3 days ago.",
		runStepReason(db.ScanDecision{Stage: db.StagePorts}, runFacts{}, runFacts{lastPorts: &previous}, now))
	assert.Equal(t, "Server running Debian 12 with Roon Server 2.76",
		(runFacts{role: "server", os: "Debian 12", software: []string{"Roon Server 2.76"}}).bestAnswer())
}

func TestSmartRunDoesNotCountUnansweredPortSweep(t *testing.T) {
	step := SmartRunStage{ID: db.StagePorts, TCP: emptyRunPorts(), UDP: emptyRunPorts()}
	plan := &ScanStage{Stage: db.StagePorts, ScanType: scanTypeConnect, Ports: "1-1024"}
	step.recordPorts(plan, nil, runFacts{}, scanning.RunPortTally{})
	assert.Zero(t, step.TCP.Checked)
	assert.Equal(t, "The host did not answer.", step.Result)
	assert.Empty(t, step.Change)
}

func TestSmartRunRetriesTransientWrite(t *testing.T) {
	calls := 0
	err := retrySmartRun(t.Context(), func() error {
		calls++
		if calls == 1 {
			return fmt.Errorf("temporary database outage")
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 2, calls)
}

func TestSmartRunDistinguishesUDPRepliesFromSilence(t *testing.T) {
	step := SmartRunStage{ID: db.StagePorts, TCP: emptyRunPorts(), UDP: emptyRunPorts()}
	plan := &ScanStage{Stage: db.StagePorts, ScanType: scanTypeSYN}
	step.recordPorts(plan, nil, runFacts{}, scanning.RunPortTally{
		Answered: true, Saved: true, UDP: 5, UDPClosed: 2, UDPNoReply: 3,
	})
	assert.Contains(t, step.Result, "2 UDP ports are closed.")
	assert.Contains(t, step.Result, "3 UDP ports did not reply.")
}

type runJobsReader struct {
	refreshStore
	read func() ([]uuid.UUID, error)
}

func (r runJobsReader) Jobs(context.Context, []uuid.UUID) ([]uuid.UUID, error) { return r.read() }

type runFaultStore struct {
	smartRunStore
	saves, checks int
}

func (f *runFaultStore) Save(ctx context.Context, run uuid.UUID, state string, report []byte, silent bool) error {
	f.saves++
	if f.saves == 1 {
		return fmt.Errorf("temporary write failure")
	}
	if f.smartRunStore == nil {
		return nil
	}
	return f.smartRunStore.Save(ctx, run, state, report, silent)
}

func (f *runFaultStore) CheckOutcomes(ctx context.Context, job uuid.UUID) (map[string]string, error) {
	f.checks++
	if f.checks == 1 {
		return nil, fmt.Errorf("temporary check read failure")
	}
	return f.smartRunStore.CheckOutcomes(ctx, job)
}

func TestSmartRunQueueChecksJobsUnderAddressLock(t *testing.T) {
	const address = "192.0.2.1"
	smart := &SmartScanService{}
	svc := &SmartRunService{smart: smart}
	calls := 0
	svc.jobs = runJobsReader{read: func() ([]uuid.UUID, error) {
		lock := smart.autoQueueLock(address)
		if lock.TryLock() {
			lock.Unlock()
			t.Error("the job check ran outside the address lock")
		}
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("temporary jobs read failure")
		}
		return []uuid.UUID{uuid.New()}, nil
	}}
	_, _, _, err := svc.queueRunStage(t.Context(), db.SmartRun{Address: address}, &db.Host{},
		db.ScanKnowledge{}, &SmartRunReport{}, db.ScanDecision{}, runFacts{}, runFacts{})
	require.ErrorIs(t, err, errSmartRunBusy)
	assert.Equal(t, 2, calls)
}

func TestSmartRunSaveRecoversFromOneFailedWrite(t *testing.T) {
	store := &runFaultStore{}
	svc := &SmartRunService{store: store}
	require.NoError(t, svc.save(t.Context(), uuid.New(), db.RunDone, &SmartRunReport{}))
	assert.Equal(t, 2, store.saves)
}

func TestSmartRunShowsTimeoutAndKeepsHostNameCase(t *testing.T) {
	step := SmartRunStage{ID: db.StagePorts}
	step.recordPorts(&ScanStage{Stage: db.StagePorts}, nil, runFacts{}, scanning.RunPortTally{TimedOut: true})
	assert.Equal(t, db.RunFailed, step.State)
	assert.Equal(t, "The port check ran out of time.", step.Result)
	assert.Equal(t, "media.example", (runFacts{name: "media.example"}).bestAnswer())
	assert.Equal(t, unknownRunService, func() string {
		_, text := runCheckResult("answered|", "No answer was recorded.")
		return text
	}())
}

func TestSmartRunUsesBestServiceAnswerAndSanitizedClues(t *testing.T) {
	report := newSmartRunReport(runFacts{})
	step := report.stage(db.ScanDecision{Stage: db.StageServices})
	step.describeServiceChecks(runFacts{}, map[string]string{
		"greeting/tcp/22": "answered|OpenSSH 9.2", "service_match/tcp/22": "answered|ssh",
	})
	assert.Equal(t, "OpenSSH 9.2 on port 22.", step.Result)
	host := &db.Host{DeviceTypeEvidence: db.JSONB(`[{"source":"os_guess","detail":"Linux 4.15 - 5.19 (92%)"}]`)}
	answer := identity.HostIdentity{OS: identity.OSAnswer{Answer: identity.Answer{
		Shown: &identity.Shown{Family: new("Linux")},
	}}}
	facts := snapshotRunFacts(host, answer, db.HostName{})
	assert.NotContains(t, facts.roleEvidence, "92%")
}

type idleEnqueuer struct{}

func (idleEnqueuer) Enqueue(context.Context, uuid.UUID) (*db.Scan, error) { return nil, nil }

func TestSmartRunRefusalsNameTheirReason(t *testing.T) {
	svc := &SmartRunService{smart: &SmartScanService{dispatcher: idleEnqueuer{}}, server: t.Context(),
		active: make(map[uuid.UUID]*activeSmartRun)}
	host, run := uuid.New(), uuid.New()
	_, _, err := svc.reserve(host, run)
	require.NoError(t, err)
	var conflict *SmartRunConflictError
	_, _, err = svc.reserve(host, uuid.New())
	require.ErrorAs(t, err, &conflict)
	assert.True(t, apierrors.IsConflict(err))
	assert.Equal(t, SmartRunActive, conflict.Reason)
	assert.Equal(t, run, conflict.RunID)
	for range smartRunLimit - 1 {
		_, _, err = svc.reserve(uuid.New(), uuid.New())
		require.NoError(t, err)
	}
	_, _, err = svc.reserve(uuid.New(), uuid.New())
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, SmartRunLimit, conflict.Reason)
	assert.Equal(t, uuid.Nil, conflict.RunID)
}

// A stop of one run races with that run ending and the next one starting.
func TestSmartRunStopNeverCancelsTheNextRun(t *testing.T) {
	svc := &SmartRunService{smart: &SmartScanService{dispatcher: idleEnqueuer{}}, server: t.Context(),
		active: make(map[uuid.UUID]*activeSmartRun)}
	host := uuid.New()
	for range 2000 {
		shown, next := uuid.New(), uuid.New()
		_, first, err := svc.reserve(host, shown)
		require.NoError(t, err)
		var nextCtx context.Context
		var second *activeSmartRun
		var work sync.WaitGroup
		work.Go(func() {
			svc.release(host, first)
			nextCtx, second, err = svc.reserve(host, next)
		})
		_, stopErr := svc.cancelRun(host, shown)
		work.Wait()
		require.NoError(t, err)
		require.NoError(t, nextCtx.Err(), "the stop cancelled the run that followed")
		var conflict *SmartRunConflictError
		if stopErr != nil {
			require.ErrorAs(t, stopErr, &conflict)
			require.Equal(t, next, conflict.RunID)
		}
		svc.release(host, second)
	}
}

type runRecoveryStore struct {
	smartRunStore
	recover func(uuid.UUID) error
}

func (s runRecoveryStore) InterruptHost(_ context.Context, host uuid.UUID) error {
	return s.recover(host)
}

func TestSmartRunOrphanRecoveryDoesNotBlockOtherHosts(t *testing.T) {
	first, second := uuid.New(), uuid.New()
	entered, release := make(chan struct{}), make(chan struct{})
	store := runRecoveryStore{recover: func(host uuid.UUID) error {
		if host == first {
			close(entered)
			<-release
		}
		return nil
	}}
	svc := &SmartRunService{store: store, server: t.Context()}
	done := make(chan error, 1)
	go func() { done <- svc.closeOrphan(t.Context(), first) }()
	t.Cleanup(func() {
		close(release)
		assert.NoError(t, <-done)
	})
	<-entered
	other := make(chan error, 1)
	go func() { other <- svc.closeOrphan(t.Context(), second) }()
	select {
	case err := <-other:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("recovery for one host held up a different host")
	}
}

func TestSmartRunShowsWaitingAndSeparateOSReasons(t *testing.T) {
	report := newSmartRunReport(runFacts{})
	decision := db.ScanDecision{Stage: db.StagePorts}
	report.waitForHostScan(decision)
	assert.Equal(t, "Waiting for another scan of this host to finish.", report.Stages[0].Reason)
	decision = db.ScanDecision{Stage: db.StageOS,
		Reason: "The operating system is already known directly or was set by a user."}
	report.skip(decision, runFacts{osSetByUser: true}, probe.Evidence{})
	assert.Equal(t, "You set the operating system.", report.stage(decision).Reason)
	report.skip(decision, runFacts{}, probe.Evidence{})
	assert.Equal(t, "The device already reported its operating system.", report.stage(decision).Reason)
}

func TestSmartRunSummaryOnlyIncludesCheckedFacts(t *testing.T) {
	before := runFacts{name: "fixture.example", os: "Linux", role: "server",
		ports:          []portKey{{22, db.ProtocolTCP}, {443, db.ProtocolTCP}},
		servicesByPort: map[portKey]string{{22, "tcp"}: "ssh"}}
	report := newSmartRunReport(before)
	report.skip(db.ScanDecision{Stage: db.StageIdentity}, before, probe.Evidence{})
	os := report.stage(db.ScanDecision{Stage: db.StageOS})
	os.State, os.observed = db.RunFailed, &runFacts{}
	ports := report.stage(db.ScanDecision{Stage: db.StagePorts})
	ports.State, ports.TCP.Open = db.RunDone, []int{22}
	report.compare(before, true)
	assert.Empty(t, report.Changes)
	assert.Equal(t, []SmartRunChange{
		{Label: "Name", Value: before.name, OldValue: &before.name},
		{Label: "Ports", Value: "22/tcp open", OldValue: new("22/tcp open")},
	}, report.Unchanged)
}

func TestSmartRunNamesOneDeviceType(t *testing.T) {
	guest := runFacts{role: "virtual machine"}
	typed := runFacts{role: "server", roleSetByUser: true}
	const step = "The device type is virtual machine."
	later := step + " Later in the run, the type was server."
	for _, tc := range []struct {
		name               string
		before, last       runFacts
		identified         bool
		headline, result   string
		changes, unchanged []SmartRunChange
	}{
		// The last facts can come from any later step, also from one that did not finish.
		{"changed by a later step", guest, runFacts{role: "server"}, true, "Server", later,
			[]SmartRunChange{{Label: "Device type", Value: "server", OldValue: new("virtual machine")}}, nil},
		{"unchanged", guest, guest, true, "Virtual machine", step, nil,
			[]SmartRunChange{{Label: "Device type", Value: "virtual machine", OldValue: new("virtual machine")}}},
		{"set by the user during the run", guest, typed, true, "Server", step, nil, nil},
		{"stopped before the check", guest, guest, false, "Virtual machine", "", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := newSmartRunReport(tc.before)
			stage := report.stage(db.ScanDecision{Stage: db.StageIdentify, Variant: db.VariantFull})
			if tc.identified {
				stage.State, stage.observed = db.RunDone, &guest
				stage.Result, stage.Change = stepAnswer(db.StageIdentify, tc.before, guest)
			}
			report.know(tc.last)
			report.compare(tc.before, false)
			assert.Equal(t, tc.headline, report.BestAnswer)
			assert.Equal(t, tc.result, stage.Result)
			if tc.result == step {
				assert.Equal(t, runSame, stage.Change)
			} else {
				assert.Empty(t, stage.Change)
			}
			assert.ElementsMatch(t, tc.changes, report.Changes)
			assert.ElementsMatch(t, tc.unchanged, report.Unchanged)
		})
	}
}

func TestSmartRunSummaryLeavesOutATypeSetBeforeTheCheck(t *testing.T) {
	guest, typed := runFacts{role: "virtual machine"}, runFacts{role: "server", roleSetByUser: true}
	for _, tc := range []struct {
		before    runFacts
		unchanged int
	}{{guest, 0}, {typed, 1}} {
		report := newSmartRunReport(tc.before)
		report.skip(db.ScanDecision{Stage: db.StageIdentify, Variant: db.VariantFull}, typed, probe.Evidence{})
		report.know(typed)
		report.compare(tc.before, true)
		assert.Empty(t, report.Changes)
		assert.Len(t, report.Unchanged, tc.unchanged)
	}
}

func TestSmartRunAnswerKeepsProductSpelling(t *testing.T) {
	for _, name := range []string{"iPhone", "eero 6"} {
		assert.Equal(t, name+" running iOS", runFacts{hardware: name, role: "phone", os: "iOS"}.bestAnswer())
	}
	for typ, want := range map[string]string{"tv_media": "TV / media", "nas": "NAS", "iot": "IoT",
		"voip": "VoIP phone", "virtual_machine": "virtual machine"} {
		assert.Equal(t, want, deviceTypeAnswer(&db.Host{DeviceType: &typ}))
	}
}

func TestSmartRunChangeOnlyAppearsOnCompletion(t *testing.T) {
	report := newSmartRunReport(runFacts{})
	for _, stage := range report.Stages {
		assert.Empty(t, stage.Change)
	}
	step := report.stage(db.ScanDecision{Stage: runPluginStage})
	step.State = db.RunRunning
	step.StartedAt = new(time.Now())
	step.recordProductChange("", "Example product")
	assert.Empty(t, step.Change)
	report.finishPlugins()
	assert.Equal(t, "new", step.Change)
}

func TestSmartRunKeepsPartialAnswersWhenServiceCheckTimesOut(t *testing.T) {
	step := SmartRunStage{ID: db.StageServices, State: db.RunDone, Result: "Port 22 replied.", Change: runSame}
	step.recordPorts(&ScanStage{Stage: db.StageServices}, nil, runFacts{}, scanning.RunPortTally{TimedOut: true})
	assert.Equal(t, db.RunFailed, step.State)
	assert.Empty(t, step.Change)
	assert.Equal(t, "The check ran out of time. Port 22 replied.", step.Result)
}

func TestSmartRunDoesNotPromoteClueWhenStrongestWasHidden(t *testing.T) {
	host := &db.Host{DeviceTypeEvidence: db.JSONB(`[
		{"source":"os_guess","detail":"Linux 4.15 - 5.19 (92%)"}, {"source":"vendor","detail":"Example"}]`)}
	facts := snapshotRunFacts(host, identity.HostIdentity{}, db.HostName{})
	assert.Empty(t, facts.roleEvidence)
	require.Len(t, facts.roleClues, 1)
	assert.Equal(t, "Example", facts.roleClues[0].Detail)
	report := newSmartRunReport(runFacts{})
	decision := db.ScanDecision{Stage: db.StageOS, Reason: db.RunReasonKnownOS}
	report.skip(decision, runFacts{osSetByUser: true}, probe.Evidence{})
	assert.Equal(t, "You set the operating system.", report.stage(db.ScanDecision{Stage: db.StageOS}).Reason)
}

func TestSmartRunShowsDeviceInformationChecks(t *testing.T) {
	report := newSmartRunReport(runFacts{})
	for _, check := range report.stage(db.ScanDecision{Stage: runPluginStage}).Checks {
		switch check.ID {
		case "airplay.info":
			assert.Contains(t, check.Description, "Asks TCP port 7000")
		case "cast.info":
			assert.Contains(t, check.Description, "Asks TCP port 8443 over HTTPS")
		}
	}
	require.NotNil(t, report.plugin("airplay.info"))
	require.NotNil(t, report.plugin("cast.info"))
	hue := report.plugin("hue.info")
	require.NotNil(t, hue)
	assert.Contains(t, hue.Description, "Asks TCP port 80 over HTTP")
	assert.Contains(t, hue.Description, "It reads /api/config once without signing in.")
	hue.recordProbe("answered|BSB002, software version 1978827000")
	assert.Equal(t, "Hue bridge information answered: BSB002, software version 1978827000.", hue.Result)
}
