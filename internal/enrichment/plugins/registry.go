// Package plugins registers the reviewed collectors for local inventory scans.
package plugins

import (
	"time"

	"github.com/anstrom/scanorama/internal/enrichment/plugins/hp"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/ubiquiti"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

// New builds one bounded engine for all local jobs using the same inventory.
func New(writer probe.Writer) (*probe.Engine, error) {
	// Check an open IPP listener with HP evidence before an unanswered UDP
	// port can spend the sole attempt on a combined TCP/UDP scan.
	return probe.New(probe.Limits{
		Concurrency: 8, AttemptsPerHost: 1,
		ProbeTimeout: time.Second, IPPTimeout: 3 * time.Second, HostTimeout: 5 * time.Second,
	}, writer, hp.Plugin(), ubiquiti.Plugin())
}
