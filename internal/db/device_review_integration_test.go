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
	host := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address) VALUES ($1, '192.0.2.237')`, host)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, host)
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
	require.NoError(t, repo.DismissSuggestion(ctx, oldID))
	require.NoError(t, repo.UpsertSuggestion(ctx, host, first, 45, reason))
	assert.Empty(t, pending(), "score changes must preserve Keep separate")

	require.NoError(t, repo.UpsertSuggestion(ctx, host, first, 75, "Same name and MAC"))
	changed := pending()
	require.Len(t, changed, 1)
	assert.NotEqual(t, oldID, changed[0].ID)
	assert.True(t, errors.IsNotFound(repo.AcceptSuggestion(ctx, oldID)))
	assert.True(t, errors.IsNotFound(repo.DismissSuggestion(ctx, oldID)))

	require.NoError(t, repo.AttachHost(ctx, first, host))
	assert.True(t, errors.IsNotFound(repo.DismissSuggestion(ctx, changed[0].ID)), "manual link invalidates dismissal")
	require.NoError(t, repo.DetachHost(ctx, first, host))
	require.NoError(t, repo.UpsertSuggestion(ctx, host, second, 50, reason))
	choices := pending()
	require.Len(t, choices, 2)
	assert.Equal(t, changed[0].ID, choices[0].ID)

	// Two operators choose different devices. Exactly one may win.
	results := make(chan error, len(choices))
	for _, choice := range choices {
		go func() { results <- repo.AcceptSuggestion(ctx, choice.ID) }()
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
}
