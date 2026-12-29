//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Either ID can survive a merge of a record that is not up and a more recently
// seen live one. Only keeping the former changes the surviving host's status.
func TestMergeHosts_LiveAddress(t *testing.T) {
	const oldIP, liveIP = "192.0.2.41", "192.0.2.42"
	for _, keep := range []string{HostStatusGone, HostStatusDown, HostStatusUnknown, HostStatusUp} {
		t.Run("keep "+keep, func(t *testing.T) {
			stale := keep
			if keep == HostStatusUp {
				stale = HostStatusGone
			}
			ctx := t.Context()
			database := newHostScratchDB(t)
			repo := NewHostRepository(database)
			gone, live := uuid.New(), uuid.New()
			seen := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
			oldSeen, observed := seen.Add(-3*time.Hour), seen.Add(-time.Minute)
			_, err := database.ExecContext(ctx, `
				INSERT INTO hosts (id, ip_address, status, first_seen, last_seen, last_observed_at,
				                   status_changed_at, timeout_count, last_timeout_at)
				VALUES ($1, $2, $9, $5, $5, NULL, $6, 5, $6),
				       ($3, $4, 'up', $7, $8, $7, $7, 0, NULL)`,
				gone, oldIP, live, liveIP, oldSeen, seen.Add(-2*time.Hour), observed, seen, stale)
			require.NoError(t, err)
			_, err = database.ExecContext(ctx, `
				INSERT INTO host_ip_history (host_id, ip_address, first_seen, last_seen)
				SELECT id, ip_address, first_seen, last_seen FROM hosts WHERE id IN ($1, $2)`, gone, live)
			require.NoError(t, err)
			before, err := repo.ScanSnapshot(ctx)
			require.NoError(t, err)

			target, source := gone, live
			if keep == HostStatusUp {
				target, source = live, gone
			}
			_, err = repo.MergeHosts(ctx, target, source)
			require.NoError(t, err)
			host, err := repo.GetHost(ctx, target)
			require.NoError(t, err)
			assert.Equal(t, liveIP, host.IPAddress.String())
			assert.False(t, host.IPVacated)
			assert.Equal(t, HostStatusUp, host.Status)
			assert.Zero(t, host.TimeoutCount)
			assert.True(t, host.LastSeen.Equal(seen))
			var observedAt time.Time
			var lastTimeout, unobserved *time.Time
			var sourceExists bool
			require.NoError(t, database.QueryRowContext(ctx, `
				SELECT last_observed_at, last_unobserved_seen_at, last_timeout_at,
				       EXISTS (SELECT 1 FROM hosts WHERE id = $2)
				FROM hosts WHERE id = $1`, target, source).Scan(&observedAt, &unobserved, &lastTimeout, &sourceExists))
			assert.False(t, sourceExists)
			assert.Nil(t, lastTimeout)
			assert.Nil(t, unobserved)
			assert.True(t, observedAt.Equal(observed))

			history, err := repo.GetHostIPHistory(ctx, target)
			require.NoError(t, err)
			require.Len(t, history, 2)
			assert.Equal(t, liveIP, history[0].IPAddress)
			assert.True(t, history[0].IsCurrent)
			assert.True(t, history[0].FirstSeen.Equal(observed))
			assert.True(t, history[0].LastSeen.Equal(seen))
			assert.Equal(t, oldIP, history[1].IPAddress)
			assert.False(t, history[1].IsCurrent)
			assert.True(t, history[1].FirstSeen.Equal(oldSeen))
			assert.True(t, history[1].LastSeen.Equal(oldSeen))

			require.NotNil(t, host.StatusChangedAt)
			if keep == HostStatusUp {
				assert.True(t, host.StatusChangedAt.Equal(observed))
				return
			}
			require.NotNil(t, host.PreviousStatus)
			assert.Equal(t, keep, *host.PreviousStatus)
			assert.True(t, host.StatusChangedAt.After(seen))
			var changed time.Time
			require.NoError(t, database.QueryRowContext(ctx, `
				SELECT changed_at FROM host_status_events
				WHERE host_id = $1 AND from_status = $2 AND to_status = 'up'`, target, keep).Scan(&changed))
			assert.True(t, host.StatusChangedAt.Equal(changed))

			// Both addresses changed ownership. A scan started before the merge
			// must neither recreate the old owner nor write to the new one (087).
			scan := repo.ForScan(before, uuid.Nil)
			for _, ip := range []string{oldIP, liveIP} {
				_, err = scan.UpsertForScan(ctx, IPAddr{IP: net.ParseIP(ip)}, HostStatusUp, "", "", seen)
				require.ErrorIs(t, err, ErrHostHeld, ip)
			}
			after, err := repo.ScanSnapshot(ctx)
			require.NoError(t, err)
			fresh, err := repo.ForScan(after, target).UpsertForScan(ctx,
				IPAddr{IP: net.ParseIP(liveIP)}, HostStatusUp, "", "", seen)
			require.NoError(t, err)
			assert.Equal(t, target, fresh.ID)
		})
	}
}

