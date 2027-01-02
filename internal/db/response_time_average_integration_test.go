//go:build integration

package db

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #1906: the average response time is the mean of the measured ones, whichever
// statement records the sighting. A sighting without a response time and the
// rounding of the stored average must not pull it down.
func TestDiscoveryResponseTimeAverage(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDiscoveryRepository(database)

	const (
		subnet = "198.51.100.0/24"
		ip     = "198.51.100.61"
		freeIP = "198.51.100.62"
		mac    = "bc:24:11:19:06:01"
		other  = "bc:24:11:19:06:02"
	)
	host := func(ip, mac string, ms int) *DiscoveredHost {
		return &DiscoveredHost{
			IPAddress: ip, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac, ResponseTimeMS: ms,
		}
	}
	record := func(t *testing.T, h *DiscoveredHost) SightingOutcome {
		t.Helper()
		out, err := repo.RecordDiscoveredHost(ctx, h, subnet, nil, true)
		require.NoError(t, err)
		return out
	}

	// Each path returns a function that records the nth sighting of the host
	// with the MAC address mac; the first one inserts it.
	paths := []struct {
		name  string
		sight func(t *testing.T, n, ms int)
	}{
		{"discovery engine", func(t *testing.T, n, ms int) {
			t.Helper()
			if n == 0 {
				require.NoError(t, repo.InsertDiscoveredHost(ctx, host(ip, mac, ms)))
				return
			}
			require.NoError(t, repo.UpdateDiscoveredHost(ctx, host(ip, mac, ms)))
		}},
		{"same address", func(t *testing.T, n, ms int) {
			t.Helper()
			assert.Equal(t, n == 0, record(t, host(ip, mac, ms)).Created)
		}},
		{"move to a free address", func(t *testing.T, n, ms int) {
			t.Helper()
			addresses := []string{ip, freeIP}
			out := record(t, host(addresses[n%2], mac, ms))
			if n > 0 {
				assert.Equal(t, addresses[(n+1)%2], out.MovedFromIP)
			}
		}},
		{"swap with another host", func(t *testing.T, n, ms int) {
			t.Helper()
			addresses := []string{ip, freeIP}
			out := record(t, host(addresses[n%2], mac, ms))
			if n > 0 {
				assert.NotEqual(t, uuid.Nil, out.VacatedHostID)
			}
			record(t, host(addresses[(n+1)%2], other, 90))
		}},
	}
	samples := []struct {
		name string
		ms   []int
	}{
		{"first sighting without a response time", []int{0, 8, 8, 8}},
		{"sightings without a response time in between", []int{4, 0, 0, 0, 2, 0, 9}},
		{"mean above the first response time", []int{10, 11, 11, 11, 11, 11}},
		{"mean that is not a whole number", []int{3, 4, 4, 1, 1}},
		{"never a response time", []int{0, 0, 0}},
	}

	for _, path := range paths {
		for _, tt := range samples {
			t.Run(path.name+"/"+tt.name, func(t *testing.T) {
				remove := func() {
					_, err := database.ExecContext(ctx,
						`DELETE FROM hosts WHERE mac_address IN ($1::macaddr, $2::macaddr)`, mac, other)
					require.NoError(t, err)
				}
				remove()
				t.Cleanup(remove)

				var measured, sum, lowest, highest int
				for n, ms := range tt.ms {
					path.sight(t, n, ms)
					var got struct {
						Count int  `db:"discovery_count"`
						Last  *int `db:"response_time_ms"`
						Min   *int `db:"response_time_min_ms"`
						Max   *int `db:"response_time_max_ms"`
						Avg   *int `db:"response_time_avg_ms"`
					}
					require.NoError(t, database.GetContext(ctx, &got, `
						SELECT discovery_count, response_time_ms, response_time_min_ms,
						       response_time_max_ms, response_time_avg_ms
						FROM hosts WHERE mac_address = $1::macaddr`, mac))
					assert.Equal(t, n+1, got.Count, "every sighting counts")
					if ms > 0 {
						if measured == 0 {
							lowest = ms
						}
						lowest, highest = min(lowest, ms), max(highest, ms)
						measured++
						sum += ms
						require.NotNil(t, got.Last)
						assert.Equal(t, ms, *got.Last)
					}
					if measured == 0 {
						assert.Nil(t, got.Last)
						assert.Nil(t, got.Min)
						assert.Nil(t, got.Max)
						assert.Nil(t, got.Avg)
						continue
					}
					require.NotNil(t, got.Min)
					require.NotNil(t, got.Max)
					require.NotNil(t, got.Avg)
					assert.Equal(t, lowest, *got.Min, "after sighting %d", n+1)
					assert.Equal(t, highest, *got.Max, "after sighting %d", n+1)
					assert.Equal(t, int(math.Round(float64(sum)/float64(measured))), *got.Avg, "after sighting %d", n+1)
				}
			})
		}
	}
}

