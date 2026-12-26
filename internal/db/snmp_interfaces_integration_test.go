//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Interfaces that could not be read must not erase the ones stored earlier.
func TestSNMPRepository_KeepsInterfacesNotRead(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	host := setupDNSZoneFixture(t, database).inNetHost
	repo := NewSNMPRepository(database)

	for _, step := range []struct {
		name         string
		stored, want JSONB
	}{
		{"nothing stored yet", nil, JSONB(`[]`)},
		{"read", JSONB(`[{"name": "eth0"}]`), JSONB(`[{"name": "eth0"}]`)},
		{"not read", nil, JSONB(`[{"name": "eth0"}]`)},
		{"none left", JSONB(`[]`), JSONB(`[]`)},
	} {
		requireHeld(t)(repo.UpsertSNMPData(ctx, "127.77.1.10", &HostSNMPData{HostID: host, Interfaces: step.stored}))
		got, err := repo.GetSNMPData(ctx, host)
		require.NoError(t, err)
		assert.JSONEq(t, string(step.want), string(got.Interfaces), step.name)
	}
}
