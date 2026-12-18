package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

// runOutcome is how a scheduled run ended, as recorded on its schedule.
type runOutcome struct {
	status string
	err    error
}

// errRunAborted is recorded for a run that ended without reporting how it
// went, such as one that panicked.
var errRunAborted = errors.New("run ended unexpectedly")

func runSucceeded() runOutcome { return runOutcome{status: db.ScheduledRunSuccess} }

func runSkipped() runOutcome { return runOutcome{status: db.ScheduledRunSkipped} }

func runFailed(err error) runOutcome { return runOutcome{status: db.ScheduledRunFailed, err: err} }

// errNetworkGated marks a run its network does not allow: the network is
// gone, disabled, or has scanning or discovery turned off.
var errNetworkGated = errors.New("network does not allow the run")

// gateOutcome is the outcome of a run stopped by err while resolving its
// network: skipped when the network does not allow it, else failed.
func gateOutcome(err error) runOutcome {
	if errors.Is(err, errNetworkGated) {
		return runSkipped()
	}
	return runFailed(err)
}

// discoveryWaitOutcome is the outcome of a discovery run whose wait for its
// discovery job returned err: a scheduler stopping meanwhile skips the run,
// anything else fails it.
func discoveryWaitOutcome(err error) runOutcome {
	if errors.Is(err, context.Canceled) {
		return runSkipped()
	}
	return runFailed(err)
}

// discoveryWaitTimeout bounds the wait for a scheduled discovery to finish:
// its own timeout plus a margin, or discoverFirstTimeout when it has none or
// a shorter one.
func discoveryWaitTimeout(config DiscoveryJobConfig) time.Duration {
	if t := time.Duration(config.Timeout)*time.Second + discoveryWaitMargin; t > discoverFirstTimeout {
		return t
	}
	return discoverFirstTimeout
}

// hostScanOutcome is the outcome of a scan run that tried to scan hosts
// hosts, of which succeeded scans succeeded and failed failed. The run fails
// when any host scan failed, or when none could be run at all.
func hostScanOutcome(hosts, succeeded, failed int) runOutcome {
	switch {
	case failed > 0:
		return runFailed(fmt.Errorf("%d of %d host scans failed", failed, succeeded+failed))
	case succeeded == 0 && hosts > 0:
		return runFailed(fmt.Errorf("none of %d hosts could be scanned", hosts))
	default:
		return runSucceeded()
	}
}
