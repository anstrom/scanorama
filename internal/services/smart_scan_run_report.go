package services

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment"
	"github.com/anstrom/scanorama/internal/enrichment/plugins"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/scanning"
)

const (
	runWaiting      = "waiting"
	runSkipped      = "skipped"
	runNotStarted   = "not_started"
	runPluginStage  = "product_checks"
	runNotAsked     = "not_asked"
	runAsked        = "asked"
	runAnswered     = "answered"
	runNoReply      = "no_reply"
	runKnown        = "known"
	runNew          = "new"
	runSame         = "same"
	runChanged      = "changed"
	runServiceMatch = "service_match"
)

type SmartRunResponse struct {
	ID     uuid.UUID `json:"id"`
	HostID uuid.UUID `json:"host_id"`
	// Address is the one the run scanned. The host may hold another by now.
	Address    string     `json:"address"`
	State      string     `json:"state" enums:"running,done,failed,stopped,interrupted"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at" extensions:"x-nullable"`
	SmartRunReport
}

type SmartRunReport struct {
	Reason          string           `json:"reason"`
	BestAnswer      string           `json:"best_answer"`
	EndReason       string           `json:"end_reason,omitempty"`
	Stages          []SmartRunStage  `json:"stages"`
	Changes         []SmartRunChange `json:"changes"`
	Unchanged       []SmartRunChange `json:"unchanged"`
	presenceChecked bool
	silent          bool
	latest          runFacts
}

type SmartRunChange struct {
	Label    string  `json:"label"`
	Value    string  `json:"value"` // An empty value means the item was removed.
	OldValue *string `json:"old_value,omitempty"`
}

type SmartRunPortResult struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Outcome  string `json:"outcome"`
	Result   string `json:"result"`
}

type SmartRunStage struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	// A stage the user's stop interrupted is stopped. One the run ended before
	// is not_started, without a reason.
	State      string     `json:"state" enums:"waiting,running,done,skipped,failed,stopped,not_started"`
	StartedAt  *time.Time `json:"started_at" extensions:"x-nullable"`
	FinishedAt *time.Time `json:"finished_at" extensions:"x-nullable"`
	DurationMS *int64     `json:"duration_ms" extensions:"x-nullable"`
	Reason     string     `json:"reason"`
	Result     string     `json:"result"`
	// Change is empty until the stage completes successfully.
	Change        string          `json:"change" enums:",new,changed,same"`
	ScanIDs       []uuid.UUID     `json:"scan_ids"`
	TCP           SmartRunPorts   `json:"tcp"`
	UDP           SmartRunPorts   `json:"udp"`
	Checks        []SmartRunCheck `json:"checks"`
	observed      *runFacts
	services      map[portKey]string // what answered on each port, by its plain name
	scanned       []scanning.RunPortRange
	userKept      bool
	timedOut      bool
	portTally     *scanning.RunPortTally
	productChange string
}

type SmartRunPorts struct {
	Checked int   `json:"checked"`
	Open    []int `json:"open"`
	New     []int `json:"new"`
}

type SmartRunCheck struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Outcome     string               `json:"outcome" enums:"asked,not_asked,no_reply,answered,known"`
	Result      string               `json:"result"`
	Reason      string               `json:"reason,omitempty"`
	Ports       []SmartRunPortResult `json:"ports,omitempty"`
	failed      bool
}

func smartRunResponse(run db.SmartRun, report SmartRunReport) SmartRunResponse {
	return SmartRunResponse{ID: run.ID, HostID: run.HostID, Address: run.Address, State: run.State,
		StartedAt: run.StartedAt, FinishedAt: run.FinishedAt, SmartRunReport: report}
}

func newSmartRunReport(facts runFacts) SmartRunReport {
	r := SmartRunReport{Reason: "You started this Smart Scan.", BestAnswer: facts.bestAnswer(), latest: facts,
		Changes: []SmartRunChange{}, Unchanged: []SmartRunChange{}}
	for _, q := range [][2]string{
		{db.StagePorts, "Which ports are open?"},
		{db.StageServices, "What runs on them?"},
		{db.StageIdentity, "What is it called?"},
		{db.StageIdentify, "What kind of device is it?"},
		{runPluginStage, "Which products can answer directly?"},
		{db.StageOS, "Which operating system does it run?"},
	} {
		r.Stages = append(r.Stages, SmartRunStage{ID: q[0], Question: q[1], State: runWaiting,
			TCP: emptyRunPorts(), UDP: emptyRunPorts(), Checks: []SmartRunCheck{}, ScanIDs: []uuid.UUID{}})
	}
	stage := r.stage(db.ScanDecision{Stage: runPluginStage})
	for p := range plugins.All() {
		stage.Checks = append(stage.Checks, SmartRunCheck{ID: p.ID, Name: p.Name,
			Description: p.Description, Outcome: runNotAsked})
	}
	return r
}

