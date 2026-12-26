package daemon

import (
	"reflect"
	"slices"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
)

// The settings whose effect depends on what changes in them, see
// discoveryChanges.
const (
	globalExclusionsKey = "discovery.global_exclusions"
	networksKey         = "discovery.networks"
	autoSeedKey         = "discovery.auto_seed"
)

// discoveryChanges returns what changes when the discovery section from, which
// has been stored, is replaced by to. Storing a section only adds networks and
// exclusions, so only a change that adds one gets effectServer.
func discoveryChanges(from, to *config.DiscoveryConfig) configChanges {
	c := configChanges{}
	added, removed := exclusionChanges(from.GlobalExclusions, to.GlobalExclusions)
	c.add(effectServer, globalExclusionsKey, added)
	c.add(effectKept, globalExclusionsKey, removed)

	if from.AutoSeed != to.AutoSeed {
		seeds := to.AutoSeed && len(to.Networks) > 0
		c.add(effectServer, autoSeedKey, seeds)
		c.add(effectApplied, autoSeedKey, !seeds)
	}
	changed := !sameSetting(reflect.ValueOf(from.Networks), reflect.ValueOf(to.Networks))
	switch {
	case !changed:
	case !to.AutoSeed:
		c.add(effectUnseeded, networksKey, true)
	case !from.AutoSeed:
		c.add(effectServer, networksKey, len(to.Networks) > 0)
	default:
		c.addNetworkChanges(from.Networks, to.Networks)
	}
	return c
}

// addNetworkChanges adds what changes between two lists of registered networks.
func (c configChanges) addNetworkChanges(from, to []config.NetworkConfig) {
	for i := range to {
		n := &to[i]
		old := findNetwork(from, n)
		if old == nil {
			c.add(effectServer, networksKey, true)
			continue
		}
		added, removed := exclusionChanges(old.Exclusions, n.Exclusions)
		c.add(effectServer, networksKey, added)
		c.add(effectKept, networksKey, removed)
		c.add(effectNone, networksKey+"[].schedule", old.Schedule != n.Schedule)
		c.add(effectNone, networksKey+"[].ports", old.Ports != n.Ports)
		moved, _ := exclusionChanges([]string{old.CIDR}, []string{n.CIDR})
		c.add(effectRegistration, networksKey+"[].cidr", moved)
		c.add(effectRegistration, networksKey+"[].method", old.Method != n.Method)
		c.add(effectRegistration, networksKey+"[].description", old.Description != n.Description)
		c.add(effectRegistration, networksKey+"[].enabled", old.IsEnabled() != n.IsEnabled())
	}
	for i := range from {
		c.add(effectKept, networksKey, findNetwork(to, &from[i]) == nil)
	}
}

// findNetwork returns the entry of networks with n's name, or nil.
func findNetwork(networks []config.NetworkConfig, n *config.NetworkConfig) *config.NetworkConfig {
	for i := range networks {
		if networks[i].Name == n.Name {
			return &networks[i]
		}
	}
	return nil
}

// exclusionChanges reports whether to has an exclusion that from lacks, and the
// other way round, however they are written.
func exclusionChanges(from, to []string) (added, removed bool) {
	a, b := db.ParseExclusionList(from).Strings(), db.ParseExclusionList(to).Strings()
	lacks := func(list []string) func(string) bool {
		return func(cidr string) bool { return !slices.Contains(list, cidr) }
	}
	return slices.ContainsFunc(b, lacks(a)), slices.ContainsFunc(a, lacks(b))
}

// addsDiscovery reports whether storing the section to adds anything to from.
func addsDiscovery(from, to *config.DiscoveryConfig) bool {
	return len(discoveryChanges(from, to)[effectServer]) > 0
}

// applyDiscoveryConfig has srv store cfg's discovery section, unless that adds
// nothing to the section stored last. An unrelated reload therefore neither
// needs the database nor brings back entries deleted since. The same goes for a
// rollback to the previous configuration.
func (d *Daemon) applyDiscoveryConfig(srv *api.Server, cfg *config.Config) error {
	if d.appliedDiscovery == nil || addsDiscovery(d.appliedDiscovery, &cfg.Discovery) {
		if err := srv.ApplyDiscoveryConfig(d.ctx); err != nil {
			return err
		}
	}
	d.appliedDiscovery = &cfg.Discovery
	return nil
}

// updateAppliedDiscovery runs after a reload to cfg. A section that adds nothing
// replaces the one stored last, so an entry removed from the file and listed
// again later is stored again. One that does add something was not stored
// because the API is off, so the reload that enables the API has to store it.
func (d *Daemon) updateAppliedDiscovery(cfg *config.Config) {
	switch {
	case d.appliedDiscovery == nil:
	case addsDiscovery(d.appliedDiscovery, &cfg.Discovery):
		d.appliedDiscovery = nil
	default:
		d.appliedDiscovery = &cfg.Discovery
	}
}
