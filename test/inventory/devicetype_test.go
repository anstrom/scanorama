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

func refresher(database *db.DB) *services.DeviceTypeReclassifier {
	return services.NewDeviceTypeReclassifier(db.NewHostRepository(database), slog.New(slog.DiscardHandler))
}

// checkRefresh counts statements per batch, including BEGIN and COMMIT or ROLLBACK.
func checkRefresh(t *testing.T, ctx context.Context, cfg *db.Config, size int) {
	t.Helper()
	// Saving rereads the same signals under lock, then writes the result.
	const batch, read = 100, 8
	const save = read + 2
	batches := (size + batch - 1) / batch
	proxied, recorder := through(t, cfg)
	r := refresher(connect(t, ctx, proxied))
	for _, cost := range []int{read + save, read} {
		taken := recorder.record(func() { require.NoError(t, r.RefreshAll(ctx)) })
		t.Logf("%d hosts: %d statements", size, len(taken))
		assert.Len(t, taken, 1+batches*cost)
	}
}