func emptyRunPorts() SmartRunPorts { return SmartRunPorts{Open: []int{}, New: []int{}} }

func (r *SmartRunReport) stage(d db.ScanDecision) *SmartRunStage {
	id := d.Stage
	if id == db.StageIdentify && d.Variant != db.VariantFull {
		id = runPluginStage
	}
	i := slices.IndexFunc(r.Stages, func(s SmartRunStage) bool { return s.ID == id })
	return &r.Stages[i]
}

func (r *SmartRunReport) plugin(id string) *SmartRunCheck {
	step := r.stage(db.ScanDecision{Stage: runPluginStage})
	i := slices.IndexFunc(step.Checks, func(c SmartRunCheck) bool { return c.ID == id })
	return &step.Checks[i]
}

func (r *SmartRunReport) skip(d db.ScanDecision, facts runFacts, factsForPlugin probe.Evidence) {
	stage := r.stage(d)
	if stage.ID == runPluginStage {
		r.plugin(d.Variant).Reason = pluginSkipReason(d.Variant, facts, factsForPlugin)
		return
	}
	stage.State, stage.Reason, stage.Change = runSkipped, d.Reason, ""
	if d.Stage == db.StageOS && d.Reason == db.RunReasonKnownOS {
		stage.Reason = "The device already reported its operating system."
		if facts.osSetByUser {
			stage.Reason = "You set the operating system."
			stage.userKept = true
		}
	}
	if d.Stage == db.StageIdentity && facts.name != "" {
		stage.Reason = "You named this host " + facts.name + "."
		stage.userKept = true
	}
	if d.Stage == db.StageIdentify && d.Variant == db.VariantFull && facts.role != "" {
		stage.Reason = "You set the device type to " + facts.role + "."
		stage.userKept = true
	}
}

func (r *SmartRunReport) finishPlugins() {
	stage := r.stage(db.ScanDecision{Stage: runPluginStage})
	if stage.FinishedAt != nil || stage.State == runSkipped {
		return
	}
	if stage.StartedAt == nil {
		stage.State, stage.Reason = runSkipped, "No direct product checks applied."
		return
	}
	now := time.Now().UTC()
	stage.State, stage.Result = db.RunDone, ""
	stage.FinishedAt, stage.DurationMS = &now, new(now.Sub(*stage.StartedAt).Milliseconds())
	var results []string
	for i := range stage.Checks {
		check := &stage.Checks[i]
		if check.failed {
			stage.State = db.RunFailed
		}
		if check.Result != "" && (check.Outcome != runNotAsked || check.failed) {
			results = append(results, check.Result)
		}
	}
	stage.Result = strings.Join(results, " ")
	if stage.State == db.RunDone {
		stage.Change = stage.productChange
		if stage.Change == "" {
			stage.Change = runSame
		}
	}
}

// endUnfinished closes the stages of a run that ended early. The stage under
// way becomes running: stopped when the user stopped it, otherwise failed.
func (r *SmartRunReport) endUnfinished(reason, running string, at time.Time) {
	r.EndReason = reason
	for i := range r.Stages {
		stage := &r.Stages[i]
		switch stage.State {
		case runWaiting:
			stage.State, stage.Reason, stage.Result = runNotStarted, "", ""
		case db.RunRunning:
			stage.State, stage.Result, stage.Change = running, "", ""
			if running == db.RunFailed {
				stage.Result = "The check did not finish."
			}
			stage.FinishedAt = &at
			if stage.StartedAt != nil {
				stage.DurationMS = new(at.Sub(*stage.StartedAt).Milliseconds())
			}
		}
		for j := range stage.Checks {
			check := &stage.Checks[j]
			if check.Outcome == runNotAsked && check.Reason == "" {
				check.Reason = "The run ended before this request was sent."
			}
		}
	}
}

