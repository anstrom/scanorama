// Package db — unit tests for the host status notification listener.
package db

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseHostStatusChange_Valid(t *testing.T) {
	// The payload shape the 037 trigger builds with json_build_object.
	payload := `{"host_id":"7d2c0d6e-1f0a-4c8e-9f55-2b8d4f1e6a01","ip_address":"192.168.1.9",` +
		`"old_status":"up","new_status":"down","changed_at":"2026-12-14T21:00:00.123456+01:00"}`

	c, err := parseHostStatusChange(payload)
	require.NoError(t, err)
	assert.Equal(t, "7d2c0d6e-1f0a-4c8e-9f55-2b8d4f1e6a01", c.HostID)
	assert.Equal(t, "192.168.1.9", c.IPAddress)
	assert.Equal(t, "up", c.OldStatus)
	assert.Equal(t, "down", c.NewStatus)
	assert.True(t, c.ChangedAt.Equal(time.Date(2026, 12, 14, 20, 0, 0, 123456000, time.UTC)))
}

func TestParseHostStatusChange_Invalid(t *testing.T) {
	for name, payload := range map[string]string{
		"not json":       "nope",
		"missing status": `{"host_id":"h1","ip_address":"10.0.0.1"}`,
		"missing host":   `{"new_status":"up"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseHostStatusChange(payload)
			assert.Error(t, err)
		})
	}
}

func TestConsumeHostStatusNotifications_SkipsBadAndStopsOnClose(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ch := make(chan *pq.Notification, 4)
	ch <- nil // pq sends nil after a reconnect
	ch <- &pq.Notification{Channel: HostStatusChannel, Extra: "garbage"}
	ch <- &pq.Notification{Channel: HostStatusChannel, Extra: `{"host_id":"h1","ip_address":"10.0.0.1",` +
		`"old_status":"down","new_status":"up","changed_at":"2026-12-14T20:00:00Z"}`}
	close(ch)

	var got []HostStatusChange
	consumeHostStatusNotifications(context.Background(), ch, logger, func(c HostStatusChange) {
		got = append(got, c)
	})

	require.Len(t, got, 1)
	assert.Equal(t, "h1", got[0].HostID)
	assert.Equal(t, "up", got[0].NewStatus)
}

func TestConsumeHostStatusNotifications_StopsOnCancel(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		consumeHostStatusNotifications(ctx, make(chan *pq.Notification), logger, func(HostStatusChange) {})
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("consumer did not stop on context cancel")
	}
}