func TestMergeHosts_KeepsTargetAddress(t *testing.T) {
	seen := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	older, newer := seen.Add(-time.Minute), seen.Add(time.Minute)
	for _, tc := range []struct {
		name, targetStatus, sourceStatus string
		targetSeen, sourceSeen           *time.Time
		vacated                          bool
	}{
		{"older", "gone", "up", &seen, &older, false},
		{"tie", "gone", "up", &seen, &seen, false},
		{"unknown source time", "gone", "up", &seen, nil, false},
		{"unknown target time", "gone", "up", nil, &newer, false},
		{"vacated", "gone", "up", &seen, &newer, true},
		{"both up", "up", "up", &seen, &newer, false},
		{"source down", "gone", "down", &seen, &newer, false},
		{"older than down target", "down", "up", &seen, &older, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			target, source := uuid.New(), uuid.New()
			const ip = "192.0.2.51"
			// Only the old schema allows a missing last_seen. In those cases
			// the stored bound ties the other host's sighting after backfill.
			database := migratedTestDB(t, "094", func(database *DB) {
				_, err := database.ExecContext(ctx, `
					INSERT INTO hosts (id, ip_address, status, last_seen, ip_vacated, last_unobserved_seen_at)
					VALUES ($1, $2, $3, $4, FALSE, COALESCE($4::timestamptz, $7::timestamptz)),
					       ($5, '192.0.2.52', $6, $7, $8, COALESCE($7::timestamptz, $4::timestamptz))`,
					target, ip, tc.targetStatus, tc.targetSeen, source, tc.sourceStatus, tc.sourceSeen, tc.vacated)
				require.NoError(t, err)
			})
			repo := NewHostRepository(database)
			_, err := repo.MergeHosts(ctx, target, source)
			require.NoError(t, err)
			host, err := repo.GetHost(ctx, target)
			require.NoError(t, err)
			assert.Equal(t, ip, host.IPAddress.String())
			assert.Equal(t, tc.targetStatus, host.Status)
			assert.Nil(t, host.StatusChangedAt)
		})
	}
}