func (c *SmartRunCheck) recordProbe(raw string) {
	outcome, value, _ := strings.Cut(raw, "|")
	switch outcome {
	case runAnswered:
		c.Outcome, c.Result = runAnswered, c.Name+" replied."
		if value != "" {
			c.Result = c.Name + " answered: " + value + "."
		}
	case runNoReply:
		c.Outcome, c.Result = runNoReply, c.Name+" did not reply."
	case runAsked:
		c.Outcome, c.Result = runAsked, "The request did not produce a usable answer."
	}
}

func (step *SmartRunStage) recordPorts(
	stage *ScanStage, rows []*db.ScanResult, before runFacts, tally scanning.RunPortTally,
) {
	if tally.TimedOut {
		defer step.markTimeout(stage.Stage)
	}
	step.scanned = append(step.scanned, tally.Ranges...)
	if stage.Stage == db.StagePorts && !tally.Answered && len(rows) == 0 {
		step.Result, step.Change = "The host did not answer.", ""
		return
	}
	if stage.Stage == db.StagePorts && !tally.Saved && len(rows) == 0 {
		step.Result, step.Change = "The host answered, but no port results were saved.", ""
		return
	}
	step.TCP.Checked += tally.TCP
	step.UDP.Checked += tally.UDP
	for _, row := range rows {
		step.scanned = append(step.scanned, scanning.RunPortRange{
			Protocol: row.Protocol, State: row.State, First: row.Port, Last: row.Port,
		})
		if row.State != db.PortStateOpen {
			continue
		}
		ports := &step.TCP
		if row.Protocol == scanTypeUDP {
			ports = &step.UDP
		}
		ports.Open = append(ports.Open, row.Port)
		if !slices.Contains(before.ports, portKey{row.Port, row.Protocol}) {
			ports.New = append(ports.New, row.Port)
		}
	}
	slices.Sort(step.TCP.Open)
	slices.Sort(step.TCP.New)
	slices.Sort(step.UDP.Open)
	slices.Sort(step.UDP.New)
	step.TCP.Open = slices.Compact(step.TCP.Open)
	step.TCP.New = slices.Compact(step.TCP.New)
	step.UDP.Open = slices.Compact(step.UDP.Open)
	step.UDP.New = slices.Compact(step.UDP.New)
	if stage.Stage == db.StagePorts {
		step.describePortSweep(stage.ScanType, tally)
	}
}

func (step *SmartRunStage) recordProductChange(before, after string) {
	change := runChange(before, after)
	if step.productChange == "" || change == runChanged || step.productChange == runSame {
		step.productChange = change
	}
}

func (step *SmartRunStage) describePortSweep(scanType string, tally scanning.RunPortTally) {
	step.Result = "Found " + countOf(len(step.TCP.Open), "open TCP port") + "."
	name, description := "TCP connection", scanning.RunTCPConnectDescription
	if scanType == scanTypeSYN {
		name, description = "TCP connection check", scanning.RunTCPSYNDescription
	}
	outcome := askedOrAnswered(len(step.TCP.Open))
	if slices.ContainsFunc(tally.Ranges, func(r scanning.RunPortRange) bool {
		return r.Protocol == db.ProtocolTCP && r.State == db.PortStateClosed
	}) {
		outcome = runAnswered
	}
	step.addCheck("tcp", name, description, outcome, step.Result)
	if step.UDP.Checked == 0 {
		return
	}
	var lines []string
	outcome = runAsked
	if open := len(step.UDP.Open); open > 0 {
		lines = append(lines, countOf(open, "UDP port")+" replied.")
		outcome = runAnswered
	}
	if closed := tally.UDPClosed; closed > 0 {
		verb := " are"
		if closed == 1 {
			verb = " is"
		}
		lines = append(lines, countOf(closed, "UDP port")+verb+" closed.")
		outcome = runAnswered
	}
	if tally.UDPNoReply > 0 {
		lines = append(lines, countOf(tally.UDPNoReply, "UDP port")+" did not reply.")
		if outcome == runAsked {
			outcome = runNoReply
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "The UDP results were inconclusive.")
	}
	result := strings.Join(lines, " ")
	step.Result += " " + result
	step.addCheck("udp", "UDP probe", scanning.RunUDPDescription, outcome, result)
}

// askedOrAnswered is the outcome of a check of ports of which answered replied.
func askedOrAnswered(answered int) string {
	if answered > 0 {
		return runAnswered
	}
	return runAsked
}

