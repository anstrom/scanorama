//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKnowledgeScore_IgnoresGuessedServices checks that a port_banners service
// name taken from the port catalog (service_guessed) does not earn the
// "identified service" share of the knowledge score.
func TestKnowledgeScore_IgnoresGuessedServices(t *testing.T) {
	database := connectTestDB(t)
	// Registered first so it runs last: the row cleanups below need the connection.
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	const ip = "127.10.37.5"
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
	require.NoError(t, err)

	hostID := uuid.New()
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status, discovery_method, last_seen, first_seen)
		 VALUES ($1, $2::inet, $3, 'tcp', NOW(), NOW())`, hostID, ip, HostStatusUp)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, hostID)
	})

	banners := NewBannerRepository(database)
	hosts := NewHostRepository(database)
	score := func(t *testing.T, guessed bool) int {
		svc := "home-assistant"
		raw := "\x01unrecognized"
		require.NoError(t, banners.UpsertPortBanner(ctx, &PortBanner{
			HostID: hostID, Port: 8123, Protocol: ProtocolTCP,
			RawBanner: &raw, Service: &svc, ServiceGuessed: guessed,
		}))
		require.NoError(t, hosts.RecalculateKnowledgeScore(ctx, hostID))
		var s int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT knowledge_score FROM hosts WHERE id = $1`, hostID).Scan(&s))
		return s
	}

	current := func(t *testing.T) int {
		require.NoError(t, hosts.RecalculateKnowledgeScore(ctx, hostID))
		var s int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT knowledge_score FROM hosts WHERE id = $1`, hostID).Scan(&s))
		return s
	}

	const serviceShare = 20
	guessedScore := score(t, true)
	identifiedScore := score(t, false) // the upsert overwrites the same row
	assert.Equal(t, guessedScore+serviceShare, identifiedScore,
		"only an identified service earns the service share of the score")

	// A guess later confirmed by the HTTP or SSH grabbers must count as identified.
	for _, write := range []struct {
		name   string
		upsert func(*PortBanner) error
	}{
		{"http", func(b *PortBanner) error { return banners.UpsertHTTPPortData(ctx, b) }},
		{"ssh", func(b *PortBanner) error { return banners.UpsertSSHPortData(ctx, b) }},
	} {
		t.Run("guess then "+write.name, func(t *testing.T) {
			require.Equal(t, guessedScore, score(t, true))
			svc := write.name
			require.NoError(t, write.upsert(&PortBanner{
				HostID: hostID, Port: 8123, Protocol: ProtocolTCP, Service: &svc,
			}))
			assert.Equal(t, identifiedScore, current(t))
		})
	}
}
