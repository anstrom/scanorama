//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBaselinePortCatalog(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	count := func(t *testing.T) int {
		var n int
		require.NoError(t, database.QueryRowContext(ctx, `SELECT COUNT(*) FROM port_definitions`).Scan(&n))
		return n
	}
	service := func(t *testing.T, port int, proto string) string {
		var s string
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT service FROM port_definitions WHERE port = $1 AND protocol = $2`, port, proto).Scan(&s))
		return s
	}

	const minCatalogRows = 1500
	before := count(t)
	assert.GreaterOrEqual(t, before, minCatalogRows)

	t.Run("earlier curated rows win over the expansion", func(t *testing.T) {
		assert.Equal(t, "ssh", service(t, 22, "tcp"))
		assert.Equal(t, "node-exporter", service(t, 9100, "tcp"))
		assert.Equal(t, "http-alt", service(t, 8080, "tcp"))
	})

	t.Run("curated real-world services are present", func(t *testing.T) {
		assert.Equal(t, "home-assistant", service(t, 8123, "tcp"))
		assert.Equal(t, "plex", service(t, 32400, "tcp"))
		assert.Equal(t, "ipp", service(t, 631, "tcp"))
		assert.Equal(t, "esphome-api", service(t, 6053, "tcp"))
		assert.Equal(t, "ws-discovery", service(t, 3702, "udp"))
	})

	t.Run("IANA system ports fill the gaps", func(t *testing.T) {
		assert.Equal(t, "echo", service(t, 7, "tcp"))
		assert.Equal(t, "gopher", service(t, 70, "tcp"))
	})

	t.Run("new categories are listed", func(t *testing.T) {
		cats, err := NewPortRepository(database).ListCategories(ctx)
		require.NoError(t, err)
		for _, c := range []string{"camera", "media", "printing", "smart-home", "other"} {
			assert.Contains(t, cats, c)
		}
	})

	t.Run("IANA rows carry no OS tags", func(t *testing.T) {
		var fams []byte
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT array_to_string(os_families, ',') FROM port_definitions WHERE port = 70 AND protocol = 'tcp'`,
		).Scan(&fams))
		assert.Empty(t, string(fams))
	})
}