// MAC conflicts follow the address the merged host ends up with, and so does
// the scan hold they place on it.
func TestMergeHosts_MACConflicts(t *testing.T) {
	const (
		oldIP, liveIP              = "192.0.2.61", "192.0.2.62"
		targetMAC, sourceMAC       = "02:00:00:00:00:a1", "02:00:00:00:00:b1"
		targetFormer, sourceFormer = "02:00:00:00:00:a2", "02:00:00:00:00:b2"
		stale, disputed            = "02:00:00:00:00:01", "02:00:00:00:00:02"
	)
	resolved := []string{targetMAC, sourceMAC, targetFormer, sourceFormer}
	seen := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	first, last := seen.Add(-2*time.Hour), seen.Add(-time.Hour)
	for _, merge := range []struct {
		name    string
		vacated bool
		status  string
		adopts  bool
	}{
		{"vacated target", true, HostStatusGone, true},
		{"newer live source", false, HostStatusGone, true},
		{"address kept", false, HostStatusUp, false},
	} {
		for _, tc := range []struct {
			name      string
			atTarget  []string
			atSource  []string
			wantMoved []string
			wantKept  []string
		}{
			{"stale target", []string{stale}, nil, []string{}, []string{stale}},
			{"unresolved source", []string{stale}, []string{disputed, stale},
				[]string{stale, disputed}, []string{stale}},
			{"resolved source", []string{sourceMAC}, resolved, []string{}, []string{}},
		} {
			t.Run(merge.name+"/"+tc.name, func(t *testing.T) {
				ctx := t.Context()
				database := newHostScratchDB(t)
				repo := NewHostRepository(database)
				target, source := uuid.New(), uuid.New()
				_, err := database.ExecContext(ctx, `
					INSERT INTO hosts (id, ip_address, status, last_seen, mac_address, ip_vacated)
					VALUES ($1, $2, $3, $4, $5, $6), ($7, $8, 'up', $9, $10, FALSE)`,
					target, oldIP, merge.status, seen.Add(-time.Minute), targetMAC, merge.vacated,
					source, liveIP, seen, sourceMAC)
				require.NoError(t, err)
				_, err = database.ExecContext(ctx, `
					INSERT INTO host_known_macs (host_id, mac_address) VALUES ($1, $2), ($3, $4)`,
					target, targetFormer, source, sourceFormer)
				require.NoError(t, err)
				for id, macs := range map[uuid.UUID][]string{target: tc.atTarget, source: tc.atSource} {
					for _, mac := range macs {
						_, err = database.ExecContext(ctx, `
							INSERT INTO host_mac_conflicts
								(host_id, reported_mac, vendor, mac_source, first_seen, last_seen)
							VALUES ($1, $2, 'Acme', 'arp_router', $3, $4)`, id, mac, first, last)
						require.NoError(t, err)
					}
				}

				_, err = repo.MergeHosts(ctx, target, source)
				require.NoError(t, err)

				want, ip := tc.wantKept, oldIP
				if merge.adopts {
					want, ip = tc.wantMoved, liveIP
				}
				conflicts, err := repo.GetHostMACConflicts(ctx, target)
				require.NoError(t, err)
				got := make([]string, 0, len(conflicts))
				for _, c := range conflicts {
					got = append(got, c.ReportedMAC)
					require.NotNil(t, c.Vendor)
					assert.Equal(t, "Acme", *c.Vendor)
					assert.True(t, c.FirstSeen.Equal(first))
					assert.True(t, c.LastSeen.Equal(last))
				}
				assert.ElementsMatch(t, want, got)
				var total, fromRouter int
				require.NoError(t, database.QueryRowContext(ctx, `
					SELECT count(*), count(*) FILTER (WHERE mac_source = 'arp_router')
					FROM host_mac_conflicts`).Scan(&total, &fromRouter))
				assert.Equal(t, len(want), total)
				assert.Equal(t, len(want), fromRouter)

				snapshot, err := repo.ScanSnapshot(ctx)
				require.NoError(t, err)
				_, err = repo.ForScan(snapshot, target).UpsertForScan(ctx,
					IPAddr{IP: net.ParseIP(ip)}, HostStatusUp, "", "", seen)
				if len(want) > 0 {
					assert.ErrorIs(t, err, ErrHostHeld)
				} else {
					assert.NoError(t, err)
				}
			})
		}
	}
}

