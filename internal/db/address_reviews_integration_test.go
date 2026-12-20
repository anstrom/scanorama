//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListAddressReviews(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDeviceRepository(database)
	page := func(offset int, total int64, want ...AddressReview) {
		t.Helper()
		got, count, err := repo.ListAddressReviews(ctx, offset, 1)
		require.NoError(t, err)
		assert.Equal(t, total, count)
		assert.Equal(t, append([]AddressReview{}, want...), got)
	}
	page(0, 0)
	d := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	add := func(ip string, device *uuid.UUID) uuid.UUID {
		t.Helper()
		return inventoryExec(t, database, "INSERT INTO hosts(ip_address, device_id) VALUES ($1,$2) RETURNING id",
			ip, device)
	}
	v6 := add("2001:db8::1/64", nil)
	full := add("192.0.2.10", &d)
	masked := add("192.0.2.10/24", nil)
	narrow := add("192.0.2.10/28", &d)
	single := add("192.0.2.2/25", nil)
	add("192.0.2.1", nil)
	before := deviceReviewSnapshot(ctx, t, database)
	checkReviewDestinations(t, database, d, narrow, full)
	page(0, 3, AddressReview{"192.0.2.2", []AddressReviewRecord{{single, "192.0.2.2/25", nil}}})
	page(1, 3, AddressReview{"192.0.2.10", []AddressReviewRecord{
		{masked, "192.0.2.10/24", nil}, {narrow, "192.0.2.10/28", &d}, {full, "192.0.2.10/32", &d},
	}})
	last := AddressReview{"2001:db8::1", []AddressReviewRecord{{v6, "2001:db8::1/64", nil}}}
	page(2, 3, last)
	page(3, 3)
	assert.Equal(t, before, deviceReviewSnapshot(ctx, t, database))
	_, err := database.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id IN ($1,$2,$3)",
		masked, narrow, single)
	require.NoError(t, err)
	page(0, 1, last)
	page(1, 1)
}

func checkReviewDestinations(t *testing.T, database *DB, device, masked, full uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	detail, err := NewDeviceRepository(database).GetDeviceDetail(ctx, device)
	require.NoError(t, err)
	require.Len(t, detail.Hosts, 2)
	const prefix = "192.0.2.10/28"
	for i := range detail.Hosts {
		h := &detail.Hosts[i]
		if h.ID == masked {
			assert.Equal(t, prefix, h.StoredIP)
			assert.Empty(t, h.IPAddress.String())
		} else {
			assert.Equal(t, full, h.ID)
			assert.Empty(t, h.StoredIP)
			assert.Equal(t, "192.0.2.10", h.IPAddress.String())
		}
	}
	hosts := NewHostRepository(database)
	host, err := hosts.GetHost(ctx, masked)
	require.NoError(t, err)
	assert.Equal(t, prefix, host.StoredIP)
	assert.Empty(t, host.IPAddress.String())
	rows, _, err := hosts.ListHosts(ctx, &HostFilters{}, 0, 10)
	require.NoError(t, err)
	stored := make(map[uuid.UUID]string)
	for _, row := range rows {
		stored[row.ID] = row.StoredIP
		if row.StoredIP != "" {
			assert.Empty(t, row.IPAddress.String())
		}
	}
	assert.Equal(t, prefix, stored[masked])
	assert.Equal(t, "", stored[full])
	assert.Contains(t, stored, full)
}
