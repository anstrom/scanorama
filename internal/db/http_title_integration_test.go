//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpsertHTTPPortData_KeepsTitleWhenResponseHasNone checks that a stored
// http_title survives a later HTTP upsert without a title and is replaced by
// one with a title (#1386).
func TestUpsertHTTPPortData_KeepsTitleWhenResponseHasNone(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	const ip = "127.10.38.5"
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
	require.NoError(t, err)
	hostID := uuid.New()
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
		 VALUES ($1, $2::inet, $3, 'tcp', NOW(), NOW())`, hostID, ip, HostStatusUp)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, hostID)
	})

	banners := NewBannerRepository(database)
	title := func(t *testing.T) *string {
		var got *string
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT http_title FROM port_banners WHERE host_id = $1 AND port = 80`, hostID).Scan(&got))
		return got
	}
	upsert := func(raw string, title *string) {
		svc := "http"
		require.NoError(t, banners.UpsertHTTPPortData(ctx, &PortBanner{
			HostID: hostID, Port: 80, Protocol: ProtocolTCP,
			Service: &svc, RawBanner: &raw, HTTPTitle: title,
		}))
	}

	first := "RouterOS v7"
	upsert("HTTP 200 http - RouterOS v7", &first)
	require.NotNil(t, title(t))
	assert.Equal(t, first, *title(t))

	upsert("HTTP 200 http", nil)
	require.NotNil(t, title(t), "a response without a title must not erase the stored one")
	assert.Equal(t, first, *title(t))

	second := "RouterOS v8"
	upsert("HTTP 200 http - RouterOS v8", &second)
	require.NotNil(t, title(t))
	assert.Equal(t, second, *title(t))
}
