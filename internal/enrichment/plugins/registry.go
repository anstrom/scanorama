// Package plugins registers the reviewed collectors for local inventory scans.
package plugins

import (
	"iter"
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/enrichment/plugins/hp"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/media"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/roon"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/ubiquiti"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

// Leave room for both media checks on a receiver. Keep the printer ahead
// of UDP plugins, which may spend their full timeout waiting for a reply.
var registered = []probe.Plugin{
	media.Cast(), media.AirPlay(), hp.Plugin(), media.Hue(), ubiquiti.Plugin(), roon.Plugin(),
}

// All lists the compiled checks in collection and planning order.
func All() iter.Seq[probe.Plugin] { return slices.Values(registered) }

// New builds one bounded engine for all local jobs using the same inventory.
func New(writer probe.Writer) (*probe.Engine, error) {
	return probe.New(probe.Limits{
		Concurrency: 8, AttemptsPerHost: 2,
		ProbeTimeout: time.Second, IPPTimeout: 3 * time.Second, HostTimeout: 5 * time.Second,
	}, writer, registered...)
}
