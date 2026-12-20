//go:build integration

package db

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestLocalDiscoveryResponse(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	repo := NewDiscoveryRepository(f.database)
	// The earlier and later conflicting reports share a candidate but have
	// different response evidence. Neither may inherit the other's source.
	var host, candidate uuid.UUID
	cases := []struct{ mac, response, outcome string }{
		{discoveryInventoryMAC, DiscoveryResponseARP, inventoryCreated},
		{discoveryInventoryMAC, "", inventoryUpdated},
		{discoveryInventoryOther, "", inventoryHeld},
		{discoveryInventoryOther, DiscoveryResponseARP, inventoryHeld},
	}
	reports := make([]DiscoveredHost, 0, len(cases))
	for _, tc := range cases {
		h := f.localResult(t, tc.mac)
		h.DiscoveryResponse = tc.response
		got := f.recordLocal(t, h)
		require.Equal(t, tc.outcome, got.Outcome)
		if host == uuid.Nil {
			host = got.HostID
		}
		require.Equal(t, host, got.HostID)
		if got.Outcome == inventoryHeld {
			if candidate == uuid.Nil {
				candidate = got.CandidateID
			}
			require.Equal(t, candidate, got.CandidateID)
		}
		reports = append(reports, h)
		f.finishRun(t, h.RunID)
		got.Replay = true
		assert.Equal(t, got, f.recordLocal(t, h))
		if h.DiscoveryResponse == "" {
			h.DiscoveryResponse = DiscoveryResponseARP
		} else {
			h.DiscoveryResponse = ""
		}
		_, err := repo.RecordLocalDiscovery(f.ctx, h)
		require.True(t, apierrors.IsConflict(err), "changed response on retry: %v", err)
	}
	assertCandidateRows(t, f.database, 1, 2)
	assert.EqualValues(t, 2, f.sightings(t, host).Total)
	const accepted = `SELECT discovery_method='ping' AND discovery_response IS NOT DISTINCT FROM NULLIF($2::text,'')
		FROM host_observations WHERE run_id=$1`
	const held = `SELECT discovery_method='ping' AND discovery_response IS NOT DISTINCT FROM NULLIF($2::text,'')
		FROM host_address_candidate_observations WHERE run_id=$1`
	check := func(q string, h DiscoveredHost) {
		t.Helper()
		var matches bool
		require.NoError(t, f.database.GetContext(f.ctx, &matches, q, h.RunID, h.DiscoveryResponse))
		assert.True(t, matches, "wrong response for %s", h.RunID)
	}
	check(accepted, reports[0])
	check(accepted, reports[1])
	check(held, reports[2])
	check(held, reports[3])
	rows, _, err := f.repo.GetHostAddressCandidates(f.ctx, host, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.True(t, rows[0].MergeAvailable)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, host, candidate,
		HostAddressDecision{Action: decisionMerge, EvidenceVersion: rows[0].EvidenceVersion},
		DecisionActor{Kind: "config_key"}))
	for _, h := range reports {
		check(accepted, h)
		assert.True(t, f.recordLocal(t, h).Replay)
	}
	assert.EqualValues(t, 4, f.sightings(t, host).Total)
}

func TestLocalDiscoveryResponseWithoutJob(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	for _, mac := range []string{discoveryInventoryMAC, discoveryInventoryOther} {
		h := DiscoveredHost{IPAddress: discoveryInventoryIP, Status: HostStatusUp, RunID: uuid.New(),
			Method: DiscoveryMethodARP, MACAddress: mac, ObservedAt: f.now(t), DiscoveryResponse: DiscoveryResponseARP}
		got := f.recordLocal(t, h)
		assert.False(t, got.Replay)
		assert.True(t, f.recordLocal(t, h).Replay)
		h.DiscoveryResponse = ""
		_, err := NewDiscoveryRepository(f.database).RecordLocalDiscovery(f.ctx, h)
		require.True(t, apierrors.IsConflict(err), "unsaved run: %v", err)
	}
	var count int
	require.NoError(t, f.database.GetContext(f.ctx, &count, `SELECT count(*) FROM (
		SELECT discovery_response,observed_network FROM host_observations
		UNION ALL SELECT discovery_response,observed_network FROM host_address_candidate_observations
	) reports WHERE discovery_response='arp-response' AND observed_network IS NULL`))
	assert.Equal(t, 2, count)
}

func TestLocalDiscoveryResponseValidation(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	h := f.localResult(t, discoveryInventoryMAC)
	h.DiscoveryResponse = DiscoveryMethodARP
	repo := NewDiscoveryRepository(f.database)
	_, err := repo.RecordLocalDiscovery(f.ctx, h)
	require.ErrorContains(t, err, "invalid local discovery response")
	h.DiscoveryResponse = DiscoveryResponseARP
	h.IPAddress = "2001:db8::1"
	_, err = repo.RecordLocalDiscovery(f.ctx, h)
	require.ErrorContains(t, err, "invalid local discovery response")
	assert.Empty(t, f.hosts(t))
	assert.Empty(t, f.receipts(t, h.RunID))
}

// The previous writer stored a receipt without the response field.
func TestLocalDiscoveryLegacyReceipt(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	h := f.localResult(t, discoveryInventoryMAC)
	original := f.recordLocal(t, h)
	legacy := sha256.Sum256([]byte(fmt.Sprintf("local:v1 %s %s %s %q %q %q %d", h.RunID, h.IPAddress,
		h.ObservedAt.UTC().Format(time.RFC3339Nano), h.MACAddress, h.Method, h.Vendor, h.ResponseTimeMS)))
	f.exec(t, "UPDATE discovery_inventory_receipts SET report_digest=$1 WHERE run_id=$2", legacy[:], h.RunID)
	original.Replay = true
	assert.Equal(t, original, f.recordLocal(t, h))
	h.DiscoveryResponse = DiscoveryResponseARP
	_, err := NewDiscoveryRepository(f.database).RecordLocalDiscovery(f.ctx, h)
	require.True(t, apierrors.IsConflict(err))
	var unknown bool
	require.NoError(t, f.database.GetContext(f.ctx, &unknown,
		"SELECT discovery_response IS NULL FROM host_observations WHERE run_id=$1", h.RunID))
	assert.True(t, unknown)
}
