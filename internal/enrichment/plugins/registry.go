// Package plugins registers the reviewed collectors for local inventory scans.
package plugins

import (
	"time"

	"github.com/anstrom/scanorama/internal/enrichment/plugins/ubiquiti"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

// New builds one bounded engine for all local jobs using the same inventory.
func New(writer probe.Writer) (*probe.Engine, error) {
	return probe.New(probe.Limits{
		Concurrency: 8, AttemptsPerHost: 1,
		ProbeTimeout: time.Second, HostTimeout: 2 * time.Second,
	}, writer, ubiquiti.Plugin())
}
