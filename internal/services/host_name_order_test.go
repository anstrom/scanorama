package services

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// nameOrderRepo serves the hosts of the tests below, by address.
func nameOrderRepo(t *testing.T, seen *db.HostFilters) *mockHostRepo {
	t.Helper()
	text := func(s string) *string { return &s }
	hosts := []*db.Host{
		// Shown as alpha, stored as zulu: the stored hostname must not count.
		{IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.1")}, Hostname: text("zulu"),
			PTRNames: []string{"alpha.example.test"}},
		{IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.2")}, Hostname: text("Beta")},
		{IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.3")}, Hostname: text("aardvark"), CustomName: text("delta")},
		{IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.4")}, Hostname: text("charlie")},
		{IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.10")}},
		// A generated name is not shown, so it does not count either.
		{IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.9")}, Hostname: text("dhcp-9.example.test")},
	}
	byID := map[uuid.UUID]*db.Host{}
	for _, h := range hosts {
		h.ID = uuid.New()
		byID[h.ID] = h
	}
	return &mockHostRepo{
		listHostNamesFn: func(_ context.Context, filters *db.HostFilters) ([]*db.Host, error) {
			*seen = *filters
			return hosts, nil
		},
		listHostsByIDFn: func(_ context.Context, ids []uuid.UUID) ([]*db.Host, error) {
			page := make([]*db.Host, 0, len(ids))
			for _, id := range ids {
				page = append(page, byID[id])
			}
			return page, nil
		},
	}
}

func TestHostService_ListHosts_SortByDisplayName(t *testing.T) {
	for order, want := range map[string][]string{
		"asc":  {"192.0.2.1", "192.0.2.2", "192.0.2.4", "192.0.2.3", "192.0.2.9", "192.0.2.10"},
		"desc": {"192.0.2.3", "192.0.2.4", "192.0.2.2", "192.0.2.1", "192.0.2.10", "192.0.2.9"},
		"":     {"192.0.2.3", "192.0.2.4", "192.0.2.2", "192.0.2.1", "192.0.2.10", "192.0.2.9"},
	} {
		t.Run("order "+order, func(t *testing.T) {
			var seen db.HostFilters
			svc := NewHostService(nameOrderRepo(t, &seen), discardLogger())
			filters := &db.HostFilters{SortBy: "display_name", SortOrder: order, Status: "up"}

			var got []string
			for offset := 0; offset < len(want); offset += 4 {
				page, total, err := svc.ListHosts(context.Background(), filters, offset, 4)
				require.NoError(t, err)
				assert.EqualValues(t, len(want), total)
				for _, h := range page {
					got = append(got, h.IPAddress.String())
				}
			}
			assert.Equal(t, want, got, "the order holds across pages")
			assert.Equal(t, "up", seen.Status, "the filters apply before sorting")
		})
	}
}

func TestHostService_ListHosts_SortByDisplayName_PastTheEnd(t *testing.T) {
	var seen db.HostFilters
	svc := NewHostService(nameOrderRepo(t, &seen), discardLogger())
	page, total, err := svc.ListHosts(context.Background(), &db.HostFilters{SortBy: "display_name"}, 50, 25)
	require.NoError(t, err)
	assert.EqualValues(t, 6, total)
	assert.NotNil(t, page)
	assert.Empty(t, page)
}

// The offset of an absurd page number overflows to a negative one.
func TestHostService_ListHosts_SortByDisplayName_NegativeOffset(t *testing.T) {
	var seen db.HostFilters
	svc := NewHostService(nameOrderRepo(t, &seen), discardLogger())
	page, total, err := svc.ListHosts(context.Background(), &db.HostFilters{SortBy: "display_name"}, -100, 2)
	require.NoError(t, err)
	assert.EqualValues(t, 6, total)
	assert.Len(t, page, 2)
}

// Hosts with the same name are ordered by address, then by ID. The repository
// lists them in no particular order, so without that they would repeat or
// vanish from page to page.
func TestHostService_ListHosts_SortByDisplayName_EqualNames(t *testing.T) {
	printer := "Printer"
	host := func(id, ip string) *db.Host {
		return &db.Host{ID: uuid.MustParse(id), IPAddress: db.IPAddr{IP: net.ParseIP(ip)}, CustomName: &printer}
	}
	a := host("30000000-0000-4000-8000-000000000000", "192.0.2.9")
	b := host("10000000-0000-4000-8000-000000000000", "192.0.2.10")
	// Two hosts can have one address when one of them has left it.
	c := host("20000000-0000-4000-8000-000000000000", "192.0.2.10")
	for order, want := range map[string][]*db.Host{"asc": {a, b, c}, "desc": {b, c, a}} {
		t.Run(order, func(t *testing.T) {
			hosts := []*db.Host{c, a, b}
			repo := &mockHostRepo{
				listHostNamesFn: func(context.Context, *db.HostFilters) ([]*db.Host, error) {
					slices.Reverse(hosts)
					return slices.Clone(hosts), nil
				},
				listHostsByIDFn: func(_ context.Context, ids []uuid.UUID) ([]*db.Host, error) {
					page := make([]*db.Host, 0, len(ids))
					for _, h := range hosts {
						if slices.Contains(ids, h.ID) {
							page = append(page, h)
						}
					}
					return page, nil
				},
			}
			svc := NewHostService(repo, discardLogger())
			got := make([]*db.Host, 0, len(want))
			for offset := range want {
				page, _, err := svc.ListHosts(context.Background(),
					&db.HostFilters{SortBy: "display_name", SortOrder: order}, offset, 1)
				require.NoError(t, err)
				got = append(got, page...)
			}
			assert.Equal(t, want, got)
		})
	}
}

func TestHostService_ListHosts_SortByDisplayName_Errors(t *testing.T) {
	failed := errors.New("connection lost")
	var seen db.HostFilters
	list := func(repo *mockHostRepo) error {
		_, _, err := NewHostService(repo, discardLogger()).
			ListHosts(context.Background(), &db.HostFilters{SortBy: "display_name"}, 0, 25)
		return err
	}

	names := nameOrderRepo(t, &seen)
	names.listHostNamesFn = func(context.Context, *db.HostFilters) ([]*db.Host, error) { return nil, failed }
	assert.ErrorIs(t, list(names), failed)

	page := nameOrderRepo(t, &seen)
	page.listHostsByIDFn = func(context.Context, []uuid.UUID) ([]*db.Host, error) { return nil, failed }
	assert.ErrorIs(t, list(page), failed)
}