// countOf writes a number with its noun, as in "1 port" and "2 ports".
func countOf(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

type runFacts struct {
	name, nameSource                 string
	role, roleEvidence, hardware, os string
	osSetByUser, roleSetByUser       bool
	roleClues                        []devicetype.Evidence
	software                         []string
	softwareByID                     map[string]string
	softwareSource                   map[string]string
	hardwareSource                   string
	ports                            []portKey
	productReplies                   map[string]string
	portStates                       map[portKey]string
	// servicesByPort are the stored names, which can be the usual ones for the
	// port numbers. confirmed are the last ones a reply gave.
	servicesByPort, confirmed map[portKey]string
	products                  map[portKey]runProduct
	lastPorts                 *time.Time
}

func snapshotRunFacts(host *db.Host, answer identity.HostIdentity, name db.HostName) runFacts {
	facts := runFacts{role: deviceTypeAnswer(host), roleSetByUser: typeSetByUser(host),
		productReplies: make(map[string]string),
		softwareByID:   make(map[string]string), softwareSource: make(map[string]string),
		portStates:     make(map[portKey]string),
		servicesByPort: make(map[portKey]string), products: make(map[portKey]runProduct),
		lastPorts: host.LastPortScanAt}
	if name.DisplayNameSource != string(SourceIP) {
		facts.name, facts.nameSource = name.DisplayName, name.DisplayNameSource
	}
	if identifiedHardware(answer.Hardware.Shown) {
		facts.hardware = answer.Hardware.Shown.Label
		if answer.Hardware.Evidence != nil {
			facts.hardwareSource = answer.Hardware.Evidence.Source
			facts.setProductReply(facts.hardwareSource, facts.hardware)
		}
	}
	if answer.OS.Shown != nil {
		facts.os = answer.OS.Shown.Label
		facts.osSetByUser = answer.OS.Source != nil && *answer.OS.Source == identity.SourceOperator
	}
	for i := range answer.Software {
		facts.addSoftware(&answer.Software[i])
	}
	facts.captureRoleClues(host, answer.OS.Shown)
	for _, p := range host.Ports {
		key := portKey{p.Port, p.Protocol}
		facts.portStates[key] = p.State
		if p.State == db.PortStateOpen {
			facts.ports = append(facts.ports, portKey{p.Port, p.Protocol})
			if identifiesService(p.Service) {
				facts.servicesByPort[key] = p.Service
			}
		}
	}
	slices.Sort(facts.software)
	facts.software = slices.Compact(facts.software)
	return facts
}

// identifiedHardware leaves out the maker of a network adapter, which is no
// device, and models that are only suggested.
func identifiedHardware(shown *identity.Shown) bool {
	if shown == nil {
		return false
	}
	switch identity.AnswerState(shown.State) {
	case identity.AnswerAccepted, identity.AnswerReported, identity.AnswerDisputed:
		return true
	}
	return false
}

func (f *runFacts) captureRoleClues(host *db.Host, shown *identity.Shown) {
	if host.DeviceTypeSource != nil && devicetype.UserDecided(*host.DeviceTypeSource) {
		f.roleEvidence = "You set the device type."
	} else {
		family := ""
		if shown != nil && shown.Family != nil {
			family = *shown.Family
		}
		f.roleClues = devicetype.DisplayEvidence(host.DeviceTypeEvidence, family)
		if len(f.roleClues) > 0 && f.roleClues[0].Detail != "" && clueNames[f.roleClues[0].Source] != "" {
			f.roleEvidence = fmt.Sprintf("The strongest clue was the %s: %s.",
				clueNames[f.roleClues[0].Source], f.roleClues[0].Detail)
		}
		f.roleClues = slices.DeleteFunc(f.roleClues, func(clue devicetype.Evidence) bool {
			return clue.Detail == ""
		})
	}
}

func (f *runFacts) addSoftware(software *identity.SoftwareAnswer) {
	if software.Shown == nil {
		return
	}
	label, id := softwareLabel(software), software.Shown.Label
	if target := software.Shown.Target; target != nil && target.ProductID != nil {
		id = *target.ProductID
	}
	if on := (portKey{software.Scope.Port, software.Scope.Transport}); on.port > 0 && f.products[on].name == "" {
		f.products[on] = runProduct{software.Shown.Label, label}
	}
	known, exists := f.softwareByID[id]
	if !exists || strings.HasPrefix(label, known+" ") {
		f.softwareByID[id] = label
		f.software = slices.DeleteFunc(f.software, func(s string) bool { return exists && s == known })
		f.software = append(f.software, label)
	}
	if software.Evidence != nil {
		if f.softwareSource[id] == "" || directProduct(software.Evidence.Source) != "" {
			f.softwareSource[id] = software.Evidence.Source
		}
		f.setProductReply(software.Evidence.Source, f.softwareByID[id])
	}
}

// softwareLabel adds the version to the product shown. A disputed answer has
// several, so its version may belong to another choice.
func softwareLabel(software *identity.SoftwareAnswer) string {
	label := software.Shown.Label
	if v := software.Version; v != nil && *v != "" && software.State != identity.AnswerDisputed &&
		!strings.Contains(label, *v) {
		label += " " + *v
	}
	return label
}

// directProduct is the product check a source of evidence belongs to, if any.
func directProduct(source string) string {
	for p := range plugins.All() {
		if source == p.ID || strings.HasPrefix(source, p.ID+".") {
			return p.ID
		}
	}
	return ""
}

func (f runFacts) setProductReply(source, label string) {
	if id := directProduct(source); id != "" {
		f.productReplies[id] = label
	}
}

// mainSoftware is the one product the device type or a product check points to,
// or the only one. It is empty if none of several stands out.
func (f runFacts) mainSoftware() string {
	for _, clue := range f.roleClues {
		for _, label := range f.software {
			if strings.HasPrefix(strings.ToLower(label)+" ", strings.ToLower(clue.Detail)+" ") {
				return label
			}
		}
	}
	var asked []string
	for id, label := range f.softwareByID {
		if directProduct(f.softwareSource[id]) != "" {
			asked = append(asked, label)
		}
	}
	switch {
	case len(asked) == 1:
		return asked[0]
	case len(f.software) == 1:
		return f.software[0]
	}
	return ""
}

func (f runFacts) bestAnswer() string {
	label := f.hardware // spelled as its maker does, such as iPhone
	if label == "" {
		label = upperFirst(f.role)
	}
	if label == "" && f.name != "" {
		return f.name
	}
	if label == "" {
		label = "Unidentified device"
	}
	if f.os != "" {
		label += " running " + f.os
	}
	if software := f.mainSoftware(); software != "" {
		label += " with " + software
	}
	return label
}

func upperFirst(text string) string {
	for _, r := range text {
		return string(unicode.ToUpper(r)) + text[len(string(r)):]
	}
	return text
}

// nameOrigin says where the name of a host comes from.
func nameOrigin(source string) string {
	switch Source(source) {
	case SourceCustom, SourceManual:
		return ", set by you"
	case SourceMDNS:
		return ", from mDNS"
	case SourceCast:
		return ", from Cast"
	case SourceAirPlay:
		return ", from AirPlay"
	case SourceSNMP:
		return ", from SNMP"
	case SourceDNSZone:
		return ", from a DNS zone"
	case SourcePTR, SourceDNS:
		return ", from reverse DNS"
	case SourceCert:
		return ", from its certificate"
	case SourceHostname:
		return ", from its stored host name"
	}
	return ""
}

func stepAnswer(stage string, before, after runFacts) (result, change string) {
	switch stage {
	case db.StagePorts:
		return "", runChange(portLabels(before.ports), portLabels(after.ports))
	case db.StageIdentity:
		if after.name == "" {
			return "No name was found.", runChange(before.name, after.name)
		}
		return "The name is " + after.name + nameOrigin(after.nameSource) + ".", runChange(before.name, after.name)
	case db.StageIdentify:
		result := runAnswer("The device type is ", after.role, "The device type is unknown.")
		return strings.TrimSpace(result + " " + after.roleEvidence), runChange(before.role, after.role)
	case db.StageOS:
		return runAnswer("The operating system is ", after.os, "The operating system is unknown."),
			runChange(before.os, after.os)
	}
	return "", runSame
}

func runAnswer(prefix, value, unknown string) string {
	if value == "" {
		return unknown
	}
	return prefix + value + "."
}

func runChange(before, after string) string {
	switch before {
	case after:
		return runSame
	case "":
		return runNew
	default:
		return runChanged
	}
}

func portLabels(ports []portKey) string {
	labels := make([]string, 0, len(ports))
	for _, p := range ports {
		labels = append(labels, fmt.Sprintf("%d/%s", p.port, p.protocol))
	}
	slices.Sort(labels)
	return strings.Join(labels, ", ")
}

func (r *SmartRunReport) compare(before runFacts, finished bool) {
	for _, field := range []struct {
		stage, label string
		value        func(runFacts) string
	}{
		{db.StageIdentity, "Name", func(f runFacts) string { return f.name }},
		{db.StageIdentify, "Device type", func(f runFacts) string { return f.role }},
		{db.StageOS, "Operating system", func(f runFacts) string { return f.os }},
	} {
		stage := r.stage(db.ScanDecision{Stage: field.stage, Variant: db.VariantFull})
		old := field.value(before)
		switch {
		case stage.State == db.RunDone && stage.observed != nil && field.stage == db.StageIdentify:
			r.compareDeviceType(stage, before)
		case stage.State == db.RunDone && stage.observed != nil:
			r.compareValue(field.label, old, field.value(*stage.observed))
		case finished && stage.State == runSkipped && stage.userKept && field.value(r.latest) == old:
			r.compareValue(field.label, old, old)
		}
	}
	r.compareCheckedPorts(before)
	r.compareCheckedProducts(before)
	r.compareCheckedServices(before)
}

// know sets what is known about the host now. The headline and the summary both use it.
func (r *SmartRunReport) know(facts runFacts) {
	r.latest, r.BestAnswer = facts, facts.bestAnswer()
}

// compareDeviceType uses the final type, since a later step can still change it. A
// type that the user set during the run isn't a result of the run.
func (r *SmartRunReport) compareDeviceType(stage *SmartRunStage, before runFacts) {
	final := r.latest
	if final.roleSetByUser && !before.roleSetByUser {
		return
	}
	r.compareValue("Device type", before.role, final.role)
	if final.role != stage.observed.role && final.role != "" {
		stage.Result += " Later in the run, the type was " + final.role + "."
		stage.Change = "" // "Same as before" would read as if it were about the later type
	}
}

// compareCheckedPorts joins the ports of a protocol that share a state and a previous one.
func (r *SmartRunReport) compareCheckedPorts(before runFacts) {
	type portChange struct {
		protocol, old, current string
		ports                  []int
	}
	var changes []*portChange
	states := r.completedPortStates(before.ports)
	for _, p := range sortedRunPorts(states) {
		old, current := "", states[p]
		if slices.Contains(before.ports, p) {
			old = db.PortStateOpen
		} else if before.portStates[p] == db.PortStateClosed {
			old = db.PortStateClosed
		}
		if current != db.PortStateOpen && (current != db.PortStateClosed || old != db.PortStateOpen) {
			continue
		}
		i := slices.IndexFunc(changes, func(c *portChange) bool {
			return c.protocol == p.protocol && c.old == old && c.current == current
		})
		if i < 0 {
			i, changes = len(changes), append(changes, &portChange{p.protocol, old, current, nil})
		}
		changes[i].ports = append(changes[i].ports, p.port)
	}
	for _, c := range changes {
		old := ""
		if c.old != "" {
			old = portsText(c.ports, c.protocol, c.old)
		}
		r.compareValue("Ports", old, portsText(c.ports, c.protocol, c.current))
	}
}

func (r *SmartRunReport) completedPortStates(previous []portKey) map[portKey]string {
	states := make(map[portKey]string)
	for i := range r.Stages {
		stage := &r.Stages[i]
		if stage.State != db.RunDone {
			continue
		}
		for _, scope := range stage.scanned {
			for _, port := range previous {
				if scope.Protocol == port.protocol && port.port >= scope.First && port.port <= scope.Last {
					states[port] = scope.State
				}
			}
		}
		for _, port := range stage.TCP.Open {
			states[portKey{port, db.ProtocolTCP}] = db.PortStateOpen
		}
		for _, port := range stage.UDP.Open {
			states[portKey{port, db.ProtocolUDP}] = db.PortStateOpen
		}
	}
	return states
}
func (r *SmartRunReport) compareCheckedProducts(before runFacts) {
	stage := r.stage(db.ScanDecision{Stage: runPluginStage})
	if stage.State != db.RunDone || stage.observed == nil {
		return
	}
	after := stage.observed
	answered := func(source string) bool {
		return slices.ContainsFunc(stage.Checks, func(c SmartRunCheck) bool {
			return c.Outcome == runAnswered && (source == c.ID || strings.HasPrefix(source, c.ID+"."))
		})
	}
	if answered(before.hardwareSource) || answered(after.hardwareSource) {
		r.compareValue("Hardware", before.hardware, after.hardware)
	}
	products := make(map[string]string)
	maps.Copy(products, before.softwareByID)
	maps.Copy(products, after.softwareByID)
	for _, id := range slices.Sorted(maps.Keys(products)) {
		if answered(before.softwareSource[id]) || answered(after.softwareSource[id]) {
			r.compareValue("Software", before.softwareByID[id], after.softwareByID[id])
		}
	}
}

func (step *SmartRunStage) noPortResults() bool {
	return step.TCP.Checked+step.UDP.Checked+len(step.TCP.Open)+len(step.UDP.Open) == 0
}

// explainTimeout gives the checks without a result the reason they have none.
func (step *SmartRunStage) explainTimeout() {
	for i := range step.Checks {
		if check := &step.Checks[i]; check.Outcome == runNotAsked && check.Result == "" {
			check.Reason = "The time ran out before this check recorded a result."
		}
	}
}

// markTimeout fails a stage whose job ended normally but skipped the host for
// taking too long. recordStep words a job that timed out itself.
func (step *SmartRunStage) markTimeout(stage string) {
	if step.timedOut {
		return
	}
	step.State, step.Change, step.timedOut = db.RunFailed, "", true
	if stage == db.StagePorts && step.noPortResults() {
		step.Result = "The port check ran out of time."
		return
	}
	step.Result = strings.TrimSpace("The check ran out of time. " + step.Result)
}

func (r *SmartRunReport) compareValue(label, old, current string) {
	switch {
	case old == "" && current == "":
	case old == current:
		r.Unchanged = append(r.Unchanged, SmartRunChange{Label: label, Value: current, OldValue: &old})
	case old == "":
		r.Changes = append(r.Changes, SmartRunChange{Label: label, Value: current})
	default:
		r.Changes = append(r.Changes, SmartRunChange{Label: label, Value: current, OldValue: &old})
	}
}

// portsText writes ports that share a state, as in "22, 80 and 443/tcp open".
func portsText(ports []int, protocol, state string) string {
	numbers := make([]string, 0, len(ports))
	for _, port := range ports {
		numbers = append(numbers, strconv.Itoa(port))
	}
	return joinWords(numbers) + "/" + protocol + " " + state
}

// joinWords writes a list as in "a, b and c".
func joinWords(words []string) string {
	last := len(words) - 1
	if last < 1 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:last], ", ") + " and " + words[last]
}

