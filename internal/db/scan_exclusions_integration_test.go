//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplicableExclusions_RegisteredNetworkEdges(t *testing.T) {
	database := connectTestDB(t)
	networks := []string{
		"192.0.2.0/24", "198.51.100.0/23", "203.0.113.100/31", "203.0.113.102/32", "2001:db8::/120",
	}
	ids := make([]string, 0, len(networks))
	t.Cleanup(func() {
		_, err := database.ExecContext(context.Background(),
			`DELETE FROM networks WHERE id = ANY($1::uuid[])`, pq.Array(ids))
		assert.NoError(t, err)
	})
	for _, network := range networks {
		id := uuid.NewString()
		_, err := database.ExecContext(t.Context(),
			`INSERT INTO networks (id, name, cidr) VALUES ($1::uuid, $1::text, $2::cidr)`, id, network)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	repo := NewNetworkRepository(database)
	tests := []struct {
		name    string
		targets []string
		want    []string
	}{
		{"registered /24", []string{"192.0.2.0/24"}, []string{"192.0.2.0/32", "192.0.2.255/32"}},
		{"registered /23", []string{"198.51.100.0/23"}, []string{"198.51.100.0/32", "198.51.101.255/32"}},
		{"unregistered /24 inside /23", []string{"198.51.101.0/24"}, []string{"198.51.101.255/32"}},
		{"part of registered /24", []string{"192.0.2.128/25"}, []string{"192.0.2.255/32"}},
		{"supernet", []string{"192.0.2.0/23"}, []string{"192.0.2.0/32", "192.0.2.255/32"}},
		{"octet range", []string{"198.51.100-101.0-255"}, []string{"198.51.100.0/32", "198.51.101.255/32"}},
		{"single address", []string{"192.0.2.255"}, nil},
		{"single address alongside range", []string{"192.0.2.0/24", "192.0.2.255"}, []string{"192.0.2.0/32"}},
		{"host prefix alongside range", []string{"192.0.2.0/24", "192.0.2.255/32"}, []string{"192.0.2.0/32"}},
		{"short prefixes", []string{"203.0.113.96/28", "203.0.113.100/31", "203.0.113.102/32"}, nil},
		{"IPv6", []string{"2001:db8::/120"}, nil},
		{"hostname", []string{"host.invalid"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ApplicableExclusions(t.Context(), tt.targets)
			require.NoError(t, err)
			assert.ElementsMatch(t, tt.want, list.Strings())
		})
	}
	var stored int
	require.NoError(t, database.GetContext(t.Context(), &stored,
		`SELECT count(*) FROM network_exclusions WHERE network_id = ANY($1::uuid[])`, pq.Array(ids)))
	assert.Zero(t, stored)
}
