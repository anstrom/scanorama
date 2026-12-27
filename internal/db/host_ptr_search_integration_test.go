//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The hosts list can show a PTR record's name while another hostname is
// stored, so the search must find the host by it.
func TestListHosts_SearchFindsPTRNames(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	id := insertActivityTestHost(ctx, t, database, "127.10.43.1")
	other := insertActivityTestHost(ctx, t, database, "127.10.43.2")
	_, err := database.ExecContext(ctx, `UPDATE hosts SET hostname = 'zulu.ptrsearch.example.com' WHERE id = $1`, id)
	require.NoError(t, err)
	for _, record := range []struct {
		host       uuid.UUID
		kind, name string
	}{
		{id, "PTR", "alpha.ptrsearch.example.com"},
		{id, "PTR", "alpha-2.ptrsearch.example.com"},
		{other, "MX", "alpha.ptrsearch.example.com"},
	} {
		_, err := database.ExecContext(ctx,
			`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, $2, $3)`,
			record.host, record.kind, record.name)
		require.NoError(t, err)
	}

	for search, want := range map[string][]uuid.UUID{
		"ALPHA.ptrsearch": {id},
		"alpha":           {id},
		"zulu.ptrsearch":  {id},
		"bravo.ptrsearch": {},
		"/32":             {}, // the netmask is not part of the address
	} {
		listed, total, err := repo.ListHosts(ctx, &HostFilters{Search: search, Network: "127.10.43.0/24"}, 0, 10)
		require.NoError(t, err)
		got := make([]uuid.UUID, 0, len(listed))
		for _, h := range listed {
			got = append(got, h.ID)
		}
		assert.Equal(t, want, got, search)
		assert.EqualValues(t, len(want), total, search)
	}
}

// The display trims PTR names with strings.TrimSpace and skips blank ones. The
// search must see the same name, or it finds hosts by whitespace nobody sees.
func TestListHosts_SearchIgnoresPTRPadding(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	blank := insertActivityTestHost(ctx, t, database, "127.10.44.1")
	padded := insertActivityTestHost(ctx, t, database, "127.10.44.2")
	for _, r := range unicodeSpaces() {
		for host, name := range map[uuid.UUID]string{
			blank:  string([]rune{r, r, r}),
			padded: string(r) + "pad.example.com" + string(r),
		} {
			_, err := database.ExecContext(ctx,
				`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', $2)`, host, name)
			require.NoError(t, err)
		}
	}
	matching := func(search string) []uuid.UUID {
		t.Helper()
		ids, err := repo.ListHostIDs(ctx, &HostFilters{Search: search, Network: "127.10.44.0/24"}, 10)
		require.NoError(t, err)
		return ids
	}

	for _, r := range unicodeSpaces() {
		assert.Empty(t, matching(string(r)), "%U", r)
	}
	assert.Equal(t, []uuid.UUID{padded}, matching("pad.example.com"))
}