func sortedRunPorts[V any](ports map[portKey]V) []portKey {
	keys := slices.Collect(maps.Keys(ports))
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].port == keys[j].port {
			return keys[i].protocol < keys[j].protocol
		}
		return keys[i].port < keys[j].port
	})
	return keys
}

func runBlockReason(reason string) string {
	switch reason {
	case db.ReasonVacated:
		return "The host no longer holds this address."
	case db.ReasonIgnored:
		return "This host is gone or has been excluded from scanning."
	case db.ReasonExcluded:
		return "A network exclusion covers this address."
	case db.ReasonDown:
		return "This host is down."
	default:
		return "This host cannot be scanned right now."
	}
}

func (step *SmartRunStage) addCheck(id, name, description, outcome, result string) {
	step.Checks = append(step.Checks, SmartRunCheck{
		ID: id, Name: name, Description: description, Outcome: outcome, Result: result,
	})
}

func (step *SmartRunStage) describeChecks(after runFacts, checks map[string]string) {
	switch step.ID {
	case db.StageServices:
		step.describeServiceChecks(after, checks)
	case db.StageIdentity:
		step.describeNameChecks(checks)
	case db.StageIdentify:
		step.describeDeviceClues(after)
	case db.StageOS:
		outcome, value := runCheckResult(checks["os_fingerprint"], "The scan did not report a network comparison.")
		step.addCheck("os_fingerprint", "Network comparison", scanning.RunOSDescription, outcome, value)
		if outcome == runNotAsked {
			step.Checks[len(step.Checks)-1].Reason = "The scan recorded no network comparison."
		}
		const serviceDesc = "A service can state its operating system when it introduces itself."
		outcome, value = runCheckResult(checks["service_os"], "The service did not state its operating system.")
		step.addCheck("service_os", "What services state", serviceDesc, outcome, value)
		if outcome == runNotAsked {
			step.Checks[len(step.Checks)-1].Reason = "No new operating system statement from a service was recorded."
		}
	}
}

