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

// The database orders CIDR blocks by address, not as text.
func TestListNetworks_SortOrder(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	id := uuid.NewString()
	namePrefix := "sort-" + id + "-"
	ipPrefix := "2001:db8:" + id[:4] + ":" + id[4:8]
	t.Cleanup(func() {
		_, err := database.ExecContext(ctx, `DELETE FROM networks WHERE name LIKE $1`, namePrefix+"%")
		assert.NoError(t, err)
	})
	for _, n := range []struct {
		name, cidr string
		hosts      int
	}{
		{"a", ipPrefix + ":10::/80", 7},
		{"b", ipPrefix + ":9::/80", 40},
		{"c", ipPrefix + ":f::/80", 7},
	} {
		_, err := database.ExecContext(ctx,
			`INSERT INTO networks (name, cidr, host_count) VALUES ($1, $2, $3)`, namePrefix+n.name, n.cidr, n.hosts)
		require.NoError(t, err)
	}

	repo := NewNetworkRepository(database)
	for _, tt := range []struct{ sortBy, sortOrder, want string }{
		{"", "", "abc"},
		{"name", "desc", "cba"},
		{"cidr", "asc", "bca"},
		{"cidr", "desc", "acb"},
		{"host_count", "asc", "acb"},
		{"host_count", "desc", "bac"},
	} {
		t.Run(tt.sortBy+" "+tt.sortOrder, func(t *testing.T) {
			networks, err := repo.ListNetworks(ctx, NetworkFilters{SortBy: tt.sortBy, SortOrder: tt.sortOrder})
			require.NoError(t, err)
			var got strings.Builder
			for _, n := range networks {
				if suffix, ok := strings.CutPrefix(n.Name, namePrefix); ok {
					got.WriteString(suffix)
				}
			}
			assert.Equal(t, tt.want, got.String())
		})
	}
}
