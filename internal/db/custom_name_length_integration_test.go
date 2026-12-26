//go:build integration

package db

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateCustomName_MultiByteAtColumnWidth checks that the column holds as
// many multi-byte characters as the API accepts (#1910).
func TestUpdateCustomName_MultiByteAtColumnWidth(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	id := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '192.0.2.66', 'up')`, id)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
	})
	name := strings.Repeat("界", 255)

	host, err := NewHostRepository(database).UpdateCustomName(ctx, id, &name)

	require.NoError(t, err)
	require.NotNil(t, host.CustomName)
	assert.Equal(t, name, *host.CustomName)
}
