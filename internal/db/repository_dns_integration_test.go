//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Records found for an address are not stored for a host that no longer has it.
func TestUpsertDNSRecords_AddressChanged(t *testing.T) {
	database := connectTestDB(t)
	repo := NewDNSRepository(database)
	ctx := context.Background()
	record := func(name string) []DNSRecord { return []DNSRecord{{RecordType: "PTR", Value: name}} }
	const before, after = "old.example.com", "new.example.com"

	for name, tc := range map[string]struct {
		change  string
		records []DNSRecord
		written bool
		want    []string
	}{
		"same address":             {`status = 'down'`, record(after), true, []string{after}},
		"same address, no records": {`status = 'down'`, nil, true, []string{}},
		"moved":                    {`ip_address = ip_address + 1`, record(after), false, []string{before}},
		"moved, no records":        {`ip_address = ip_address + 1`, nil, false, []string{before}},
		"gave up its address":      {`ip_vacated = TRUE`, record(after), false, []string{before}},
	} {
		t.Run(name, func(t *testing.T) {
			id, ip := addNamedHost(t, database, nameAndSource{})
			t.Cleanup(func() { _, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, id) })
			written, err := repo.UpsertDNSRecords(ctx, id, ip, record(before))
			require.NoError(t, err)
			require.True(t, written)
			_, err = database.ExecContext(ctx, `UPDATE hosts SET `+tc.change+` WHERE id = $1`, id)
			require.NoError(t, err)

			written, err = repo.UpsertDNSRecords(ctx, id, ip, tc.records)
			require.NoError(t, err)
			assert.Equal(t, tc.written, written)
			stored, err := repo.ListDNSRecords(ctx, id)
			require.NoError(t, err)
			got := make([]string, 0, len(stored))
			for i := range stored {
				got = append(got, stored[i].Value)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}