// clueNames says what each kind of device clue is. A kind without a name here
// isn't shown.
var clueNames = map[devicetype.EvidenceSource]string{
	devicetype.EvidenceOSGuess: "operating system family", devicetype.EvidenceOSReport: "system stated by the device",
	devicetype.EvidenceOSManual: "operating system you set", devicetype.EvidenceHardwareManual: "hardware you set",
	devicetype.EvidenceVendor: "network card maker", devicetype.EvidenceMACPrefix: "network card address",
	devicetype.EvidenceHostname: "host name", devicetype.EvidenceNamePort: "host name and open port",
	devicetype.EvidencePort: "open port", devicetype.EvidencePortCategory: "kind of service found",
	devicetype.EvidenceClosedPort: "closed port", devicetype.EvidenceMDNS: "service announced over mDNS",
	devicetype.EvidenceMDNSModel: "model stated by the device", devicetype.EvidenceBanner: "service greeting",
	devicetype.EvidenceSNMPDescr: "SNMP description", devicetype.EvidenceSNMPOID: "SNMP object ID",
	devicetype.EvidenceStructured: "details stated by the device", devicetype.EvidenceHTTPTitle: "web page title",
	devicetype.EvidenceCertIssuer: "certificate issuer", devicetype.EvidenceOpenWrt: "OpenWrt details",
}

