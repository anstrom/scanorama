//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostIgnoreScanningFilter(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewHostRepository(database)
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, ignore_scanning, exclude_scheduled_scans) VALUES
			($1, '192.0.2.1', true, false), ($2, '192.0.2.2', false, true),
			($3, '192.0.2.3', true, true), ($4, '192.0.2.4', NULL, false)`, a, b, c, d)
	require.NoError(t, err)

	for paused, want := range map[bool][]uuid.UUID{true: {a, c}, false: {b, d}} {
		filters := &HostFilters{IgnoreScanning: &paused, SortBy: "ip_address", SortOrder: "asc"}
		for offset, id := range want {
			rows, total, err := repo.ListHosts(ctx, filters, offset, 1)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.EqualValues(t, len(want), total)
			assert.Equal(t, id, rows[0].ID)
			assert.Equal(t, paused, rows[0].IgnoreScanning)
		}
		ids, err := repo.ListHostIDs(ctx, filters, 0)
		require.NoError(t, err)
		assert.ElementsMatch(t, want, ids)
		coverage, err := repo.HostCoverage(ctx, filters)
		require.NoError(t, err)
		assert.Equal(t, len(want), coverage.Total)
	}
	ids, err := repo.ListHostIDs(ctx, &HostFilters{}, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{a, b, c, d}, ids)
}

func TestHostScanningFlagsSurviveReload(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewHostRepository(database)
	id := uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address) VALUES ($1, '192.0.2.5')`, id)
	require.NoError(t, err)

	on, off := true, false
	for _, step := range []struct {
		input            UpdateHostInput
		paused, excluded bool
	}{
		{UpdateHostInput{ExcludeScheduledScans: &on}, false, true},
		{UpdateHostInput{IgnoreScanning: &on}, true, true},
		{UpdateHostInput{ExcludeScheduledScans: &off}, true, false},
		{UpdateHostInput{ExcludeScheduledScans: &on}, true, true},
		{UpdateHostInput{IgnoreScanning: &off}, false, true},
	} {
		_, err := repo.UpdateHost(ctx, id, step.input)
		require.NoError(t, err)
		host, err := repo.GetHost(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, step.paused, host.IgnoreScanning)
		assert.Equal(t, step.excluded, host.ExcludeScheduledScans)
	}
}
