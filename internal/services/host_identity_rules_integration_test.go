//go:build integration

package services

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

// The reports of the local rules fit the rule matcher of the stored identities. A
// match of a catalog product suggests it, and does nothing for one that is chosen.
func TestLocalRulesInStoredIdentities(t *testing.T) {
	s := newStoredInventory(t).withRules(evidencerules.LocalRule{ID: "local-phone", YAML: `
target: apple-iphone-15
rules: [{signal: http_title, operator: exact, pattern: Lab player}]`})
	const ip = "192.0.2.10"
	now := time.Now().Truncate(time.Microsecond)
	id := s.host(ip)
	s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(t.Context(), ip, s.banner(id, now, "", "Lab player")))

	service := NewHostIdentityService(db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db),
		s.IdentityCatalog)
	// The matcher sees only the evidence of the window being resolved.
	catalog, err := s.IdentityCatalog(t.Context())
	require.NoError(t, err)
	matches, err := catalog.Rules.Match(id, &db.HostEvidence{})
	require.NoError(t, err)
	assert.Empty(t, matches)
	hardware := func() identity.Answer {
		found, err := service.Identities(t.Context(), []uuid.UUID{id}, now)
		require.NoError(t, err)
		return found[id].Hardware
	}

	got := hardware()
	assert.Equal(t, identity.AnswerSuggested, got.State)
	assert.Equal(t, identity.SupportNotAssessed, got.Support)
	require.Len(t, got.Suggestions, 1)
	assert.Equal(t, "apple-iphone-15", *got.Suggestions[0].ProductID)
	assert.Equal(t, identity.StrengthPrivate, got.Suggestions[0].Source)
	assert.Equal(t, "private", got.Suggestions[0].Evidence.Source, "the rule is not named")

	_, err = service.Decide(t.Context(), id, hardwareChoice("apple-iphone-15"))
	require.NoError(t, err)
	old := now.Add(-40 * storedDay)
	s.exec(`UPDATE identity_decisions SET decided_at = $1`, old)
	got = hardware()
	assert.Equal(t, identity.AnswerAccepted, got.State)
	assert.Equal(t, identity.AnswerEvidence{
		State: identity.EvidenceStale, ObservedAt: old.UTC(), Source: string(identity.SourceOperator),
	}, *got.Evidence)
	assert.Equal(t, identity.SupportNeedsReview, got.Support)
	assert.Empty(t, got.Suggestions)
}