func (step *SmartRunStage) describeDeviceClues(facts runFacts) {
	const description = "The decision itself sends nothing. It uses information already collected."
	for i, clue := range facts.roleClues {
		if name := clueNames[clue.Source]; name != "" {
			step.addCheck(fmt.Sprintf("device_clue_%d", i+1), upperFirst(name), description, runKnown, clue.Detail)
		}
	}
	if len(step.Checks) == 0 {
		step.addCheck("device_clues", "Device clues", description, runNotAsked, "No deciding clue was recorded.")
		step.Checks[0].Reason = "This step does not send a request to decide the type."
	}
}

func (step *SmartRunStage) describeNameChecks(checks map[string]string) {
	for _, check := range []struct{ id, name, desc string }{
		{enrichment.CheckDNS, "DNS", scanning.RunDNSDescription},
		{enrichment.CheckMDNS, "mDNS", scanning.RunMDNSDescription},
		{enrichment.CheckSNMP, "SNMP", scanning.RunSNMPDescription},
	} {
		outcome, value := runCheckResult(checks[check.id], "No name was recorded from this check.")
		step.addCheck(check.id, check.name, check.desc, outcome, value)
		if outcome == runNotAsked {
			step.Checks[len(step.Checks)-1].Reason = "The scan recorded no request to this source."
		}
	}
}

