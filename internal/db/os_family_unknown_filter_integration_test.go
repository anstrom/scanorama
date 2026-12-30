//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListHosts_OSFamilyUnknown covers os=Unknown and the advanced filter
// "os_family is Unknown" against hosts whose os_family is NULL, empty or set.
func TestListHosts_OSFamilyUnknown(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()

	ips := map[string]any{"198.18.53.1": nil, "198.18.53.2": "", "198.18.53.3": "Linux"}
	for ip, fam := range ips {
		_, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (ip_address, os_family, device_type,device_type_source)
            VALUES ($1, $2,'server','manual')`, ip, fam)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		for ip := range ips {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
		}
	})

	_, err := database.ExecContext(ctx, `INSERT INTO identity_observations
		(host_id, observed_at, address, period, source, evidence)
		SELECT id, now(), ip_address, address_period(ip_address), 'inventory-import',
			jsonb_build_array(jsonb_build_object('signal','os','family',os_family))
		FROM hosts WHERE ip_address = '198.18.53.3'`)
	require.NoError(t, err)

	listed := func(f *HostFilters) []string {
		f.Search = "198.18.53."
		hosts, _, err := repo.ListHosts(ctx, f, 0, 10)
		require.NoError(t, err)
		out := make([]string, 0, len(hosts))
		for _, h := range hosts {
			out = append(out, h.IPAddress.String())
		}
		return out
	}

	assert.ElementsMatch(t, []string{"198.18.53.1", "198.18.53.2"}, listed(&HostFilters{OSFamily: "Unknown"}))
	assert.ElementsMatch(t, []string{"198.18.53.3"}, listed(&HostFilters{OSFamily: "Linux"}))
	assert.ElementsMatch(t, []string{"198.18.53.3"}, listed(&HostFilters{OSFamily: "linux"}),
		"a bookmarked lower-case value matches the normalized family")
	assert.ElementsMatch(t, []string{"198.18.53.3"}, listed(&HostFilters{
		Expr: &FilterExpr{Field: "os_family", Cmp: "is", Value: "LINUX"},
	}))
	assert.ElementsMatch(t, []string{"198.18.53.1", "198.18.53.2"}, listed(&HostFilters{
		Expr: &FilterExpr{Field: "os_family", Cmp: "is", Value: "Unknown"},
	}))
	assert.ElementsMatch(t, []string{"198.18.53.3"}, listed(&HostFilters{
		Expr: &FilterExpr{Field: "os_family", Cmp: "is_not", Value: "Unknown"},
	}))
	assert.ElementsMatch(t, []string{"198.18.53.1", "198.18.53.2"}, listed(&HostFilters{
		Expr: &FilterExpr{Field: "os_family", Cmp: "is_not", Value: "Linux"},
	}))
}
