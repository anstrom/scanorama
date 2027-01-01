// Package plugins registers the reviewed collectors for local inventory scans.
package plugins

import (
	"iter"
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/enrichment/plugins/hp"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/roon"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/ubiquiti"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

// A scan covering both endpoints spends its one attempt on the printer first.
var registered = []probe.Plugin{hp.Plugin(), ubiquiti.Plugin(), roon.Plugin()}

// All lists the compiled checks in collection and planning order.
func All() iter.Seq[probe.Plugin] { return slices.Values(registered) }

// New builds one bounded engine for all local jobs using the same inventory.
func New(writer probe.Writer) (*probe.Engine, error) {
	return probe.New(probe.Limits{
		Concurrency: 8, AttemptsPerHost: 1,
		ProbeTimeout: time.Second, IPPTimeout: 3 * time.Second, HostTimeout: 5 * time.Second,
	}, writer, registered...)
}
