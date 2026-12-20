//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

const (
	alertRetireRaceTimeout = 30 * time.Second
	alertRetireRaceWait    = 10 * time.Second
	alertRetireRacePoll    = 10 * time.Millisecond
)

// TestCreateAlertRuleWaitsForHostRetirement starts a host retirement that
// has not committed yet, then creates an alert rule for that host from
// another session. The insert must wait and follow the committed outcome.
func TestCreateAlertRuleWaitsForHostRetirement(t *testing.T) {
	t.Run("commit", func(t *testing.T) { checkAlertRetirement(t, true) })
	t.Run("rollback", func(t *testing.T) { checkAlertRetirement(t, false) })
}

func checkAlertRetirement(t *testing.T, retire bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), alertRetireRaceTimeout)
	defer cancel()
	database, _ := newDiscoveryScratchDB(ctx, t, "")

	hostID := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '192.0.2.44', 'up')`, hostID)
	require.NoError(t, err)

	// Session A retires the host and keeps its row lock.
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	var blocker int
	require.NoError(t, tx.GetContext(ctx, &blocker, "SELECT pg_backend_pid()"))

	// Session B creates the rule. On any early failure, cancel B and
	// release A's locks before the scratch database is dropped; cleanups
	// run in reverse, so this one runs before the drop.
	type createResult struct {
		rule *AlertRule
		err  error
	}
	done := make(chan createResult, 1)
	var worker sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = tx.Rollback()
		worker.Wait()
	})

	_, err = tx.ExecContext(ctx, `UPDATE hosts SET retired_at = now() WHERE id = $1`, hostID)
	require.NoError(t, err)
	worker.Go(func() {
		var result createResult
		result.rule, result.err = NewAlertRepository(database).CreateAlertRule(ctx, CreateAlertRuleInput{
			HostID:     &hostID,
			Trigger:    "both",
			ChannelURL: "https://example.invalid/hook",
		})
		done <- result
	})

	require.Eventually(t, func() bool {
		var waiting bool
		err := database.GetContext(ctx, &waiting, recountRaceWaitingQuery, blocker)
		return err == nil && waiting
	}, alertRetireRaceWait, alertRetireRacePoll, "alert rule creation never waited for the host retirement")
	if retire {
		require.NoError(t, tx.Commit())
	} else {
		require.NoError(t, tx.Rollback())
	}

	var result createResult
	select {
	case result = <-done:
	case <-time.After(alertRetireRaceWait):
		t.Fatal("alert rule creation did not finish after the transaction ended")
	}
	if !retire {
		require.NoError(t, result.err)
		require.NotNil(t, result.rule)
		require.Equal(t, &hostID, result.rule.HostID)
		return
	}
	require.Error(t, result.err)
	assert.Nil(t, result.rule)
	assert.True(t, errors.IsNotFound(result.err), "want a not-found error, got %v", result.err)

	var rules int
	require.NoError(t, database.GetContext(ctx, &rules,
		`SELECT count(*) FROM alert_rules WHERE host_id = $1`, hostID))
	assert.Zero(t, rules, "no alert rule may be stored for a retired host")
}
