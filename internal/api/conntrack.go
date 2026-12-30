package api

import (
	"context"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/scanning"
)

const (
	conntrackSampleInterval = time.Second
	conntrackLogInterval    = time.Minute
	conntrackWarningPercent = 80
	percentScale            = 100
)

// conntrackWarning is advisory. The files may be absent, unreadable in a
// container or disappear between reads when the kernel unloads the module.
func (s *Server) conntrackWarning() string {
	if s.netfilter == nil {
		return ""
	}
	counter := func(name string) (uint64, error) {
		data, err := fs.ReadFile(s.netfilter, name)
		if err != nil {
			return 0, err
		}
		// The kernel counters are unsigned ints. Widen before multiplying.
		return strconv.ParseUint(strings.TrimSpace(string(data)), 10, 32)
	}
	used, err := counter("nf_conntrack_count")
	if err != nil {
		return ""
	}
	limit, err := counter("nf_conntrack_max")
	if err != nil || limit == 0 || used*percentScale < limit*conntrackWarningPercent {
		return ""
	}
	return fmt.Sprintf("Linux connection tracking is nearly full (%d of %d entries). "+
		"The server may drop packets. Reduce the number of simultaneous scans.", used, limit)
}

// Only the maintenance goroutine owns this state. Health requests read the
// current counters independently and cannot bypass the log rate limit.
type conntrackMonitor struct {
	lastWarning time.Time
	finished    int64
}

func (m *conntrackMonitor) sample(s *Server, stats scanning.QueueStats, now time.Time) {
	// Also sample after short jobs that started and ended between ticks.
	finished := stats.TotalCompleted + stats.TotalFailed + stats.TotalStopped
	active := stats.ActiveScans > 0 || finished != m.finished
	m.finished = finished
	if !active || now.Sub(m.lastWarning) < conntrackLogInterval {
		return
	}
	if warning := s.conntrackWarning(); warning != "" {
		s.logger.Warn(warning)
		m.lastWarning = now
	}
}

func (s *Server) watchConntrack(ctx context.Context) {
	var monitor conntrackMonitor
	runPeriodic(ctx, s.logger, "connection tracking", conntrackSampleInterval, func(context.Context) error {
		monitor.sample(s, s.scanQueue.Stats(), time.Now())
		return nil
	})
}
