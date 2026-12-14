// Package db — LISTEN for host status changes announced by the
// track_host_status_change trigger (migration 037).
package db

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/lib/pq"
)

// HostStatusChannel is the Postgres NOTIFY channel the host status trigger
// sends on.
const HostStatusChannel = "host_status_change"

const (
	listenerMinReconnect = 10 * time.Second
	listenerMaxReconnect = time.Minute
)

// HostStatusChange is the payload of one host_status_change notification.
type HostStatusChange struct {
	HostID    string    `json:"host_id"`
	IPAddress string    `json:"ip_address"`
	OldStatus string    `json:"old_status"`
	NewStatus string    `json:"new_status"`
	ChangedAt time.Time `json:"changed_at"`
}

// parseHostStatusChange decodes a notification payload.
func parseHostStatusChange(payload string) (HostStatusChange, error) {
	var c HostStatusChange
	if err := json.Unmarshal([]byte(payload), &c); err != nil {
		return HostStatusChange{}, fmt.Errorf("decode host status notification: %w", err)
	}
	if c.HostID == "" || c.NewStatus == "" {
		return HostStatusChange{}, fmt.Errorf("host status notification missing host_id or new_status")
	}
	return c, nil
}

// ListenHostStatusChanges opens a dedicated connection that LISTENs on
// HostStatusChannel and calls fn for each change, until ctx is cancelled.
// The connection reconnects on its own after a failure; changes made while
// it is down are not replayed. It returns once ctx is done or LISTEN fails.
func ListenHostStatusChanges(
	ctx context.Context, config *Config, logger *slog.Logger, fn func(HostStatusChange),
) error {
	listener := pq.NewListener(config.dsn(), listenerMinReconnect, listenerMaxReconnect,
		func(ev pq.ListenerEventType, err error) {
			if err != nil {
				// pq errors here describe the connection, never the DSN.
				logger.Warn("Host status listener connection event", "event", int(ev), "error", err)
			}
		})
	defer func() { _ = listener.Close() }()

	if err := listener.Listen(HostStatusChannel); err != nil {
		return fmt.Errorf("listen on %s: %w", HostStatusChannel, err)
	}
	consumeHostStatusNotifications(ctx, listener.Notify, logger, fn)
	return nil
}

// consumeHostStatusNotifications calls fn for each valid notification on ch
// until ctx is done or ch is closed. A nil notification (sent by pq after a
// reconnect) and undecodable payloads are skipped.
func consumeHostStatusNotifications(
	ctx context.Context, ch <-chan *pq.Notification, logger *slog.Logger, fn func(HostStatusChange),
) {
	for {
		select {
		case <-ctx.Done():
			return
		case n, ok := <-ch:
			if !ok {
				return
			}
			if n == nil {
				continue
			}
			change, err := parseHostStatusChange(n.Extra)
			if err != nil {
				logger.Warn("Skipping host status notification", "error", err)
				continue
			}
			fn(change)
		}
	}
}
