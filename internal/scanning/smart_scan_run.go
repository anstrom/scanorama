package scanning

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/logging"
)

// Run check descriptions mirror the collection methods enabled by each stage.
const (
	RunDNSDescription            = "Looks up the address in DNS, which may return a cached name."
	RunMDNSDescription           = "Asks for the local name, then for any advertised services and model details."
	RunSNMPDescription           = "Asks SNMP for system details and the list of network interfaces."
	RunServiceDescription        = "Sends nmap requests to open ports and matches their replies to known services."
	RunOSDescription             = "Uses nmap to compare replies to network probes with known operating systems."
	RunIdentificationDescription = "Checks selected ports, services, and web page titles for device clues."
)

// RunCheckTimedOut is the outcome a run's job records when it ran out of time.
const RunCheckTimedOut = "timed_out"

// RunCheckPortCounts names the job's recorded port sweep result.
const RunCheckPortCounts = "port_counts"

func checkSmartRun(ctx context.Context, database *db.DB, cfg *ScanConfig) error {
	if cfg.smartRunID == nil {
		return nil
	}
	allowed, err := db.NewSmartRunRepository(database).CanScan(ctx, *cfg.smartRunID)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("host is no longer eligible for the Smart Scan")
	}
	return nil
}

func followSmartRun(ctx context.Context, database *db.DB, cfg *ScanConfig, stored []*db.Host, observations []Host) {
	if ctx.Err() != nil {
		return
	}
	ctx = runCheckContext(ctx, database, cfg)
	recordRunMatches(ctx, database, cfg, observations)
	runFollowChecks(cfg, len(stored) > 0, runCollectors{
		banner: func() { runBannerEnrichment(ctx, database, observations) },
		dns:    func() { runDNSEnrichment(ctx, database, stored) },
		mdns:   func() { runMDNSEnrichment(ctx, database, stored) },
		snmp:   func() { runSNMPEnrichment(ctx, database, observations, cfg) },
		plugin: func() { runPluginEnrichment(ctx, database, cfg, stored, observations) },
	})

	runNSEDataStorage(database, stored, observations)
	ids := make([]uuid.UUID, 0, len(stored))
	for _, h := range stored {
		ids = append(ids, h.ID)
	}
	refreshScanDeviceTypes(database, ids)
}

func recordRunPortTally(ctx context.Context, database *db.DB, cfg *ScanConfig, stored []*db.Host, hosts []Host) {
	if cfg.smartRunID == nil {
		return
	}
	tally := countRunPorts(stored, hosts)
	if payload, err := json.Marshal(tally); err == nil {
		reportRunCheck(ctx, database, cfg, RunCheckPortCounts, string(payload))
	}
}

type runCollectors struct {
	banner, dns, mdns, snmp, plugin func()
}

func runFollowChecks(cfg *ScanConfig, hasStoredHosts bool, checks runCollectors) {
	switch cfg.smartRunStage {
	case db.StageServices:
		checks.banner()
	case db.StageIdentity:
		var names sync.WaitGroup
		if hasStoredHosts {
			names.Go(checks.dns)
			names.Go(checks.mdns)
		}
		names.Go(checks.snmp)
		names.Wait()
	case db.StageIdentify:
		if cfg.smartRunPlugin != "" {
			checks.plugin()
		}
	}
}

func reportRunCheck(ctx context.Context, database *db.DB, cfg *ScanConfig, check, outcome string) {
	if cfg.smartRunID == nil || cfg.ScanID == nil {
		return
	}
	if err := db.NewSmartRunRepository(database).RecordCheck(ctx, *cfg.ScanID, check, outcome); err != nil {
		logging.Warn("Smart Scan could not store check outcome", "error", err)
	}
}

// reportRunTimeout records that the scan ended for taking too long, so that the
// run need not read it from the job's error text.
func reportRunTimeout(ctx context.Context, database *db.DB, cfg *ScanConfig, scanErr error) {
	if !errors.IsCode(scanErr, errors.CodeTimeout) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), adhocRecordTimeout)
	defer cancel()
	reportRunCheck(ctx, database, cfg, RunCheckTimedOut, "true")
}

