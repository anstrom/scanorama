package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
)

// Reasons stored with the exclusions that come from the config file.
const (
	configGlobalExclusionReason  = "Config file: discovery.global_exclusions"
	configNetworkExclusionReason = "Config file: discovery.networks"
)

// hostCountBusyPause is the wait before the config's networks are tried again
// while another transaction holds the host inventory.
const hostCountBusyPause = 250 * time.Millisecond

// ApplyDiscoveryConfig stores the exclusions and networks of the config file's
// discovery section in the database, where every discovery and scan looks them
// up. Global exclusions are always stored, networks only with auto_seed. It
// adds what is missing, also what a user has deleted since, and never changes or
// removes a stored entry. On an error nothing is stored, so a network never
// appears without its exclusions. While the host inventory is busy it keeps
// trying until ctx ends.
//
// The caller must not run discoveries or scans after an error: an exclusion
// the operator configured may be missing.
func (s *NetworkService) ApplyDiscoveryConfig(ctx context.Context, cfg *config.DiscoveryConfig) error {
	for {
		err := s.applyDiscoveryConfig(ctx, cfg)
		if !errors.Is(err, db.ErrNetworkHostCountBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(hostCountBusyPause):
		}
	}
}

func (s *NetworkService) applyDiscoveryConfig(ctx context.Context, cfg *config.DiscoveryConfig) error {
	networks := cfg.Networks
	if !cfg.AutoSeed {
		warnUnseededExclusions(networks)
		networks = nil
	}
	if len(cfg.GlobalExclusions)+len(networks) == 0 {
		return nil
	}

	var known []*db.Network
	if len(networks) > 0 {
		var err error
		if known, err = s.repo.ListNetworks(ctx, db.NetworkFilters{}); err != nil {
			return fmt.Errorf("discovery.networks: %w", err)
		}
	}
	var added additions
	err := s.repo.InTx(ctx, configAddsNetwork(networks, known), func(tx *db.NetworkTx) error {
		if err := added.exclusions(ctx, tx, nil, cfg.GlobalExclusions, configGlobalExclusionReason); err != nil {
			return fmt.Errorf("discovery.global_exclusions: %w", err)
		}
		for i := range networks {
			entry := &networks[i]
			network, err := added.network(ctx, tx, known, entry, cfg.Defaults.Method)
			if err != nil {
				return fmt.Errorf("discovery.networks: %s: %w", entry.Name, err)
			}
			known = append(known, network)
			inside, outside := splitExclusions(network, entry)
			if err := added.exclusions(ctx, tx, &network.ID, inside, configNetworkExclusionReason); err != nil {
				return fmt.Errorf("discovery.networks: %s: %w", entry.Name, err)
			}
			if len(outside) == 0 {
				continue
			}
			logging.Warn("Exclusions in the config file are outside the registered network; storing them as global",
				"network", network.Name, "registered_cidr", network.CIDR.String(), "exclusions", outside)
			if err := added.exclusions(ctx, tx, nil, outside, configNetworkExclusionReason); err != nil {
				return fmt.Errorf("discovery.networks: %s: %w", entry.Name, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	added.log()
	return nil
}

// additions collects what a transaction adds, to be logged once it is committed.
type additions struct {
	networks        []string
	globalExcluded  []string
	networkExcluded []string
}

func (a *additions) log() {
	if len(a.networks) > 0 {
		logging.Info("Registered networks from the config file", "networks", a.networks)
	}
	if len(a.globalExcluded) > 0 {
		logging.Info("Added global exclusions from the config file", "exclusions", a.globalExcluded)
	}
	if len(a.networkExcluded) > 0 {
		logging.Info("Added network exclusions from the config file", "exclusions", a.networkExcluded)
	}
}

// warnUnseededExclusions names the listed networks whose exclusions are not
// stored because auto_seed is off.
func warnUnseededExclusions(networks []config.NetworkConfig) {
	for i := range networks {
		if len(networks[i].Exclusions) > 0 {
			logging.Warn("Exclusions of a network in the config file are not applied: discovery.auto_seed is off. "+
				"Use discovery.global_exclusions or add them in the web UI",
				"network", networks[i].Name, "exclusions", networks[i].Exclusions)
		}
	}
}

// splitExclusions returns entry's exclusions that lie inside network, and the
// others. There are others when network was found by name and has another CIDR
// than entry: stored for network, they would not apply to a scan of entry's.
func splitExclusions(network *db.Network, entry *config.NetworkConfig) (inside, outside []string) {
	cidr := db.ParseExclusionList([]string{network.CIDR.String()})
	for _, exclusion := range entry.Exclusions {
		if cidr.CoversTarget(exclusion) {
			inside = append(inside, exclusion)
		} else {
			outside = append(outside, exclusion)
		}
	}
	return inside, outside
}

// Config only adds entries. Decide before starting the transaction whether
// any entry can insert a network, so the inventory lock is always first.
func configAddsNetwork(entries []config.NetworkConfig, known []*db.Network) bool {
	for i := range entries {
		entry := &entries[i]
		_, cidr, err := net.ParseCIDR(entry.CIDR)
		if err == nil && findConfigNetwork(known, entry.Name, cidr.String()) == nil {
			return true
		}
	}
	return false
}

func findConfigNetwork(known []*db.Network, name, cidr string) *db.Network {
	var sameName *db.Network
	for _, n := range known {
		if n.CIDR.String() == cidr {
			return n
		}
		if n.Name == name {
			sameName = n
		}
	}
	return sameName
}

// network returns the known network with entry's CIDR, or else its name, and
// creates the network when there is neither.
func (a *additions) network(
	ctx context.Context, tx *db.NetworkTx, known []*db.Network, entry *config.NetworkConfig, defaultMethod string,
) (*db.Network, error) {
	_, ipNet, err := net.ParseCIDR(entry.CIDR)
	if err != nil {
		return nil, fmt.Errorf("invalid CIDR %s: %w", entry.CIDR, err)
	}
	if stored := findConfigNetwork(known, entry.Name, ipNet.String()); stored != nil {
		if stored.CIDR.String() != ipNet.String() {
			logging.Warn(
				"Network in the config file is already registered with another CIDR; keeping the registered one",
				"network", entry.Name, "config_cidr", ipNet.String(), "registered_cidr", stored.CIDR.String())
		}
		return stored, nil
	}

	method := entry.Method
	if method == "" {
		method = defaultMethod
	}
	if method == "" {
		method = db.DiscoveryMethodPing
	}
	network, err := createNetwork(
		ctx, tx, entry.Name, entry.CIDR, entry.Description, method, entry.IsEnabled(), true, "")
	if err != nil {
		return nil, err
	}
	a.networks = append(a.networks, fmt.Sprintf("%s (%s)", network.Name, network.CIDR.String()))
	return network, nil
}

// exclusions stores each entry, an IP address or a CIDR, as an enabled
// exclusion of a network, or as a global one when networkID is nil.
func (a *additions) exclusions(
	ctx context.Context, tx *db.NetworkTx, networkID *uuid.UUID, entries []string, reason string,
) error {
	for _, entry := range entries {
		// Clears host bits, which the cidr column rejects.
		parsed := db.ParseExclusionList([]string{entry})
		if len(parsed) == 0 {
			return fmt.Errorf("invalid exclusion %q: must be a CIDR or an IP address", entry)
		}
		cidr := parsed.Strings()[0]
		added, err := tx.EnsureExclusion(ctx, networkID, cidr, reason)
		if err != nil {
			return fmt.Errorf("store exclusion %s: %w", cidr, err)
		}
		switch {
		case !added:
		case networkID == nil:
			a.globalExcluded = append(a.globalExcluded, cidr)
		default:
			a.networkExcluded = append(a.networkExcluded, cidr)
		}
	}
	return nil
}
