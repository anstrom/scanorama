//go:build integration

package db

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// addProductTestHost inserts a host at a documentation address and removes it
// when the test ends.
func addProductTestHost(t *testing.T, database *DB, ip string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
	require.NoError(t, err)
	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`INSERT INTO hosts (ip_address, status) VALUES ($1::inet, 'up') RETURNING id`, ip).Scan(&id))
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
	})
	return id
}

func TestHostProductConfirmationRoundTrip(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	const ip = "198.51.100.171"
	id := addProductTestHost(t, database, ip)

	got, err := repo.GetHostProductConfirmation(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, got)

	saved, err := repo.SetHostProductConfirmation(ctx, id,
		HostProductConfirmation{Status: ProductConfirmed, ProductID: "wiim-pro"})
	require.NoError(t, err)
	got, err = repo.GetHostProductConfirmation(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "wiim-pro", got.ProductID)
	assert.True(t, saved.ConfirmedAt.Equal(got.ConfirmedAt))

	// GetByIP must still read a host with a product confirmation.
	var address IPAddr
	require.NoError(t, address.Scan(ip))
	byIP, err := repo.GetByIP(ctx, address)
	require.NoError(t, err)
	require.NotNil(t, byIP.ProductConfirmationID)
	assert.Equal(t, saved.ProductID, *byIP.ProductConfirmationID)

	require.NoError(t, repo.ClearHostProductConfirmation(ctx, id))
	got, err = repo.GetHostProductConfirmation(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, got)

	_, err = repo.GetHostProductConfirmation(ctx, uuid.New())
	assert.True(t, errors.IsNotFound(err))
}

func TestHostProductModelRoundTrip(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	const ip = "198.51.100.178"
	id := addProductTestHost(t, database, ip)
	other := addProductTestHost(t, database, "198.51.100.179")
	answer := HostProductConfirmation{Status: ProductConfirmed, ProductID: "devialet", Reason: "seen it"}
	otherAnswer, err := repo.SetHostProductConfirmation(ctx, other, answer)
	require.NoError(t, err)

	for _, model := range []string{"Phantom 108 dB", strings.Repeat("ø", 120), "", "Other Model"} {
		answer.Model = model
		saved, err := repo.SetHostProductConfirmation(ctx, id, answer)
		require.NoError(t, err)
		got, err := repo.GetHostProductConfirmation(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, saved, got)
		assert.Equal(t, model, got.Model)
		assert.Equal(t, answer.Reason, got.Reason)
	}
	got, err := repo.GetHostProductConfirmation(ctx, other)
	require.NoError(t, err)
	assert.Equal(t, otherAnswer, got)

	var address IPAddr
	require.NoError(t, address.Scan(ip))
	host, err := repo.GetByIP(ctx, address)
	require.NoError(t, err)
	require.NotNil(t, host.ProductConfirmationModel)
	assert.Equal(t, answer.Model, *host.ProductConfirmationModel)

	require.NoError(t, repo.ClearHostProductConfirmation(ctx, id))
	host, err = repo.GetByIP(ctx, address)
	require.NoError(t, err)
	assert.Nil(t, host.ProductConfirmationModel)
}

func TestHostProductConfirmationConstraints(t *testing.T) {
	database := connectTestDB(t)
	id := addProductTestHost(t, database, "198.51.100.172")
	for name, assignment := range map[string]string{
		"unknown status":          `product_confirmation_status = 'maybe'`,
		"confirmed without ID":    `product_confirmation_status = 'confirmed'`,
		"confirmed with empty ID": `product_confirmation_status = 'confirmed', product_confirmation_id = ''`,
		"none with ID":            `product_confirmation_status = 'none', product_confirmation_id = 'wiim-pro'`,
		"ID without status":       `product_confirmation_id = 'wiim-pro'`,
		"model without status":    `product_confirmation_model = 'Phantom'`,
		"none with model":         `product_confirmation_status = 'none', product_confirmation_model = 'Phantom'`,
		"unknown with model":      `product_confirmation_status = 'unknown', product_confirmation_model = 'Phantom'`,
		"empty model": `product_confirmation_status = 'confirmed', product_confirmation_id = 'devialet', ` +
			`product_confirmation_model = ''`,
		"long model": `product_confirmation_status = 'confirmed', product_confirmation_id = 'devialet', ` +
			`product_confirmation_model = repeat('ø', 121)`,
		"model with control": `product_confirmation_status = 'confirmed', product_confirmation_id = 'devialet', ` +
			`product_confirmation_model = 'Phantom' || chr(133)`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := database.ExecContext(context.Background(),
				`UPDATE hosts SET `+assignment+` WHERE id = $1`, id)
			assert.ErrorContains(t, err, "hosts_product_confirmation")
		})
	}
}

func TestMergeHostsKeepsProductConfirmation(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	target := addProductTestHost(t, database, "198.51.100.173")
	source := addProductTestHost(t, database, "198.51.100.174")
	_, err := repo.SetHostProductConfirmation(ctx, source, HostProductConfirmation{
		Status: ProductConfirmed, ProductID: "devialet", Model: "Phantom 108 dB", Reason: "seen it",
	})
	require.NoError(t, err)

	_, err = repo.MergeHosts(ctx, target, source)
	require.NoError(t, err)

	got, err := repo.GetHostProductConfirmation(ctx, target)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "devialet", got.ProductID)
	assert.Equal(t, "Phantom 108 dB", got.Model)
	assert.Equal(t, "seen it", got.Reason)
}

// The target's answer wins as a whole: nothing of the source's is mixed in.
func TestMergeHostsPrefersTargetProductConfirmation(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	target := addProductTestHost(t, database, "198.51.100.175")
	source := addProductTestHost(t, database, "198.51.100.176")
	_, err := repo.SetHostProductConfirmation(ctx, target,
		HostProductConfirmation{Status: ProductConfirmed, ProductID: "wiim-pro"})
	require.NoError(t, err)
	_, err = repo.SetHostProductConfirmation(ctx, source, HostProductConfirmation{
		Status: ProductConfirmed, ProductID: "devialet", Model: "Phantom 108 dB", Reason: "seen it",
	})
	require.NoError(t, err)

	_, err = repo.MergeHosts(ctx, target, source)
	require.NoError(t, err)

	got, err := repo.GetHostProductConfirmation(ctx, target)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, ProductConfirmed, got.Status)
	assert.Equal(t, "wiim-pro", got.ProductID)
	assert.Empty(t, got.Model)
	assert.Empty(t, got.Reason)
}

func TestHostProductConfirmationSurvivesRescan(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	const ip = "198.51.100.177"
	id := addProductTestHost(t, database, ip)
	saved, err := repo.SetHostProductConfirmation(ctx, id, HostProductConfirmation{
		Status: ProductConfirmed, ProductID: "devialet", Model: "Phantom 108 dB", Reason: "seen it",
	})
	require.NoError(t, err)

	var address IPAddr
	require.NoError(t, address.Scan(ip))
	_, err = repo.UpsertForScan(ctx, address, "up", "player.example", "", time.Time{})
	require.NoError(t, err)
	require.NoError(t, repo.CreateOrUpdate(ctx, &Host{ID: uuid.New(), IPAddress: address, Status: "up"}))

	got, err := repo.GetHostProductConfirmation(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "devialet", got.ProductID)
	assert.Equal(t, "Phantom 108 dB", got.Model)
	assert.Equal(t, "seen it", got.Reason)
	assert.True(t, saved.ConfirmedAt.Equal(got.ConfirmedAt))
}