// The floating flag goes with an adopted address, and a former floating
// address's backing MACs neither name the host nor end a conflict.
func TestMergeHosts_FloatingAddress(t *testing.T) {
	const (
		oldIP, liveIP        = "192.0.2.71", "192.0.2.72"
		targetMAC, sourceMAC = "02:00:00:00:00:a1", "02:00:00:00:00:b1"
		targetKnown          = "02:00:00:00:00:a2"
		sourceKnown          = "02:00:00:00:00:b2"
		reason               = "failover pair"
	)
	seen := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for _, merge := range []struct {
		name    string
		vacated bool
		status  string
		adopts  bool
	}{
		{"vacated target", true, HostStatusGone, true},
		{"newer live source", false, HostStatusGone, true},
		{"address kept", false, HostStatusUp, false},
	} {
		for _, tc := range []struct {
			name       string
			targetVIP  bool
			sourceMAC  *string
			atSource   []string
			unresolved []string
		}{
			{"floating target", true, new(sourceMAC),
				[]string{targetMAC, targetKnown, sourceKnown}, []string{targetMAC, targetKnown}},
			{"floating target, source without a MAC", true, nil,
				[]string{targetMAC}, []string{targetMAC}},
			{"floating source", false, new(sourceMAC), nil, []string{}},
		} {
			t.Run(merge.name+"/"+tc.name, func(t *testing.T) {
				ctx := t.Context()
				database := newHostScratchDB(t)
				repo := NewHostRepository(database)
				target, source := uuid.New(), uuid.New()
				_, err := database.ExecContext(ctx, `
					INSERT INTO hosts (id, ip_address, status, last_seen, mac_address, mac_source, vendor,
					                   ip_vacated, is_vip, vip_reason)
					VALUES ($1, $2, $3, $4, $5, 'arp', 'Old', $6, $7, CASE WHEN $7 THEN $8 END),
					       ($9, $10, 'up', $11, $12::macaddr,
					        CASE WHEN $12::macaddr IS NOT NULL THEN 'arp_router' END,
					        CASE WHEN $12::macaddr IS NOT NULL THEN 'New' END,
					        FALSE, NOT $7, CASE WHEN NOT $7 THEN $8 END)`,
					target, oldIP, merge.status, seen.Add(-time.Minute), targetMAC, merge.vacated,
					tc.targetVIP, reason, source, liveIP, seen, tc.sourceMAC)
				require.NoError(t, err)
				_, err = database.ExecContext(ctx, `
					INSERT INTO host_known_macs (host_id, mac_address)
					VALUES ($1, $2), ($1, $3), ($4, $5)`,
					target, targetMAC, targetKnown, source, sourceKnown)
				require.NoError(t, err)
				for _, mac := range tc.atSource {
					_, err = database.ExecContext(ctx,
						`INSERT INTO host_mac_conflicts (host_id, reported_mac, first_seen, last_seen)
						 VALUES ($1, $2, $3, $3)`, source, mac, seen)
					require.NoError(t, err)
				}

				_, err = repo.MergeHosts(ctx, target, source)
				require.NoError(t, err)

				ip, floating, mac, macSource, vendor := oldIP, tc.targetVIP, new(targetMAC), new("arp"), new("Old")
				known := []string{targetMAC, targetKnown, sourceKnown}
				if tc.sourceMAC != nil {
					known = append(known, sourceMAC)
				}
				if !merge.adopts && !tc.targetVIP {
					known = []string{targetMAC, targetKnown}
				}
				if merge.adopts {
					ip, floating, mac = liveIP, !tc.targetVIP, tc.sourceMAC
					macSource, vendor = nil, nil
					if tc.sourceMAC != nil {
						macSource, vendor = new("arp_router"), new("New")
					}
					if tc.targetVIP {
						known = []string{sourceKnown}
						if tc.sourceMAC != nil {
							known = append(known, sourceMAC)
						}
					}
				}
				var gotIP string
				var gotVIP bool
				var gotReason, gotMAC, gotMACSource, gotVendor *string
				require.NoError(t, database.QueryRowContext(ctx, `
					SELECT host(ip_address), is_vip, vip_reason, mac_address::text, mac_source, vendor
					FROM hosts WHERE id = $1`, target).Scan(
					&gotIP, &gotVIP, &gotReason, &gotMAC, &gotMACSource, &gotVendor))
				assert.Equal(t, ip, gotIP)
				assert.Equal(t, floating, gotVIP)
				if floating {
					assert.Equal(t, new(reason), gotReason)
				} else {
					assert.Nil(t, gotReason)
				}
				assert.Equal(t, mac, gotMAC)
				assert.Equal(t, macSource, gotMACSource)
				assert.Equal(t, vendor, gotVendor)
				var gotKnown []string
				require.NoError(t, database.SelectContext(ctx, &gotKnown,
					`SELECT mac_address::text FROM host_known_macs WHERE host_id = $1`, target))
				assert.ElementsMatch(t, known, gotKnown)

				if !merge.adopts {
					return
				}
				// A conflict at an address that stays floating holds nothing.
				if floating {
					_, err = database.ExecContext(ctx, recordProbeConflict, target)
					require.NoError(t, err)
				}
				conflicts, err := repo.GetHostMACConflicts(ctx, target)
				require.NoError(t, err)
				if !floating {
					got := make([]string, 0, len(conflicts))
					for _, c := range conflicts {
						got = append(got, c.ReportedMAC)
					}
					assert.ElementsMatch(t, tc.unresolved, got)
				}

				snapshot, err := repo.ScanSnapshot(ctx)
				require.NoError(t, err)
				_, err = repo.ForScan(snapshot, target).UpsertForScan(ctx,
					IPAddr{IP: net.ParseIP(ip)}, HostStatusUp, "", "", seen)
				if floating {
					assert.NoError(t, err)
				} else {
					assert.ErrorIs(t, err, ErrHostHeld)
				}
				for _, name := range []string{"DNS records", "banner", "SNMP", "certificate"} {
					stored, err := probeWrites[name].write(ctx, database, target, ip)
					require.NoError(t, err, name)
					assert.Equal(t, floating, stored, name)
					assert.Equal(t, floating, probeWrites[name].isStored(t, database, target), name)
				}
			})
		}
	}
}
