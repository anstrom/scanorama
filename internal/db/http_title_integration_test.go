//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The page title that nmap found survives a grab without a title (#1386). A title
// is part of the read that found it, so a later read of the same kind without one
// ends it.
func TestPortBannerTitle_BelongsToItsRead(t *testing.T) {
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
	shown := func() *string {
		t.Helper()
		stored, err := banners.ListPortBanners(ctx, hostID)
		require.NoError(t, err)
		require.Len(t, stored, 1)
		return stored[0].HTTPTitle
	}
	at := time.Now().Add(-time.Hour)
	banner := func(title *string) *PortBanner {
		at = at.Add(time.Minute)
		b := plainBanner(hostID, 80, "http")
		b.HTTPTitle, b.Read = title, EvidenceRead{ObservedAt: at}
		return b
	}

	requireHeld(t)(banners.UpsertNSEPortData(ctx, ip, banner(strPtr("RouterOS v7"))))
	requireHeld(t)(banners.UpsertPortBanner(ctx, ip, banner(nil)))
	assert.Equal(t, strPtr("RouterOS v7"), shown(), "nmap's title")
	requireHeld(t)(banners.UpsertPortBanner(ctx, ip, banner(strPtr("RouterOS v8"))))
	assert.Equal(t, strPtr("RouterOS v8"), shown(), "the grabber's title goes first")
	requireHeld(t)(banners.UpsertPortBanner(ctx, ip, banner(nil)))
	assert.Equal(t, strPtr("RouterOS v7"), shown(), "the grabber's last answer has none")
}
