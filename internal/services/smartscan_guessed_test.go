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

// TestQueryHasServices_IgnoresGuessedServices runs queryHasServices against a
// real database: a service name guessed from the port catalog does not count,
// and the same port identified later by the HTTP grabber does.
func TestQueryHasServices_IgnoresGuessedServices(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	const ip = "127.10.38.5"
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

	held, err := banners.UpsertPortBanner(ctx, ip, &db.PortBanner{
		HostID: hostID, Port: 8123, Protocol: db.ProtocolTCP, Service: &name, ServiceGuessed: true,
	})
	require.NoError(t, err)
	require.True(t, held)
	has, err := svc.queryHasServices(ctx, hostID)
	require.NoError(t, err)
	assert.False(t, has, "a catalog guess is not an identified service")

	httpName := "http"
	held, err = banners.UpsertHTTPPortData(ctx, ip, &db.PortBanner{
		HostID: hostID, Port: 8123, Protocol: db.ProtocolTCP, Service: &httpName,
	})
	require.NoError(t, err)
	require.True(t, held)
	has, err = svc.queryHasServices(ctx, hostID)
	require.NoError(t, err)
	assert.True(t, has, "an HTTP-identified service counts")
}
