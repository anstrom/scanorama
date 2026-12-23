//go:build integration

package services

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/test/helpers"
)

func TestDiscoveryEvaluatesOfflineAlertsAfterPersistingGoneHost(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	runID, hostID := uuid.New(), uuid.New()
	base := runID[1] & 0xfc
	cidr := fmt.Sprintf("198.19.%d.%d/30", runID[0], base)
	missing := fmt.Sprintf("198.19.%d.%d", runID[0], base+1)
	responding := fmt.Sprintf("198.19.%d.%d", runID[0], base+2)
	var occupied bool
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM hosts WHERE ip_address <<= $1::cidr)`, cidr).Scan(&occupied))
	require.False(t, occupied, "test range already contains fixture data")
	_, err = database.ExecContext(ctx, `INSERT INTO discovery_jobs (id, network, method) VALUES ($1, $2, 'tcp')`, runID, cidr)
	require.NoError(t, err)
	t.Cleanup(func() {
		bg := context.Background()
		_, err := database.ExecContext(bg, `DELETE FROM hosts WHERE id = $1 OR ip_address = $2::inet`, hostID, responding)
		assert.NoError(t, err)
		_, err = database.ExecContext(bg, `DELETE FROM discovery_jobs WHERE id = $1`, runID)
		assert.NoError(t, err)
	})
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`, hostID, missing)
	require.NoError(t, err)
	alertRepo := db.NewAlertRepository(database)
	delivered := make(chan WebhookEvent, 2)
	svc := newTestAlertService(&mockAlertRepo{
		alertEvaluationTimeFn:       alertRepo.AlertEvaluationTime,
		getStatusTransitionsSinceFn: alertRepo.GetStatusTransitionsSince,
		listAlertRulesFn: func(context.Context) ([]*db.AlertRule, error) {
			return []*db.AlertRule{{ID: uuid.New(), HostID: &hostID, Trigger: db.AlertTriggerOffline, Enabled: true}}, nil
		},
	}, &mockWebhookDeliverer{
		deliverToURLFn: func(_ context.Context, _ string, event WebhookEvent) error {
			delivered <- event
			return nil
		},
	})
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return &nmap.Run{Hosts: []nmap.Host{{
			Status: nmap.Status{State: "up", Reason: "syn-ack"}, Addresses: []nmap.Address{{Addr: responding, AddrType: "ipv4"}},
		}}}, nil, nil
	})
	engine := discovery.NewEngine(database)
	engine.SetResultsStoredHook(svc.EvaluateRecentAlerts)
	_, err = engine.ScanNetwork(ctx, &discovery.Config{Network: cidr, Method: "tcp"}, runID)
	require.NoError(t, err)

	select {
	case event := <-delivered:
		assert.Equal(t, EventHostOffline, event.Type)
		payload := event.Payload.(alertPayload)
		assert.Equal(t, hostID, payload.HostID)
		assert.Equal(t, db.HostStatusGone, payload.ToStatus)
	case <-ctx.Done():
		t.Fatal("discovery did not trigger an offline alert")
	}
	// The next evaluation after an overlapping scan must not deliver it again.
	svc.EvaluateRecentAlerts()
	select {
	case <-delivered:
		t.Fatal("the same offline transition was delivered twice")
	case <-time.After(50 * time.Millisecond):
	}
}
