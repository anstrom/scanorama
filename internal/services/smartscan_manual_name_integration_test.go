//go:build integration

package services

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// Smart scan loads hosts one at a time and as a list; both must carry the
// hostname source that makes a typed name count.
func TestSmartScanLoadsManualHostnameSource(t *testing.T) {
	database, closeDB := setupTestDB(t)
	t.Cleanup(closeDB)
	ctx := context.Background()
	repo := db.NewHostRepository(database)

	seed := uuid.New()
	ip := db.IPAddr{IP: []byte{127, seed[0], seed[1], seed[2]}}.String()
	created, err := repo.CreateHost(ctx, db.CreateHostInput{IPAddress: ip, Hostname: "host-12", Status: "up"})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", created.ID)
		require.NoError(t, err)
	})

	loaded, err := repo.GetHost(ctx, created.ID)
	require.NoError(t, err)
	listed, _, err := repo.ListHosts(ctx, &db.HostFilters{Network: ip + "/32"}, 0, 2)
	require.NoError(t, err)
	require.Len(t, listed, 1)

	for name, host := range map[string]*db.Host{"get": loaded, "list": listed[0]} {
		require.NotNil(t, host.HostnameSource, name)
		assert.Equal(t, db.HostnameSourceManual, *host.HostnameSource, name)
		assert.NotContains(t, gapStages(host, true, false, false), stageIdentityEnrichment, name)
	}
}
