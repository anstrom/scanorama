package enrichment

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrioritizeExtendedAlternatesWithinBudgetAndTakesTurns(t *testing.T) {
	first := BannerTarget{HostID: uuid.New(), IP: "192.0.2.10"}
	second := BannerTarget{HostID: uuid.New(), IP: "192.0.2.11"}
	const unnamed, guessed, silent = 12000, 13000, 14000
	eligible := &pendingBannerGrab{canProbe: true}
	jobs := []bannerJob{
		{target: first, port: PortInfo{Number: silent}, pending: &pendingBannerGrab{silent: true}},
		{target: first, port: PortInfo{Number: 22, Service: serviceSSH, ServiceMethod: "table"}},
		{target: second, port: PortInfo{Number: 443}},
		{target: first, port: PortInfo{Number: unnamed + maxExtendedProbesPerHost}, pending: eligible},
		{target: second, port: PortInfo{Number: 15000}, pending: eligible},
	}
	for i := maxExtendedProbesPerHost / 2; i > 0; i-- {
		jobs = append(jobs,
			bannerJob{target: first, port: PortInfo{
				Number: guessed + i, Service: "example-application", ServiceMethod: "table",
			}, pending: eligible},
			bannerJob{target: first, port: PortInfo{Number: unnamed + i}, pending: eligible},
		)
	}
	known, _ := partitionBannerJobs(jobs)
	require.Len(t, known, 2)
	assert.Equal(t, 22, known[0].port.Number)
	assert.Equal(t, 443, known[1].port.Number)

	scheduled := prioritizeExtended(jobs)
	require.Len(t, scheduled, maxExtendedProbesPerHost+3)
	assert.Equal(t, unnamed+1, scheduled[0].port.Number)
	assert.Equal(t, 15000, scheduled[1].port.Number)
	assert.Equal(t, guessed+1, scheduled[2].port.Number)
	assert.Equal(t, unnamed+2, scheduled[3].port.Number)
	for _, job := range scheduled[:maxExtendedProbesPerHost+1] {
		assert.True(t, job.port.AllowExtendedProbe)
	}
	assert.Equal(t, silent, scheduled[len(scheduled)-1].port.Number)
	assert.False(t, scheduled[len(scheduled)-2].port.AllowExtendedProbe)
	assert.False(t, scheduled[len(scheduled)-1].port.AllowExtendedProbe)
}
