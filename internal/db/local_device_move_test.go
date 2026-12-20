package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalSweepEligibility(t *testing.T) {
	network := uuid.New()
	const cidr = "192.0.2.0/24"
	run := localDiscoveryRun{source: reportSource{networkID: &network, cidr: cidr},
		start: time.Now().UTC().Truncate(time.Second)}
	h := DiscoveredHost{IPAddress: "192.0.2.4", MACAddress: "00:11:22:33:44:55", Status: HostStatusUp,
		Method: "ping", DiscoveryResponse: DiscoveryResponseARP, RunID: uuid.New(), ObservedAt: run.start}
	repo := NewDiscoveryRepository(nil)
	assert.False(t, run.canMatch(h))
	batch := repo.WithLocalSweep(cidr, nil, []DiscoveredHost{h})
	assert.Nil(t, repo.sweep)
	run.sweep = batch.sweep
	require.True(t, run.canMatch(h))
	run.start = h.ObservedAt.Add(time.Millisecond)
	assert.True(t, run.canMatch(h), "whole-second local result in the start second")
	early := h
	early.ObservedAt = h.ObservedAt.Add(time.Microsecond)
	run.sweep = repo.WithLocalSweep(cidr, nil, []DiscoveredHost{early}).sweep
	assert.False(t, run.canMatch(early), "a precise timestamp before the start is stale")
	run.start, run.sweep = h.ObservedAt, batch.sweep
	other := h
	other.RunID = uuid.New()
	assert.False(t, run.canMatch(other))
	assert.Nil(t, repo.WithLocalSweep(cidr, nil, []DiscoveredHost{h, other}).sweep)
	other = h
	other.ObservedAt = time.Time{}
	assert.Nil(t, repo.WithLocalSweep(cidr, nil, []DiscoveredHost{h, other}).sweep)
	run.sweep = repo.WithLocalSweep("192.0.2.0/25", nil, []DiscoveredHost{h}).sweep
	assert.False(t, run.canMatch(h))
	run.sweep = repo.WithLocalSweep(cidr, ParseExclusionList([]string{h.IPAddress}), []DiscoveredHost{h}).sweep
	assert.False(t, run.canMatch(h))
	for _, mac := range []string{"", "02:11:22:33:44:55", "00:00:5e:00:01:ff", "00:00:5e:00:02:01",
		"00:00:0c:07:ac:01", "00:00:0c:9f:ff:01", "00:05:73:a0:00:11", "00:07:b4:00:00:01", "00:07:b4:03:ff:01"} {
		h.MACAddress = mac
		run.sweep = repo.WithLocalSweep(cidr, nil, []DiscoveredHost{h}).sweep
		assert.False(t, run.canMatch(h), mac)
	}
}
