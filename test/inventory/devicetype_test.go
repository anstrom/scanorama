//go:build integration || inventorybench

package inventory

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

// Each batch reads host facts, decisions and observations once. The
// resolver shares all six classifier queries, including certificates.
const osResolverReads = 3
const classifierReads = 6

// A refresh first reads the Kubernetes inventory once in a snapshot:
// BEGIN, the query and ROLLBACK when nothing changed.
const kubernetesReads = 3

func refresher(database *db.DB) *services.DeviceTypeReclassifier {
	return services.NewDeviceTypeReclassifier(db.NewHostRepository(database), slog.New(slog.DiscardHandler))
}

// checkRefresh counts statements per batch, including BEGIN and COMMIT or ROLLBACK.
func checkRefresh(t *testing.T, ctx context.Context, cfg *db.Config, size int) {
	t.Helper()
	// Saving rereads the same signals under lock, then writes the result.
	const batch, read = 100, 2 + classifierReads + osResolverReads
	const save = read + 2
	proxied, recorder := through(t, cfg)
	database := connect(t, ctx, proxied)
	ids, err := db.NewHostRepository(database).ListInferableHostIDs(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, ids)
	batches := (len(ids) + batch - 1) / batch
	r := refresher(database)
	for _, cost := range []int{read + save, read} {
		taken := recorder.record(func() { require.NoError(t, r.RefreshAll(ctx)) })
		t.Logf("%d hosts: %d statements", size, len(taken))
		assert.Len(t, taken, 1+kubernetesReads+batches*cost)
	}
}
