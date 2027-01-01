package scanning

import (
	"context"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
)

const (
	// Allow a 30-second connection rate-limit window to expire.
	tcpRecheckCooldown = 31 * time.Second
	tcpRecheckBudget   = 90 * time.Second
)

type bulkTCPRefusals struct {
	Address    string    `json:"address"`
	ObservedAt time.Time `json:"observed_at"`
	Ports      []int     `json:"ports"`
}

type tcpRecheckReply struct {
	read  db.EvidenceRead
	ports []*db.PortScan
}

func (c *ScanConfig) rechecksTCPRefusals() bool {
	return c.ScanID != nil && (c.smart.Stage == db.StageSample || c.smart.Stage == db.StageFullTCP)
}

// recheckBulkTCP keeps the first refusals for audit and checks ambiguous ports
// once more. It never feeds the follow-up report into the bulk timing sample.
func recheckBulkTCP(ctx context.Context, database *db.DB, cfg *ScanConfig, result *ScanResult) {
	if !cfg.rechecksTCPRefusals() {
		return
	}
	host := bulkTCPHost(cfg, result)
	if host == nil {
		return
	}

	read := db.EvidenceRead{
		Snapshot: result.ownershipSnapshot, MAC: host.MACAddress,
		ObservedAt: answerTime(host.observedAt, result.StartTime, time.Now()),
	}
	repo := db.NewPortScanRepository(database)
	selected := cfg.TargetHostIDs[cfg.smart.Address]
	scheduled := cfg.Source == db.ScanSourceScheduled
	open, held, err := repo.OpenTCPPortsForRecheck(ctx, selected, cfg.smart, read, scheduled)
	if err != nil {
		logging.Warn("Could not check known open TCP ports", "error", err)
	}
	if !held {
		host.skipTCPRefusals = true
		return
	}
	host.tcpRefusals = refusedTCPPorts(host, open)
	if len(host.tcpRefusals) == 0 {
		return
	}
	result.bulkTCPRefusals = &bulkTCPRefusals{host.Address, read.ObservedAt, host.tcpRefusals}

	wait := cfg.waitForTCPRecheck
	if wait == nil {
		wait = waitForTCPRecheck
	}
	if wait(ctx, tcpRecheckCooldown) != nil {
		return
	}

	recheck := tcpRecheckConfig(cfg, host.tcpRefusals)
	if err := applyExclusions(ctx, database, &recheck); err != nil || len(recheck.Targets) == 0 {
		return
	}
	// The cooldown may span an address change or a user's scanning exclusion.
	_, held, err = repo.OpenTCPPortsForRecheck(ctx, selected, cfg.smart, read, scheduled)
	if err != nil || !held || ctx.Err() != nil {
		return
	}
	host.tcpRecheck = runTCPRecheck(ctx, cfg, &recheck, host.tcpRefusals, read)
}

func bulkTCPHost(cfg *ScanConfig, result *ScanResult) *Host {
	address := net.ParseIP(cfg.smart.Address)
	for i := range result.Hosts {
		host := &result.Hosts[i]
		if host.Status == db.HostStatusUp && address.Equal(net.ParseIP(host.Address)) && hasTCPRefusals(host) {
			return host
		}
	}
	return nil
}

func hasTCPRefusals(host *Host) bool {
	return slices.ContainsFunc(host.Ports, func(p Port) bool {
		return p.Protocol == db.ProtocolTCP && p.State == db.PortStateClosed
	}) || slices.ContainsFunc(host.folded, func(p foldedPorts) bool {
		return p.Protocol == db.ProtocolTCP && p.State == db.PortStateClosed
	})
}

// explicitTCPStates gives listed results precedence over folded ranges.
func explicitTCPStates(host *Host) map[int]string {
	states := make(map[int]string, len(host.Ports))
	for _, p := range host.Ports {
		if p.Protocol == db.ProtocolTCP {
			states[int(p.Number)] = p.State
		}
	}
	return states
}