func runCheckResult(raw, missing string) (outcome, result string) {
	outcome, value, _ := strings.Cut(raw, "|")
	switch {
	case raw == "":
		return runNotAsked, ""
	case outcome == runNoReply:
		return outcome, "No reply."
	case value != "":
		return outcome, value
	case outcome == runAnswered:
		return outcome, unknownRunService
	default:
		return outcome, missing
	}
}

func pluginSkipReason(id string, facts runFacts, clues probe.Evidence) string {
	for plugin := range plugins.All() {
		if plugin.ID != id {
			continue
		}
		if plugin.SkipReason != nil {
			if reason := plugin.SkipReason(clues); reason != "" {
				return reason
			}
		}
		endpoint := plugin.Endpoint()
		if facts.portStates[portKey{int(endpoint.Port), endpoint.Protocol}] == db.PortStateClosed &&
			endpoint.Protocol == db.ProtocolTCP {
			return fmt.Sprintf("TCP port %d is closed.", endpoint.Port)
		}
		return "Nothing on this host called for this product check."
	}
	return "This product check is unavailable."
}

func (r *SmartRunReport) waitForHostScan(d db.ScanDecision) {
	for i := range r.Stages {
		stage := &r.Stages[i]
		if stage.State == runWaiting && (d.Stage == db.StageSkip || r.stage(d) == stage) {
			stage.Reason = "Waiting for another scan of this host to finish."
			return
		}
	}
}