func runCheckContext(ctx context.Context, database *db.DB, cfg *ScanConfig) context.Context {
	var mu sync.Mutex
	seen := make(map[string]string)
	return enrichment.WithRunChecks(ctx, func(kind string, port int, outcome, value string) {
		key := fmt.Sprintf("%s/tcp/%d", kind, port)
		if port == 0 {
			key = kind
		}
		mu.Lock()
		defer mu.Unlock()
		if seen[key] == "answered" || seen[key] == "no_reply" && outcome == "asked" {
			return
		}
		seen[key] = outcome
		reportRunCheck(ctx, database, cfg, key, outcome+"|"+strings.ToValidUTF8(value, ""))
	})
}

func recordRunMatches(ctx context.Context, database *db.DB, cfg *ScanConfig, hosts []Host) {
	for i := range hosts {
		h := &hosts[i]
		switch cfg.smartRunStage {
		case db.StageServices:
			for _, p := range h.Ports {
				if p.State == portStateOpen {
					answer := "asked|No match."
					if p.serviceMethod() == "probed" && p.Service != "" {
						answer = "answered|" + strings.TrimSpace(runServiceLabel(p))
					}
					key := fmt.Sprintf("service_match/%s/%d", p.Protocol, p.Number)
					reportRunCheck(ctx, database, cfg, key, answer)
				}
			}
		case db.StageOS:
			result := "asked|No operating system match was reported."
			if h.OSMethod == osMethodNmap && h.OSFamily != "" {
				result = "answered|" + h.OSFamily
			}
			reportRunCheck(ctx, database, cfg, "os_fingerprint", result)
			if h.smbOS != "" {
				result := "answered|The file sharing service stated " + h.smbOS + "."
				reportRunCheck(ctx, database, cfg, "service_os", result)
			}
		}
	}
}

// RunPortRange describes explicit or summarized ports with the same reported state.
type RunPortRange struct {
	Protocol, State string
	First, Last     int
}

// RunPortTally counts only ports covered by the scan report.
type RunPortTally struct {
	Ranges                          []RunPortRange
	Answered                        bool
	TimedOut                        bool
	Saved                           bool
	TCP, UDP, UDPClosed, UDPNoReply int
}

func countRunPorts(stored []*db.Host, observations []Host) RunPortTally {
	var tally RunPortTally
	for i := range observations {
		h := &observations[i]
		tally.TimedOut = tally.TimedOut || h.timedOut
		if h.Status != db.HostStatusUp {
			continue
		}
		tally.Answered = true
		tally.Saved = tally.Saved || len(stored) > 0
		for _, port := range h.Ports {
			tally.add(port.Protocol, port.State, port.openOrFiltered, int(port.Number), int(port.Number))
		}
		for _, folded := range h.folded {
			for _, r := range folded.ranges {
				tally.add(folded.Protocol, folded.State, folded.openOrFiltered, r[0], r[1])
			}
		}
	}
	return tally
}

func (t *RunPortTally) add(protocol, state string, openOrFiltered bool, first, last int) {
	t.Ranges = append(t.Ranges, RunPortRange{Protocol: protocol, State: state, First: first, Last: last})
	count := last - first + 1
	switch protocol {
	case db.ProtocolTCP:
		t.TCP += count
	case db.ProtocolUDP:
		t.UDP += count
		if state == db.PortStateClosed {
			t.UDPClosed += count
		} else if openOrFiltered {
			t.UDPNoReply += count
		}
	}
}

func runServiceLabel(p Port) string {
	if p.ServiceInfo == "" || identity.IgnoreNmapProduct(p.ServiceInfo) {
		return p.Service
	}
	return strings.TrimSpace(p.ServiceInfo + " " + p.Version)
}
