//go:build integration

package services

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

// Scans apply the exclusions of every network that overlaps their target, so
// the map must show them on each of those networks, and only there.
func TestOverviewService_AddressMap_ExclusionsOfOverlappingNetworks(t *testing.T) {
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

	const outer, inner, sibling = "127.40.0.0/16", "127.40.5.0/24", "127.41.5.0/24"
	cleanup := func() {
		_, err := database.ExecContext(context.Background(),
			`DELETE FROM networks WHERE cidr IN ($1::cidr, $2::cidr, $3::cidr)`, outer, inner, sibling)
		assert.NoError(t, err)
	}
	// Clear rows a killed earlier run may have left behind.
	cleanup()
	t.Cleanup(cleanup)

	insertNetwork := func(cidr string, active bool) uuid.UUID {
		id := uuid.New()
		_, err := database.ExecContext(ctx,
			`INSERT INTO networks (id, name, cidr, is_active) VALUES ($1, $2, $3::cidr, $4)`,
			id, "overview-"+id.String(), cidr, active)
		require.NoError(t, err)
		return id
	}
	// Scans apply an inactive network's exclusions too.
	outerID := insertNetwork(outer, false)
	innerID := insertNetwork(inner, true)
	siblingID := insertNetwork(sibling, true)

	repo := db.NewNetworkRepository(database)
	for _, cidr := range []string{"127.40.5.0/28", "127.41.5.0/28"} {
		_, err := repo.InsertExclusion(ctx, &outerID, cidr, "")
		require.NoError(t, err)
	}
	_, err = repo.InsertExclusion(ctx, &innerID, "127.40.5.64/28", "")
	require.NoError(t, err)

	m, err := NewOverviewService(db.NewHostRepository(database), repo, nil).AddressMap(ctx, time.Now())
	require.NoError(t, err)

	excluded := map[uuid.UUID][]ExcludedCells{}
	for i := range m.Networks {
		excluded[m.Networks[i].ID] = m.Networks[i].Excluded
	}
	assert.Subset(t, excluded[innerID], []ExcludedCells{{Offset: 0, Count: 16}, {Offset: 64, Count: 16}})
	require.Contains(t, excluded, siblingID)
	assert.NotContains(t, excluded[siblingID], ExcludedCells{Offset: 0, Count: 16},
		"the sibling does not overlap the network the exclusion belongs to")
}
