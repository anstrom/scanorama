package scanning

import (
	"context"
	"fmt"
	"maps"
	"net"
	"slices"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// checkTargetHosts runs after exclusions, just before nmap. A job can wait
// in memory after dispatch, so checking when the job is loaded is too early.
func checkTargetHosts(ctx context.Context, database *db.DB, cfg *ScanConfig) (nmapexec.Skipped, error) {
	var skipped nmapexec.Skipped
	if len(cfg.TargetHostIDs) == 0 {
		return skipped, nil
	}
	if database == nil {
		return skipped, fmt.Errorf("cannot check target hosts without a database")
	}
	ids := slices.Collect(maps.Values(cfg.TargetHostIDs))
	addresses, err := db.NewHostRepository(database).CurrentHostAddresses(ctx, ids)
	if err != nil {
		return skipped, fmt.Errorf("check target hosts: %w", err)
	}
	kept := make([]string, 0, len(cfg.Targets))
	for _, target := range cfg.Targets {
		id, bound := cfg.TargetHostIDs[target]
		ip, present := addresses[id]
		if bound && (!present || !ip.Equal(net.ParseIP(target))) {
			skipped.Add(nmapexec.SkippedTarget{Target: target,
				Reason: "selected host is gone or no longer holds this address"})
			continue
		}
		kept = append(kept, target)
	}
	cfg.Targets = kept
	if len(kept) == 0 {
		return skipped, &nmapexec.NoTargetsError{Skipped: skipped}
	}
	return skipped, nil
}

// bindScanOwners carries the pre-probe snapshot and any selected ID into
// storage. Nmap can spell an IPv6 address differently from the target.
func bindScanOwners(result *ScanResult, selected map[string]uuid.UUID) {
	owners := make(map[string]uuid.UUID, len(selected))
	for address, id := range selected {
		owners[net.ParseIP(address).String()] = id
	}
	for i := range result.Hosts {
		host := &result.Hosts[i]
		host.ownershipSnapshot = result.ownershipSnapshot
		host.remote = result.remote
		host.selectedHost = owners[net.ParseIP(host.Address).String()]
	}
}
