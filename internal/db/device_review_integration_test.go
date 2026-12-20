package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// Exercise the real conflict clause, row locks and rollback on PostgreSQL.
func TestDeviceReviewDecisions(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDeviceRepository(database)
	actor := DecisionActor{Kind: "config_key"}
	host := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address) VALUES ($1, '192.0.2.237')`, host)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := database.ExecContext(ctx, "DELETE FROM device_suggestion_decisions WHERE host_id=$1", host)
		assert.NoError(t, cleanupErr)
		_, cleanupErr = database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, host)
		assert.NoError(t, cleanupErr)
	})
	newDevice := func(name string) uuid.UUID {
		device, createErr := repo.CreateDevice(ctx, CreateDeviceInput{Name: name})
		require.NoError(t, createErr)
		t.Cleanup(func() { assert.NoError(t, repo.DeleteDevice(ctx, device.ID)) })
		return device.ID
	}
	pending := func() []DeviceSuggestion {
		suggestions, queryErr := repo.GetSuggestionsForDiscovery(ctx, []uuid.UUID{host})
		require.NoError(t, queryErr)
		require.NotNil(t, suggestions)
		return suggestions
	}

	first, second := newDevice("Printer"), newDevice("Laptop")
	const reason = "Same name"
	require.NoError(t, repo.UpsertSuggestion(ctx, host, first, 40, reason))
	initial := pending()
	require.Len(t, initial, 1)
	assert.Equal(t, "Printer", initial[0].DeviceName)
	oldID := initial[0].ID
	require.NoError(t, repo.DismissSuggestion(ctx, oldID, actor))
	require.NoError(t, repo.UpsertSuggestion(ctx, host, first, 45, reason))
	assert.Empty(t, pending(), "score changes must preserve Keep separate")
	require.NoError(t, repo.DismissSuggestion(ctx, oldID, actor), "replay the same choice")
	assert.True(t, errors.IsConflict(repo.AcceptSuggestion(ctx, oldID, actor)))

	require.NoError(t, repo.UpsertSuggestion(ctx, host, first, 75, "Same name and MAC"))
	changed := pending()
	require.Len(t, changed, 1)
	assert.NotEqual(t, oldID, changed[0].ID)
	assert.True(t, errors.IsNotFound(repo.AcceptSuggestion(ctx, oldID, actor)))
	assert.True(t, errors.IsNotFound(repo.DismissSuggestion(ctx, oldID, actor)))

	require.NoError(t, repo.AttachHost(ctx, first, host))
	assert.True(t, errors.IsNotFound(repo.DismissSuggestion(ctx, changed[0].ID, actor)),
		"manual link invalidates dismissal")
	require.NoError(t, repo.DetachHost(ctx, first, host))
	require.NoError(t, repo.UpsertSuggestion(ctx, host, second, 50, reason))
	choices := pending()
	require.Len(t, choices, 2)
	assert.Equal(t, changed[0].ID, choices[0].ID)

	// Two operators choose different devices. Exactly one may win.
	results := make(chan error, len(choices))
	for _, choice := range choices {
		go func() { results <- repo.AcceptSuggestion(ctx, choice.ID, actor) }()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.True(t, errors.IsConflict(b), "losing claim returned %v", b)
	assert.Empty(t, pending(), "linked hosts need no further review")

	var winner uuid.UUID
	require.NoError(t, database.GetContext(ctx, &winner, `SELECT device_id FROM hosts WHERE id = $1`, host))
	require.Contains(t, []uuid.UUID{first, second}, winner)
	require.NoError(t, repo.DetachHost(ctx, winner, host))
	remaining := pending()
	require.Len(t, remaining, 1, "conflicting claim must roll back")
	assert.NotEqual(t, winner, remaining[0].DeviceID)

	history, total, err := repo.GetDeviceDecisions(ctx, host, 0, 1)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, int64(2), total, "losing claims must not be recorded")
	assert.Equal(t, decisionMerge, history[0].Action)
	assert.Equal(t, winner, history[0].DeviceID)
	require.NoError(t, repo.AcceptSuggestion(ctx, history[0].SuggestionID, actor))
	assert.Len(t, pending(), 1, "retry must not undo the manual detach")
	earlier, total, err := repo.GetDeviceDecisions(ctx, host, 1, 1)
	require.NoError(t, err)
	require.Len(t, earlier, 1)
	assert.Equal(t, int64(2), total)
	assert.Equal(t, oldID, earlier[0].SuggestionID)
	assert.Equal(t, decisionSeparate, earlier[0].Action)
	assert.Equal(t, 40, earlier[0].ConfidenceScore)
	require.NotNil(t, earlier[0].ConfidenceReason)
	assert.Equal(t, reason, *earlier[0].ConfidenceReason)
	assert.Equal(t, "Printer", earlier[0].DeviceName)
	assert.Equal(t, "192.0.2.237", earlier[0].ObservedIP)
}

// The same suggestion can be open in two browsers when a decision is made.
func TestDeviceDecisionConcurrentReview(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDeviceRepository(database)
	host := uuid.New()
	_, err := database.ExecContext(ctx, "INSERT INTO hosts (id, ip_address) VALUES ($1, '192.0.2.236')", host)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", host)
		assert.NoError(t, cleanupErr)
		_, cleanupErr = database.ExecContext(ctx, "DELETE FROM device_suggestion_decisions WHERE host_id=$1", host)
		assert.NoError(t, cleanupErr)
	})
	device, err := repo.CreateDevice(ctx, CreateDeviceInput{Name: "Lab"})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, repo.DeleteDevice(ctx, device.ID)) })
	require.NoError(t, repo.UpsertSuggestion(ctx, host, device.ID, 65, "Shared name"))
	suggestions, err := repo.GetSuggestionsForDiscovery(ctx, []uuid.UUID{host})
	require.NoError(t, err)
	require.Len(t, suggestions, 1)
	id := suggestions[0].ID

	// The identity constraint rejects incomplete attribution. No link or
	// decision survives the failed write, and the suggestion can be retried.
	require.Error(t, repo.AcceptSuggestion(ctx, id, DecisionActor{Kind: "oidc"}))
	history, total, err := repo.GetDeviceDecisions(ctx, host, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, []DeviceDecision{}, history)
	assert.Zero(t, total)
	actor := DecisionActor{Kind: "oidc", Name: "Sam", OIDCIssuer: "https://id.example", OIDCSubject: "reviewer"}
	results := make(chan error, 2)
	go func() { results <- repo.AcceptSuggestion(ctx, id, actor) }()
	go func() { results <- repo.DismissSuggestion(ctx, id, actor) }()
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.True(t, errors.IsConflict(b), "losing review returned %v", b)
	var linked bool
	require.NoError(t, database.GetContext(ctx, &linked,
		"SELECT device_id IS NOT NULL FROM hosts WHERE id=$1", host))
	var recorded bool
	require.NoError(t, database.GetContext(ctx, &recorded, `SELECT EXISTS(
		SELECT 1 FROM device_suggestion_decisions WHERE suggestion_id=$1
		  AND actor_name=$2 AND oidc_issuer=$3 AND oidc_subject=$4 AND api_key_id IS NULL
	)`, id, actor.Name, actor.OIDCIssuer, actor.OIDCSubject))
	assert.True(t, recorded)
	newName := "Renamed"
	_, err = repo.UpdateDevice(ctx, device.ID, UpdateDeviceInput{Name: &newName})
	require.NoError(t, err)
	history, total, err = repo.GetDeviceDecisions(ctx, host, 0, 10)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, int64(1), total)
	assert.Equal(t, linked, history[0].Action == decisionMerge)
	assert.Equal(t, "Lab", history[0].DeviceName)
	assert.Equal(t, "oidc", history[0].ActorKind)
	assert.False(t, history[0].DecidedAt.IsZero())
}

// A manual attach must not undo another review, even if the two requests race.
func TestManualAttachCompetesWithReview(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDeviceRepository(database)
	host := uuid.New()
	_, err := database.ExecContext(ctx, "INSERT INTO hosts (id, ip_address) VALUES ($1, '192.0.2.235')", host)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := database.ExecContext(ctx, "DELETE FROM device_suggestion_decisions WHERE host_id=$1", host)
		assert.NoError(t, cleanupErr)
		_, cleanupErr = database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", host)
		assert.NoError(t, cleanupErr)
	})
	manual, err := repo.CreateDevice(ctx, CreateDeviceInput{Name: "Manual"})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, repo.DeleteDevice(ctx, manual.ID)) })
	proposed, err := repo.CreateDevice(ctx, CreateDeviceInput{Name: "Proposed"})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, repo.DeleteDevice(ctx, proposed.ID)) })
	require.NoError(t, repo.UpsertSuggestion(ctx, host, proposed.ID, 50, "Same name"))
	suggestions, err := repo.GetSuggestionsForDiscovery(ctx, []uuid.UUID{host})
	require.NoError(t, err)
	require.Len(t, suggestions, 1)

	results := make(chan error, 1)
	go func() { results <- repo.AttachHost(ctx, manual.ID, host) }()
	reviewErr := repo.AcceptSuggestion(ctx, suggestions[0].ID, DecisionActor{Kind: "config_key"})
	manualErr := <-results
	winner, other := proposed.ID, manual.ID
	if reviewErr == nil {
		require.True(t, errors.IsConflict(manualErr), "manual attach returned %v", manualErr)
	} else {
		require.True(t, errors.IsConflict(reviewErr), "review returned %v", reviewErr)
		require.NoError(t, manualErr)
		winner, other = manual.ID, proposed.ID
	}

	// Retrying the same link is a no-op, including host update triggers.
	version := func(owner uuid.UUID) string {
		t.Helper()
		var xid string
		require.NoError(t, database.GetContext(ctx, &xid,
			"SELECT xmin::text FROM hosts WHERE id=$1 AND device_id=$2", host, owner))
		return xid
	}
	before := version(winner)
	require.NoError(t, repo.AttachHost(ctx, winner, host))
	assert.True(t, errors.IsConflict(repo.AttachHost(ctx, other, host)))
	assert.Equal(t, before, version(winner))
	require.NoError(t, repo.DetachHost(ctx, winner, host))
	require.NoError(t, repo.AttachHost(ctx, other, host))
	assert.NotEqual(t, before, version(other))

	history, total, err := repo.GetDeviceDecisions(ctx, host, 0, 1)
	require.NoError(t, err)
	if reviewErr == nil {
		require.Len(t, history, 1)
		assert.Equal(t, proposed.ID, history[0].DeviceID)
		assert.Equal(t, decisionMerge, history[0].Action)
	} else {
		assert.Zero(t, total, "a losing review must not be recorded")
	}
}
