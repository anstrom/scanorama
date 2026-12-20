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
