//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListExpiringCertificatesWithHosts_UnmaskedIP checks that the host's
// address comes back without the /32 or /128 netmask that casting an inet
// column to text would include (#1365).
func TestListExpiringCertificatesWithHosts_UnmaskedIP(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	cases := []struct{ ip, want string }{
		{"192.0.2.1", "192.0.2.1"},
		{"2001:db8::1", "2001:db8::1"},
	}
	ids := make([]uuid.UUID, 0, len(cases))
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM certificates WHERE host_id = $1`, id)
			_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
		}
	})

	repo := NewBannerRepository(database)
	notAfter := time.Now().UTC().Add(5 * 24 * time.Hour)
	for _, c := range cases {
		id := uuid.New()
		ids = append(ids, id)
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`, id, c.ip)
		require.NoError(t, err)
		require.NoError(t, repo.UpsertCertificate(ctx, &Certificate{
			HostID: id, Port: 443, NotAfter: &notAfter,
		}))
	}

	got, err := repo.ListExpiringCertificatesWithHosts(ctx, 30)
	require.NoError(t, err)

	byHost := map[string]string{}
	for _, e := range got {
		byHost[e.HostID] = e.HostIP
	}
	for i, c := range cases {
		assert.Equal(t, c.want, byHost[ids[i].String()], "host %s", c.ip)
	}
}
