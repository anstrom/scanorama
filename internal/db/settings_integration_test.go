//go:build integration

// Package db — integration tests for SettingsRepository.
// These tests require a running Postgres instance and will be skipped
// automatically in short mode or when no database is reachable.
package db

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// ── ListSettings ───────────────────────────────────────────────────────────────

func TestSettings_ListSettings_ReturnsSeedRows(t *testing.T) {
	db := connectTestDB(t)

	repo := NewSettingsRepository(db)
	settings, err := repo.ListSettings(context.Background())

	require.NoError(t, err)
	keys := make(map[string]string, len(settings))
	for _, s := range settings {
		keys[s.Key] = s.Value
	}
	assert.Contains(t, keys, "retention.auto_purge_days")
	assert.Contains(t, keys, "retention.max_scan_history")
	assert.Contains(t, keys, "identity.rank_order")
	for _, key := range removedSettings {
		assert.NotContains(t, keys, key)
	}
}

var removedSettings = []string{
	"scan.default_timing", "scan.max_concurrent", "discovery.ping_timeout_ms", "discovery.methods",
	"notifications.scan_complete", "notifications.host_down", "notifications.new_host",
}

func TestSettings_ListSettings_OrderedByKey(t *testing.T) {
	db := connectTestDB(t)

	repo := NewSettingsRepository(db)
	settings, err := repo.ListSettings(context.Background())

	require.NoError(t, err)
	for i := 1; i < len(settings); i++ {
		assert.LessOrEqual(t, settings[i-1].Key, settings[i].Key,
			"expected settings ordered by key, got %q before %q",
			settings[i-1].Key, settings[i].Key)
	}
}

// ── GetSetting ─────────────────────────────────────────────────────────────────

func TestSettings_GetSetting_Exists(t *testing.T) {
	db := connectTestDB(t)

	repo := NewSettingsRepository(db)
	s, err := repo.GetSetting(context.Background(), "retention.auto_purge_days")

	require.NoError(t, err)
	require.NotNil(t, s)
	assert.Equal(t, "retention.auto_purge_days", s.Key)
	assert.Equal(t, "int", s.Type)
	assert.NotEmpty(t, s.Description)
}

func TestSettings_GetSetting_NotFound(t *testing.T) {
	db := connectTestDB(t)

	repo := NewSettingsRepository(db)
	_, err := repo.GetSetting(context.Background(), "this.key.does.not.exist")

	require.Error(t, err)
	assert.True(t, errors.IsNotFound(err), "expected ErrNotFound, got: %v", err)
}

// ── SetSetting (write → read-back) ────────────────────────────────────────────

func TestSettings_SetSetting_WriteThenReadBack(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()

	repo := NewSettingsRepository(db)

	// Restore original value at end of test.
	orig, err := repo.GetSetting(ctx, "discovery.auto_scan_max_hosts")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = repo.SetSetting(ctx, "discovery.auto_scan_max_hosts", orig.Value)
	})

	require.NoError(t, repo.SetSetting(ctx, "discovery.auto_scan_max_hosts", "99"))

	got, err := repo.GetSetting(ctx, "discovery.auto_scan_max_hosts")
	require.NoError(t, err)
	assert.Equal(t, "99", got.Value)
}

func TestSettings_SetSetting_BoolRoundTrip(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()

	repo := NewSettingsRepository(db)

	orig, err := repo.GetSetting(ctx, "discovery.auto_scan_new_hosts")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = repo.SetSetting(ctx, "discovery.auto_scan_new_hosts", orig.Value)
	})

	// Toggle the bool value and read back.
	newVal := "false"
	if orig.Value == "false" {
		newVal = "true"
	}
	require.NoError(t, repo.SetSetting(ctx, "discovery.auto_scan_new_hosts", newVal))

	got, err := repo.GetSetting(ctx, "discovery.auto_scan_new_hosts")
	require.NoError(t, err)
	assert.Equal(t, newVal, got.Value)
}

// It runs in a database of its own: a retention limit deletes scan history, so
// a test must not set one in the shared database, not even for a moment.
func TestSettings_SetSetting_UpdatedAtAdvances(t *testing.T) {
	ctx := t.Context()
	database := newDiscoveryScratchDB(t)
	repo := NewSettingsRepository(database)

	others, err := repo.ListSettings(ctx)
	require.NoError(t, err)
	isLimit := func(s Setting) bool { return s.Key == "retention.auto_purge_days" }
	others = slices.DeleteFunc(others, isLimit)
	before, err := repo.GetSetting(ctx, "retention.auto_purge_days")
	require.NoError(t, err)

	require.NoError(t, repo.SetSetting(ctx, "retention.auto_purge_days", "2"))

	after, err := repo.GetSetting(ctx, "retention.auto_purge_days")
	require.NoError(t, err)
	assert.True(t, !after.UpdatedAt.Before(before.UpdatedAt),
		"updated_at should advance; before=%v after=%v", before.UpdatedAt, after.UpdatedAt)
	settings, err := repo.ListSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, others, slices.DeleteFunc(settings, isLimit), "other settings stay as they were")
}

func TestSettings_SetSetting_UnknownKeyReturnsNotFound(t *testing.T) {
	db := connectTestDB(t)

	repo := NewSettingsRepository(db)
	err := repo.SetSetting(context.Background(), "not.a.real.key", "42")

	require.Error(t, err)
	assert.True(t, errors.IsNotFound(err), "expected ErrNotFound, got: %v", err)
}

func TestSettings_SetSetting_AllSeedKeysAreWritable(t *testing.T) {
	db := connectTestDB(t)
	ctx := context.Background()

	repo := NewSettingsRepository(db)
	settings, err := repo.ListSettings(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, settings)

	for _, s := range settings {
		// Write back the same value — should always succeed.
		err := repo.SetSetting(ctx, s.Key, s.Value)
		assert.NoError(t, err, "SetSetting(%q) failed", s.Key)
	}
}