// #1906: a merge combines the measured response times of both hosts, so the
// average stays the mean of all of them.
func TestMergeHosts_CombinesResponseTimes(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	discovery := NewDiscoveryRepository(database)

	const targetIP, sourceIP = "198.51.100.63", "198.51.100.64"
	type stats struct {
		Last  *int  `db:"response_time_ms"`
		Min   *int  `db:"response_time_min_ms"`
		Max   *int  `db:"response_time_max_ms"`
		Avg   *int  `db:"response_time_avg_ms"`
		Count int   `db:"response_time_count"`
		Sum   int64 `db:"response_time_sum_ms"`
	}
	ms := func(v int) *int { return &v }
	// older represents a host with response time summaries but no count or sum.
	older := func(minMS, maxMS, avgMS int) *stats {
		return &stats{Last: ms(maxMS), Min: ms(minMS), Max: ms(maxMS), Avg: ms(avgMS)}
	}

	for _, tt := range []struct {
		name             string
		target, source   []int  // response times discovery measured
		olderT, olderS   *stats // replaces them
		sourceSeenLater  bool
		want             stats
		wantAvgAfter10MS int
	}{
		{name: "one each", target: []int{2}, source: []int{18},
			want: stats{ms(2), ms(2), ms(18), ms(10), 2, 20}, wantAvgAfter10MS: 10},
		{name: "source seen later", target: []int{2}, source: []int{18}, sourceSeenLater: true,
			want: stats{ms(18), ms(2), ms(18), ms(10), 2, 20}, wantAvgAfter10MS: 10},
		{name: "weighted by the number of measurements", target: []int{3, 3, 3}, source: []int{8},
			want: stats{ms(3), ms(3), ms(8), ms(4), 4, 17}, wantAvgAfter10MS: 5},
		{name: "nothing measured on the source", target: []int{4, 6}, sourceSeenLater: true,
			want: stats{ms(6), ms(4), ms(6), ms(5), 2, 10}, wantAvgAfter10MS: 7},
		{name: "nothing measured on the target", source: []int{4, 6},
			want: stats{ms(6), ms(4), ms(6), ms(5), 2, 10}, wantAvgAfter10MS: 7},
		{name: "nothing measured on either", wantAvgAfter10MS: 10},
		{name: "older average on the source", target: []int{2}, olderS: older(10, 30, 20),
			want: stats{ms(2), ms(2), ms(30), ms(2), 1, 2}, wantAvgAfter10MS: 6},
		{name: "older average on the target", olderT: older(10, 30, 20), source: []int{2},
			want: stats{ms(30), ms(2), ms(30), ms(2), 1, 2}, wantAvgAfter10MS: 6},
		{name: "older average on both", olderT: older(4, 9, 7), olderS: older(10, 30, 20),
			want: stats{ms(9), ms(4), ms(30), ms(7), 0, 0}, wantAvgAfter10MS: 10},
		{name: "older average on the source only", olderS: older(10, 30, 20),
			want: stats{ms(30), ms(10), ms(30), ms(20), 0, 0}, wantAvgAfter10MS: 10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host := func(ip string, measured []int, old *stats, lastSeen time.Time) uuid.UUID {
				t.Helper()
				id := addFixtureHost(t, database, ip)
				for _, v := range measured {
					require.NoError(t, discovery.UpdateDiscoveredHost(ctx, &DiscoveredHost{
						IPAddress: ip, Status: HostStatusUp, Method: DiscoveryMethodPing, ResponseTimeMS: v,
					}))
				}
				if old != nil {
					_, err := database.ExecContext(ctx, `
						UPDATE hosts SET response_time_ms = $2, response_time_min_ms = $3,
						                 response_time_max_ms = $4, response_time_avg_ms = $5
						WHERE id = $1`, id, old.Last, old.Min, old.Max, old.Avg)
					require.NoError(t, err)
				}
				_, err := database.ExecContext(ctx, `UPDATE hosts SET last_seen = $2 WHERE id = $1`, id, lastSeen)
				require.NoError(t, err)
				return id
			}
			seen := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			sourceSeen := seen.Add(-time.Hour)
			if tt.sourceSeenLater {
				sourceSeen = seen.Add(time.Hour)
			}
			target := host(targetIP, tt.target, tt.olderT, seen)
			source := host(sourceIP, tt.source, tt.olderS, sourceSeen)

			_, err := repo.MergeHosts(ctx, target, source)
			require.NoError(t, err)

			read := func() (got stats) {
				t.Helper()
				require.NoError(t, database.GetContext(ctx, &got, `
					SELECT response_time_ms, response_time_min_ms, response_time_max_ms, response_time_avg_ms,
					       response_time_count, response_time_sum_ms
					FROM hosts WHERE id = $1`, target))
				return got
			}
			assert.Equal(t, tt.want, read())

			// The next measurement carries on from the combined ones.
			require.NoError(t, discovery.UpdateDiscoveredHost(ctx, &DiscoveredHost{
				IPAddress: targetIP, Status: HostStatusUp, Method: DiscoveryMethodPing, ResponseTimeMS: 10,
			}))
			assert.Equal(t, ms(tt.wantAvgAfter10MS), read().Avg)
		})
	}
}
