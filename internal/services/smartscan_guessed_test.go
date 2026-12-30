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

// TestScanKnowledge_IgnoresGuessedServices checks service evidence against a
// real database: a service name guessed from the port catalog does not count,
// and the same port identified later by the HTTP grabber does.
func TestScanKnowledge_IgnoresGuessedServices(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	const ip = "127.93.38.5"
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
	require.NoError(t, err)
	hostID := uuid.New()
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
		 VALUES ($1, $2::inet, 'up', 'tcp', NOW(), NOW())`, hostID, ip)
	require.NoError(t, err)
	defer func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, hostID)
	}()

	svc := &SmartScanService{
		database:  database,
		smartRepo: db.NewSmartScanRepository(database),
	}
	banners := db.NewBannerRepository(database)
	name := "home-assistant"

	read, err := banners.BeginRead(ctx)
	require.NoError(t, err)
	held, err := banners.UpsertPortBanner(ctx, ip, &db.PortBanner{
		Read: read, HostID: hostID, Port: 8123, Protocol: db.ProtocolTCP, Service: &name, ServiceGuessed: true,
	})
	require.NoError(t, err)
	require.True(t, held)
	has, err := svc.smartRepo.Knowledge(ctx, []uuid.UUID{hostID})
	require.NoError(t, err)
	assert.False(t, has[hostID].HasServices, "a catalog guess is not an identified service")

	httpName := "http"
	read, err = banners.BeginRead(ctx)
	require.NoError(t, err)
	held, err = banners.UpsertPortBanner(ctx, ip, &db.PortBanner{
		Read: read, HostID: hostID, Port: 8123, Protocol: db.ProtocolTCP, Service: &httpName,
	})
	require.NoError(t, err)
	require.True(t, held)
	has, err = svc.smartRepo.Knowledge(ctx, []uuid.UUID{hostID})
	require.NoError(t, err)
	assert.True(t, has[hostID].HasServices, "an HTTP-identified service counts")
}
