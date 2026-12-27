package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/anstrom/scanorama/internal/logging"
)

// Field names of the scheduler's log messages. A schedule is a scheduled job;
// job_id is left to the scan queue's jobs, whose own messages use it.
const (
	logSchedule    = "schedule"
	logScheduleID  = "schedule_id"
	logType        = "type"
	logCron        = "cron"
	logStatus      = "status"
	logDuration    = "duration"
	logNetwork     = "network"
	logNetworkID   = "network_id"
	logDiscoveryID = "discovery_id"
	logHost        = "host"
	logHostID      = "host_id"
	logHosts       = "hosts"
	logProfile     = "profile"
	logPanic       = "panic"
	logError       = "error"
)

// logFailure logs err at level, or at info when it only says that the work
// was canceled, as it is when the scheduler stops.
func logFailure(level slog.Level, msg string, err error, fields ...any) {
	if errors.Is(err, context.Canceled) {
		level = slog.LevelInfo
	}
	logging.Default().Log(context.Background(), level, msg, append(fields, logError, err)...)
}

// logPanicked logs a recovered panic. The value is formatted here because the
// JSON format would otherwise write out the fields of an arbitrary value.
func logPanicked(msg string, recovered any, fields ...any) {
	logging.Error(msg, append(fields, logPanic, fmt.Sprint(recovered))...)
}

// networkLookupLevel is the level of a failed network lookup: a network that
// no longer exists skips the run, any other error fails it.
func networkLookupLevel(err error) slog.Level {
	if errors.Is(err, sql.ErrNoRows) {
		return slog.LevelWarn
	}
	return slog.LevelError
}
