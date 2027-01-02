package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// stubHostIdentities is a services.HostIdentityStore with fixed hosts.
type stubHostIdentities struct {
	hosts []*db.Host
	err   error
}

func (s stubHostIdentities) ListHostIdentities(context.Context, []uuid.UUID) ([]*db.Host, error) {
	return s.hosts, s.err
}

func (s stubHostIdentities) ListHostNames(context.Context, *db.HostFilters) ([]*db.Host, error) {
	return s.hosts, s.err
}

// ptrNamedHost has the stored hostname old.example.test without a recorded
// source, and goes by its PTR record new.example.test (#1991).
func ptrNamedHost(id uuid.UUID) *db.Host {
	hostname := "old.example.test"
	return &db.Host{ID: id, Hostname: &hostname, PTRNames: []string{"new.example.test"}}
}

// assertPTRNamed checks that a JSON row shows ptrNamedHost by its display name
// and keeps the stored hostname.
func assertPTRNamed(t *testing.T, row any) {
	t.Helper()
	host, ok := row.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "new.example.test", host["display_name"])
	assert.Equal(t, "ptr", host["display_name_source"])
	assert.Equal(t, "old.example.test", host["hostname"])
}
