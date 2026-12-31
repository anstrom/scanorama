//go:build integration

package services

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/test/helpers"
)

// newHostAlertService returns an AlertService on the real database with one
// rule for the host, and the events it delivers for that host.
func newHostAlertService(
	t *testing.T, database *db.DB, hostID uuid.UUID, trigger string,
) (service *AlertService, events <-chan WebhookEvent) {
	t.Helper()
	repo := db.NewAlertRepository(database)
	// The rule is deleted with its host.
	_, err := repo.CreateAlertRule(context.Background(), db.CreateAlertRuleInput{
		HostID: &hostID, Trigger: trigger, ChannelURL: "https://alerts.example.com/hook",
	})
	require.NoError(t, err)
	delivered := make(chan WebhookEvent, 10)
	return newTestAlertService(repo, &mockWebhookDeliverer{
		deliverToURLFn: func(_ context.Context, _ string, event WebhookEvent) error {
			if event.Payload.(alertPayload).HostID == hostID {
				delivered <- event
			}
			return nil
		},
	}), delivered
}

func requireAlert(t *testing.T, delivered <-chan WebhookEvent, eventType string) {
	t.Helper()
	select {
	case event := <-delivered:
		require.Equal(t, eventType, event.Type)
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s alert was delivered", eventType)
	}
}

func requireNoAlert(t *testing.T, delivered <-chan WebhookEvent) {
	t.Helper()
	select {
	case event := <-delivered:
		t.Fatalf("unexpected alert: %+v", event)
	case <-time.After(50 * time.Millisecond):
	}
}

// An event's changed_at is the start of its transaction, so another scan can
// finish and evaluate alerts after that time and before the commit (#1767).
func TestEvaluateRecentAlerts_ChangeCommittedAfterAnotherEvaluation(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	hostID := uuid.New()
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`,
		hostID, fmt.Sprintf("198.18.%d.%d", hostID[0], hostID[1]))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, hostID)
		assert.NoError(t, err)
	})
	svc, delivered := newHostAlertService(t, database, hostID, db.AlertTriggerBoth)
	svc.EvaluateRecentAlerts()

	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `UPDATE hosts SET status = 'gone' WHERE id = $1`, hostID)
	require.NoError(t, err)
	svc.EvaluateRecentAlerts()
	requireNoAlert(t, delivered)

	require.NoError(t, tx.Commit())
	svc.EvaluateRecentAlerts()
	requireAlert(t, delivered, EventHostOffline)

	// A change from before a restart, however long ago, is evaluated once for a
	// rule that existed then.
	_, err = database.ExecContext(ctx,
		`UPDATE alert_rules SET created_at = created_at - INTERVAL '1 day' WHERE host_id = $1`, hostID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE hosts SET status = 'up' WHERE id = $1`, hostID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE host_status_events SET changed_at = changed_at - INTERVAL '1 hour'
		WHERE host_id = $1 AND to_status = 'up'`, hostID)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(svc.EvaluateRecentAlerts)
	}
	wg.Wait()
	requireAlert(t, delivered, EventHostOnline)
	requireNoAlert(t, delivered)
}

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
	_, err = database.ExecContext(ctx,
		`INSERT INTO discovery_jobs (id, network, method, status) VALUES ($1, $2, 'tcp', 'running')`, runID, cidr)
	require.NoError(t, err)
	t.Cleanup(func() {
		bg := context.Background()
		_, err := database.ExecContext(bg,
			`DELETE FROM hosts WHERE id = $1 OR ip_address = $2::inet`, hostID, responding)
		assert.NoError(t, err)
		_, err = database.ExecContext(bg,
			`DELETE FROM discovery_jobs WHERE id = $1`, runID)
		assert.NoError(t, err)
	})
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`, hostID, missing)
	require.NoError(t, err)
	svc, delivered := newHostAlertService(t, database, hostID, db.AlertTriggerOffline)
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		return &nmapexec.Report{Run: nmap.Run{Hosts: []nmap.Host{{
			Status:    nmap.Status{State: "up", Reason: "syn-ack"},
			Addresses: []nmap.Address{{Addr: responding, AddrType: "ipv4"}},
		}}}}, nil, nil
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
