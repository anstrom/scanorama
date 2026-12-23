//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomProfileOSFamilyIsStored(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewProfileRepository(database)

	created, err := repo.CreateProfile(ctx, CreateProfileInput{
		Name: "os-family-" + uuid.NewString(), ScanType: "connect", Ports: "22", OSFamily: []string{"Linux"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.DeleteProfile(context.Background(), created.ID) })
	stored := func() []string {
		p, err := repo.GetProfile(ctx, created.ID)
		require.NoError(t, err)
		return append([]string{}, p.OSFamily...)
	}
	assert.Equal(t, []string{"Linux"}, stored())

	name := created.Name
	_, err = repo.UpdateProfile(ctx, created.ID, UpdateProfileInput{Name: &name})
	require.NoError(t, err)
	assert.Equal(t, []string{"Linux"}, stored(), "an update without families keeps them")

	_, err = repo.UpdateProfile(ctx, created.ID, UpdateProfileInput{OSFamily: []string{}})
	require.NoError(t, err)
	assert.Empty(t, stored())
}
