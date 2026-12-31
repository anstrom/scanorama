//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKnowledgeScore_IgnoresGuessedServices checks that a port_banners service
// name taken from the port catalog (service_guessed) does not earn the
// "identified service" share of the knowledge score.
func TestKnowledgeScore_IgnoresGuessedServices(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	database, ctx := f.db, f.ctx
	const ip = "192.0.2.115"
	hostID := f.host(ip)
	f.listener(hostID, 8123, "open", time.Now())
	banners := NewBannerRepository(database)
	hosts := NewHostRepository(database)
	score := func(t *testing.T, guessed bool) int {
		svc := "home-assistant"
		raw := "\x01unrecognized"
		requireHeld(t)(banners.UpsertPortBanner(ctx, ip, &PortBanner{
			HostID: hostID, Port: 8123, Protocol: ProtocolTCP,
			RawBanner: &raw, Service: &svc, ServiceGuessed: guessed, Read: f.read(time.Now()),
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

	const serviceShare = 25
	guessedScore := score(t, true)
	identifiedScore := score(t, false) // the upsert overwrites the same row
	assert.Equal(t, guessedScore+serviceShare, identifiedScore,
		"only an identified service earns the service share of the score")

	// A guess later confirmed by the HTTP or SSH grabbers must count as identified.
	for _, write := range []struct {
		name   string
		upsert func(*PortBanner) (bool, error)
	}{
		{"http", func(b *PortBanner) (bool, error) { return banners.UpsertPortBanner(ctx, ip, b) }},
		{"ssh", func(b *PortBanner) (bool, error) { return banners.UpsertSSHPortData(ctx, ip, b) }},
	} {
		t.Run("guess then "+write.name, func(t *testing.T) {
			require.Equal(t, guessedScore, score(t, true))
			svc := write.name
			requireHeld(t)(write.upsert(&PortBanner{
				HostID: hostID, Port: 8123, Protocol: ProtocolTCP, Service: &svc,
				RawBanner: new("recognized"), Read: f.read(time.Now()),
			}))
			assert.Equal(t, identifiedScore, current(t))
		})
	}
}