func tcpReportState(host *Host, explicit map[int]string, port int) string {
	if state, ok := explicit[port]; ok {
		return state
	}
	state, _ := foldedState(host.folded, db.ProtocolTCP, port)
	return state
}

func refusedTCPPorts(host *Host, open []int64) []int {
	explicit := explicitTCPStates(host)
	var refused []int
	for _, port := range open {
		if tcpReportState(host, explicit, int(port)) == db.PortStateClosed {
			refused = append(refused, int(port))
		}
	}
	return refused
}

func (h *Host) dropsTCPRefusal(protocol, state string, port int) bool {
	if protocol != db.ProtocolTCP || state != db.PortStateClosed {
		return false
	}
	_, ambiguous := slices.BinarySearch(h.tcpRefusals, port)
	return h.skipTCPRefusals || ambiguous
}

func waitForTCPRecheck(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func tcpRecheckConfig(cfg *ScanConfig, ports []int) ScanConfig {
	var ranges []string
	for first := 0; first < len(ports); {
		last := first
		for last+1 < len(ports) && ports[last+1] == ports[last]+1 {
			last++
		}
		run := strconv.Itoa(ports[first])
		if last > first {
			run += "-" + strconv.Itoa(ports[last])
		}
		ranges = append(ranges, run)
		first = last + 1
	}
	return ScanConfig{
		Targets: []string{cfg.smart.Address}, Exclusions: cfg.Exclusions,
		Ports: strings.Join(ranges, ","), ScanType: scanTypeConnect,
		Timing: timingPolite, MaxRetries: cfg.MaxRetries, MaxRatePPS: cfg.MaxRatePPS,
		ScanDelay: cfg.ScanDelay, HostTimeout: cfg.HostTimeout,
	}
}

func runTCPRecheck(
	ctx context.Context, original, recheck *ScanConfig, ports []int, read db.EvidenceRead,
) *tcpRecheckReply {
	ctx, cancel := context.WithTimeout(ctx, tcpRecheckBudget)
	defer cancel()
	start := time.Now()
	reports, _, err := runScanFamilies(ctx, recheck)
	if err != nil || len(reports) == 0 || ctx.Err() != nil {
		logging.Debug("Bulk TCP recheck did not finish", "error", err)
		return nil
	}
	var result ScanResult
	convertNmapResults(reports[0], &result)
	for i := range result.Hosts {
		reply := &result.Hosts[i]
		if reply.timedOut || reply.Status != db.HostStatusUp ||
			!net.ParseIP(reply.Address).Equal(net.ParseIP(original.smart.Address)) {
			continue
		}
		read.ObservedAt = answerTime(reply.observedAt, start, time.Now())
		if reply.MACAddress != "" {
			read.MAC = reply.MACAddress
		}
		return &tcpRecheckReply{read: read, ports: confirmedTCPRecheck(reply, *original.ScanID, ports)}
	}
	return nil
}

func confirmedTCPRecheck(reply *Host, job uuid.UUID, ports []int) []*db.PortScan {
	explicit := explicitTCPStates(reply)
	var scans []*db.PortScan
	for _, port := range ports {
		state := tcpReportState(reply, explicit, port)
		if state == db.PortStateOpen || state == db.PortStateClosed {
			scans = append(scans, &db.PortScan{
				JobID: job, Port: port, Protocol: db.ProtocolTCP, State: state, ScanDurationMs: reply.ScanDurationMs,
			})
		}
	}
	return scans
}

func storeTCPRecheck(ctx context.Context, repo *db.PortScanRepository, owner uuid.UUID, host *Host) {
	reply := host.tcpRecheck
	if reply == nil || len(reply.ports) == 0 {
		return
	}
	if _, err := repo.CreateBatch(ctx, owner, host.Address, reply.read, reply.ports); err != nil {
		logging.Warn("Could not store the bulk TCP recheck", "error", err)
	}
}
