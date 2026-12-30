//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedHostEvidence populates every evidence source queried by HostEvidence and
// scanKnowledgeSQL for hostID at ip in its current address period: SNMP
// (161/udp), banner (80/tcp), certificate (443/tcp), port scan (80/tcp open),
// host-scoped mDNS name, host-scoped OS detection, and reverse DNS PTR.
func seedHostEvidence(
	t *testing.T, f *retentionFixture, hostID uuid.UUID, ip, mac string, observedAt time.Time, tag string,
) {
	t.Helper()
	var period int64
	require.NoError(t, f.db.GetContext(f.ctx, &period,
		`SELECT period FROM address_periods WHERE ip_address = $1::inet`, ip))

	jobID := f.job("completed", 1, "seed-"+tag)
	f.exec(`INSERT INTO port_scans (job_id, host_id, port, protocol, state, service_name, scanned_at, origin)
		VALUES ($1, $2, 80, 'tcp', 'open', 'unknown', $3,
		        ROW($4::inet, $5::macaddr, $3::timestamptz, $6::bigint)::evidence_origin)`,
		jobID, hostID, observedAt, ip, mac, period)

	f.exec(`INSERT INTO host_snmp_data (host_id, sys_descr, sys_object_id, sys_name, collected_at, origin)
		VALUES ($1, $2, '.1.3.6.1.4.1.99999.1', $3, $4,
		        ROW($5::inet, $6::macaddr, $4::timestamptz, $7::bigint)::evidence_origin)`,
		hostID, "SNMP-"+tag, "snmp-"+tag, observedAt, ip, mac, period)

	f.exec(`INSERT INTO port_banners
		(host_id, port, protocol, service, service_guessed, raw_banner, http_title, scanned_at, origin)
		VALUES ($1, 80, 'tcp', 'http', false, $2, $3, $4,
		        ROW($5::inet, $6::macaddr, $4::timestamptz, $7::bigint)::evidence_origin)`,
		hostID, "Server-"+tag, "Title-"+tag, observedAt, ip, mac, period)

	f.exec(`INSERT INTO certificates (host_id, port, subject_cn, issuer, sans, scanned_at, origin)
		VALUES ($1, 443, $2, $3, $4, $5, ROW($6::inet, $7::macaddr, $5::timestamptz, $8::bigint)::evidence_origin)`,
		hostID, tag+".example.test", "Issuer-"+tag, "{"+tag+".example.test}", observedAt, ip, mac, period)

	f.exec(`INSERT INTO identity_observations
		(host_id, address, observed_at, state, source, evidence, observed_mac, probe_state, period)
		VALUES
		($1, $2::inet, $3, 'collected', 'mdns.name',
		 jsonb_build_array(jsonb_build_object('Source', 'mdns.name', 'Value', $4::text)), $5::macaddr, 0, $6),
		($1, $2::inet, $3, '', 'host-os',
		 jsonb_build_array(jsonb_build_object('signal', 'os', 'family', 'Linux', 'name', $7::text, 'accuracy', 98)),
		 $5::macaddr, 0, $6)`,
		hostID, ip, observedAt, "mdns-"+tag+".local", mac, period, "Linux-"+tag)

	f.exec(`INSERT INTO dns_cache (direction, lookup_key, resolved_value, resolved_at, last_error)
		VALUES ('reverse', $1, $2, $3, NULL)
		ON CONFLICT (direction, lookup_key, resolved_value) DO UPDATE SET resolved_at = EXCLUDED.resolved_at`,
		ip, "ptr-"+tag+".example.test", observedAt)
}

func TestEvidenceQueriesEdgeCases(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	hosts := NewHostRepository(f.db)
	smart := NewSmartScanRepository(f.db)

	now := time.Now().UTC().Truncate(time.Microsecond)
	evidenceAtTime := now.Add(-2 * time.Hour)
	closedAtTime := now.Add(-1 * time.Hour)

	// Make sure address_periods.changed_at predates reverse DNS lookups.
	backdatePeriod := func(ip string, at time.Time) {
		f.exec(`UPDATE address_periods SET changed_at = $1 WHERE ip_address = $2::inet`, at, ip)
	}

	t.Run("address moved to another host drops old period evidence", func(t *testing.T) {
		const ip = "192.0.2.10"
		const movedIP = "192.0.2.11"
		oldHost := f.host(ip)
		f.exec(`UPDATE hosts SET mac_address = '02:00:00:00:01:01' WHERE id = $1`, oldHost)
		backdatePeriod(ip, evidenceAtTime.Add(-time.Hour))
		seedHostEvidence(t, f, oldHost, ip, "02:00:00:00:01:01", evidenceAtTime, "old-holder")

		// Move oldHost away and give ip to newHost (starts a new address period).
		f.exec(`UPDATE hosts SET ip_address = $1::inet WHERE id = $2`, movedIP, oldHost)
		newHost := f.host(ip)
		f.exec(`UPDATE hosts SET mac_address = '02:00:00:00:01:02' WHERE id = $1`, newHost)
		backdatePeriod(ip, now.Add(-90*time.Minute))
		seedHostEvidence(t, f, newHost, ip, "02:00:00:00:01:02", now.Add(-30*time.Minute), "new-holder")

		ev, err := hosts.HostEvidence(f.ctx, []uuid.UUID{oldHost, newHost}, now)
		require.NoError(t, err)

		require.Contains(t, ev, oldHost)
		assert.Empty(t, ev[oldHost].SNMPSysDescr)
		assert.Empty(t, ev[oldHost].MDNSName)
		assert.Empty(t, ev[oldHost].Detection.Name)
		assert.Empty(t, ev[oldHost].Reads)
		assert.Empty(t, ev[oldHost].Certificates)
		assert.Empty(t, ev[oldHost].ReverseNames)

		require.Contains(t, ev, newHost)
		assert.Equal(t, "SNMP-new-holder", ev[newHost].SNMPSysDescr)
		assert.Equal(t, "mdns-new-holder.local", ev[newHost].MDNSName)
		assert.Equal(t, "Linux-new-holder", ev[newHost].Detection.Name)
		require.Len(t, ev[newHost].Reads, 1)
		require.Len(t, ev[newHost].Certificates, 1)
		require.Len(t, ev[newHost].ReverseNames, 1)
		assert.Equal(t, "ptr-new-holder.example.test", ev[newHost].ReverseNames[0].Name)
	})

	t.Run("reclaimed address keeps no evidence of its earlier period", func(t *testing.T) {
		// Same host, address, MAC and port: only the period tells the reads apart.
		const ip = "192.0.2.15"
		const mac = "02:00:00:00:01:05"
		hostID := f.host(ip)
		f.exec(`UPDATE hosts SET mac_address = $1 WHERE id = $2`, mac, hostID)
		backdatePeriod(ip, evidenceAtTime.Add(-time.Hour))
		seedHostEvidence(t, f, hostID, ip, mac, evidenceAtTime, "earlier")

		ev, err := hosts.HostEvidence(f.ctx, []uuid.UUID{hostID}, now)
		require.NoError(t, err)
		require.Len(t, ev[hostID].OpenPorts, 1)
		require.Equal(t, "http", ev[hostID].OpenPorts[0].Service, "the banner names the listener in its own period")
		k, err := smart.Knowledge(f.ctx, []uuid.UUID{hostID})
		require.NoError(t, err)
		require.True(t, k[hostID].HasServices)

		f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, hostID)
		f.exec(`UPDATE hosts SET ip_vacated = false WHERE id = $1`, hostID)
		var period int64
		require.NoError(t, f.db.GetContext(f.ctx, &period,
			`SELECT period FROM address_periods WHERE ip_address = $1::inet`, ip))
		f.exec(`INSERT INTO port_scans (job_id, host_id, port, protocol, state, service_name, scanned_at, origin)
			VALUES ($1, $2, 80, 'tcp', 'open', 'unknown', $3,
			        ROW($4::inet, $5::macaddr, $3::timestamptz, $6::bigint)::evidence_origin)`,
			f.job("completed", 1, "reclaimed"), hostID, now.Add(-30*time.Minute), ip, mac, period)

		ev, err = hosts.HostEvidence(f.ctx, []uuid.UUID{hostID}, now)
		require.NoError(t, err)
		h := ev[hostID]
		require.Len(t, h.OpenPorts, 1, "the listener was found again in the current period")
		assert.Empty(t, h.OpenPorts[0].Service, "an earlier banner must not name the current listener")
		assert.Empty(t, h.SNMPSysDescr)
		assert.Empty(t, h.MDNSName)
		assert.Empty(t, h.Detection.Name)
		assert.Empty(t, h.Reads)
		assert.Empty(t, h.Certificates)
		assert.Empty(t, h.ReverseNames)

		k, err = smart.Knowledge(f.ctx, []uuid.UUID{hostID})
		require.NoError(t, err)
		assert.True(t, k[hostID].HasOpenPorts)
		assert.False(t, k[hostID].HasServices, "an earlier banner must not count as a known service")
	})

	t.Run("port closed after evidence drops port evidence but keeps portless evidence", func(t *testing.T) {
		const ip = "192.0.2.20"
		const mac = "02:00:00:00:02:01"
		hostID := f.host(ip)
		f.exec(`UPDATE hosts SET mac_address = $1 WHERE id = $2`, mac, hostID)
		backdatePeriod(ip, evidenceAtTime.Add(-time.Hour))
		seedHostEvidence(t, f, hostID, ip, mac, evidenceAtTime, "closing")

		var period int64
		require.NoError(t, f.db.GetContext(f.ctx, &period,
			`SELECT period FROM address_periods WHERE ip_address = $1::inet`, ip))

		// Close 80/tcp, 443/tcp, and 161/udp after evidenceAtTime.
		closeJob := f.job("completed", 1, "close-ports")
		for _, p := range []struct {
			port  int
			proto string
		}{{80, "tcp"}, {443, "tcp"}, {161, "udp"}} {
			f.exec(`INSERT INTO port_scans (job_id, host_id, port, protocol, state, scanned_at, origin)
				VALUES ($1, $2, $3, $4, 'closed', $5,
				        ROW($6::inet, $7::macaddr, $5::timestamptz, $8::bigint)::evidence_origin)`,
				closeJob, hostID, p.port, p.proto, closedAtTime, ip, mac, period)
		}

		ev, err := hosts.HostEvidence(f.ctx, []uuid.UUID{hostID}, now)
		require.NoError(t, err)
		require.Contains(t, ev, hostID)
		h := ev[hostID]

		// Port-scoped evidence must be excluded after port closure.
		assert.Empty(t, h.SNMPSysDescr, "161/udp closed after SNMP read")
		assert.Empty(t, h.Reads, "80/tcp closed after banner read")
		assert.Empty(t, h.Certificates, "443/tcp closed after certificate read")
		for _, cp := range h.ClosedPorts {
			if cp.Number == 80 {
				assert.Empty(t, cp.Service, "banner service fallback on closed 80/tcp must not apply")
			}
		}

		// Evidence without a port must still be present (E3).
		assert.Equal(t, "mdns-closing.local", h.MDNSName)
		assert.Equal(t, "Linux-closing", h.Detection.Name)
		require.Len(t, h.ReverseNames, 1)
		assert.Equal(t, "ptr-closing.example.test", h.ReverseNames[0].Name)

		// scanKnowledgeSQL must agree: no open ports and no eligible banner service.
		k, err := smart.Knowledge(f.ctx, []uuid.UUID{hostID})
		require.NoError(t, err)
		assert.False(t, k[hostID].HasOpenPorts)
		assert.False(t, k[hostID].HasServices)
	})

	t.Run("MAC conflict blocks non-VIP evidence and VIP stays exempt", func(t *testing.T) {
		const plainIP = "192.0.2.30"
		const vipIP = "192.0.2.40"
		plainID := f.host(plainIP)
		vipID := f.host(vipIP)
		f.exec(`UPDATE hosts SET mac_address = '02:00:00:00:03:01' WHERE id = $1`, plainID)
		f.exec(`UPDATE hosts SET mac_address = '02:00:00:00:04:01', is_vip = true WHERE id = $1`, vipID)
		backdatePeriod(plainIP, evidenceAtTime.Add(-time.Hour))
		backdatePeriod(vipIP, evidenceAtTime.Add(-time.Hour))

		seedHostEvidence(t, f, plainID, plainIP, "02:00:00:00:03:01", evidenceAtTime, "plain")
		// VIP evidence observed under a different MAC + open MAC conflict (E2 exempt).
		seedHostEvidence(t, f, vipID, vipIP, "02:00:00:00:04:99", evidenceAtTime, "vip")

		f.exec(`INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES
			($1, '02:00:00:00:03:99'), ($2, '02:00:00:00:04:99')`, plainID, vipID)

		ev, err := hosts.HostEvidence(f.ctx, []uuid.UUID{plainID, vipID}, now)
		require.NoError(t, err)

		// Non-VIP host with open conflict: all evidence excluded.
		assert.Empty(t, ev[plainID].SNMPSysDescr)
		assert.Empty(t, ev[plainID].MDNSName)
		assert.Empty(t, ev[plainID].Detection.Name)
		assert.Empty(t, ev[plainID].OpenPorts)
		assert.Empty(t, ev[plainID].Reads)
		assert.Empty(t, ev[plainID].Certificates)
		assert.Empty(t, ev[plainID].ReverseNames)

		// VIP host: exempt from conflict and MAC mismatch (E2).
		assert.Equal(t, "SNMP-vip", ev[vipID].SNMPSysDescr)
		assert.Equal(t, "mdns-vip.local", ev[vipID].MDNSName)
		assert.Equal(t, "Linux-vip", ev[vipID].Detection.Name)
		assert.NotEmpty(t, ev[vipID].OpenPorts)
		require.Len(t, ev[vipID].Reads, 1)
		require.Len(t, ev[vipID].Certificates, 1)
		assert.Empty(t, ev[vipID].CertIssuers, "floating address certs are not added to CertIssuers")
		require.Len(t, ev[vipID].ReverseNames, 1)

		// Clearing the conflict restores non-VIP evidence.
		f.exec(`DELETE FROM host_mac_conflicts WHERE host_id = $1`, plainID)
		evAfter, err := hosts.HostEvidence(f.ctx, []uuid.UUID{plainID}, now)
		require.NoError(t, err)
		assert.Equal(t, "SNMP-plain", evAfter[plainID].SNMPSysDescr)
		assert.Equal(t, "mdns-plain.local", evAfter[plainID].MDNSName)
		assert.Equal(t, "Linux-plain", evAfter[plainID].Detection.Name)
		require.Len(t, evAfter[plainID].Reads, 1)
		require.Len(t, evAfter[plainID].Certificates, 1)
		require.Len(t, evAfter[plainID].ReverseNames, 1)
	})

	t.Run("vacated host excludes all evidence", func(t *testing.T) {
		const ip = "192.0.2.50"
		const mac = "02:00:00:00:05:01"
		hostID := f.host(ip)
		f.exec(`UPDATE hosts SET mac_address = $1 WHERE id = $2`, mac, hostID)
		backdatePeriod(ip, evidenceAtTime.Add(-time.Hour))
		seedHostEvidence(t, f, hostID, ip, mac, evidenceAtTime, "vacated")
		f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, hostID)

		ev, err := hosts.HostEvidence(f.ctx, []uuid.UUID{hostID}, now)
		require.NoError(t, err)
		h := ev[hostID]
		assert.True(t, h.Vacated)
		assert.Empty(t, h.SNMPSysDescr)
		assert.Empty(t, h.MDNSName)
		assert.Empty(t, h.Detection.Name)
		assert.Empty(t, h.OpenPorts)
		assert.Empty(t, h.Reads)
		assert.Empty(t, h.Certificates)
		assert.Empty(t, h.ReverseNames)
	})
}

func TestHostListJoinedAddressesAndEdgeCases(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewHostRepository(f.db)

	memberA := f.host("198.51.100.1")
	memberB := f.host("198.51.100.2")
	standalone := f.host("198.51.100.3")
	closedOnly := f.host("198.51.100.4")
	unscanned := f.host("198.51.100.5")
	vacated := f.host("198.51.100.6")
	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, vacated)

	job1 := f.job("completed", 3, "scan-1")
	job2 := f.job("completed", 2, "scan-2")
	job3 := f.job("completed", 1, "scan-3")

	// Joined device (memberA + memberB): 3 distinct open ports across 3 completed jobs.
	f.port(job1, memberA, 22, "open", "ssh")
	f.port(job2, memberA, 80, "open", "http")
	f.port(job3, memberB, 443, "open", "https")

	// Standalone host: 2 open ports across 1 completed job.
	f.port(job1, standalone, 22, "open", "ssh")
	f.port(job1, standalone, 80, "open", "http")

	// Closed-only host: 0 open ports, 1 total scanned, 1 completed job.
	f.port(job1, closedOnly, 22, "closed", "ssh")

	require.NoError(t, repo.JoinHosts(f.ctx, []uuid.UUID{memberA, memberB}))

	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	invCtx := v.Context(f.ctx)

	// 6 host rows collapse to 5 devices (memberA+memberB count as 1).
	const expectedDevices = int64(5)

	t.Run("sort by open_ports puts joined device first and unscanned last", func(t *testing.T) {
		got, total, err := repo.ListHosts(invCtx, &HostFilters{SortBy: sortColOpenPorts, SortOrder: "desc"}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, expectedDevices, total)
		require.Len(t, got, int(expectedDevices))
		assert.Contains(t, []uuid.UUID{memberA, memberB}, got[0].ID, "joined device with 3 open ports ranks first")
		assert.Equal(t, 3, got[0].OpenPorts)
		assert.Equal(t, standalone, got[1].ID, "standalone host with 2 open ports ranks second")
		assert.Equal(t, closedOnly, got[2].ID, "closed-only host (0 open) ranks before unscanned (NULL)")
		assert.Equal(t, 0, got[2].OpenPorts)
		assert.Equal(t, 1, got[2].ObservedPorts)
		assert.Contains(t, []uuid.UUID{unscanned, vacated}, got[3].ID)
		assert.Contains(t, []uuid.UUID{unscanned, vacated}, got[4].ID)
	})

	t.Run("sort by scan_count puts joined device first", func(t *testing.T) {
		got, total, err := repo.ListHosts(invCtx, &HostFilters{SortBy: filterFieldScanCount, SortOrder: "desc"}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, expectedDevices, total)
		require.Len(t, got, int(expectedDevices))
		assert.Contains(t, []uuid.UUID{memberA, memberB}, got[0].ID, "joined device with 3 scans ranks first")
		assert.Equal(t, 3, got[0].ScanCount)
	})

	t.Run("ListHostsByID matches ListHosts fields", func(t *testing.T) {
		byID, err := repo.ListHostsByID(invCtx, []uuid.UUID{standalone, closedOnly, unscanned})
		require.NoError(t, err)
		require.Len(t, byID, 3)
		assert.Equal(t, 2, byID[0].OpenPorts)
		assert.Equal(t, 1, byID[0].ScanCount)
		assert.Equal(t, 0, byID[1].OpenPorts)
		assert.Equal(t, 1, byID[1].ObservedPorts)
		assert.Equal(t, 0, byID[2].ObservedPorts)
	})

	t.Run("empty result and page past end", func(t *testing.T) {
		empty, total, err := repo.ListHosts(invCtx, &HostFilters{Search: "no-such-host"}, 0, 10)
		require.NoError(t, err)
		assert.Empty(t, empty)
		assert.Zero(t, total)

		pastEnd, total, err := repo.ListHosts(invCtx, &HostFilters{SortBy: sortColOpenPorts, SortOrder: "desc"}, 50, 10)
		require.NoError(t, err)
		assert.Empty(t, pastEnd)
		assert.Equal(t, expectedDevices, total)
	})
}

func TestServiceInventoryPaginationAndEdgeCases(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	hostRepo := NewHostRepository(f.db)
	svcRepo := NewServiceInventoryRepository(f.db)

	memberA := f.host("203.0.113.1")
	memberB := f.host("203.0.113.2")
	other := f.host("203.0.113.3")

	j1 := f.job("completed", 2, "svc-1")
	j2 := f.job("completed", 1, "svc-2")

	insertPort := func(job, host uuid.UUID, port int, state, svc string, at time.Time) {
		var ip string
		var period int64
		require.NoError(t, f.db.QueryRowContext(f.ctx,
			`SELECT host(h.ip_address), a.period FROM hosts h
			 JOIN address_periods a ON a.ip_address = h.ip_address WHERE h.id = $1`, host).Scan(&ip, &period))
		f.exec(`INSERT INTO port_scans (job_id, host_id, port, protocol, state, service_name, scanned_at, origin)
			VALUES ($1, $2, $3, 'tcp', $4, $5, $6,
			        ROW($7::inet, NULL::macaddr, $6::timestamptz, $8::bigint)::evidence_origin)`,
			job, host, port, state, svc, at, ip, period)
	}
	t1 := time.Now().UTC().Add(-2 * time.Hour)
	t2 := time.Now().UTC().Add(-time.Hour)

	// Joined device runs ssh on both addresses (should count as 1 host under InventoryRead),
	// other runs ssh + http, memberA runs https, and a closed port on other is excluded.
	insertPort(j1, memberA, 22, "open", "ssh", t1)
	insertPort(j1, memberB, 22, "open", "ssh", t1)
	insertPort(j1, other, 22, "open", "ssh", t1)
	insertPort(j1, other, 80, "open", "http", t1)
	insertPort(j1, memberA, 443, "open", "https", t1)
	insertPort(j1, other, 8080, "open", "http-alt", t1)
	insertPort(j2, other, 8080, "closed", "http-alt", t2)

	require.NoError(t, hostRepo.JoinHosts(f.ctx, []uuid.UUID{memberA, memberB}))

	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	invCtx := v.Context(f.ctx)

	// 3 open service groups: ssh (2 devices, 3 ports), http (1 device), https (1 device).
	allGroups, allTotal, err := svcRepo.ListServices(invCtx, &ServiceListFilters{}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(3), allTotal)
	require.Len(t, allGroups, 3)
	assert.Equal(t, "ssh", allGroups[0].Service)
	assert.Equal(t, 2, allGroups[0].HostCount, "joined addresses count as one host")
	assert.Equal(t, 3, allGroups[0].PortCount)

	// Page-by-page matches full list and preserves total on every page.
	var paged []ServiceGroup
	for offset := 0; offset < int(allTotal); offset++ {
		page, total, err := svcRepo.ListServices(invCtx, &ServiceListFilters{}, offset, 1)
		require.NoError(t, err)
		assert.Equal(t, allTotal, total)
		require.Len(t, page, 1)
		paged = append(paged, page[0])
	}
	assert.Equal(t, allGroups, paged)

	// Page past end still returns exact total and non-nil empty slice.
	pastEnd, total, err := svcRepo.ListServices(invCtx, &ServiceListFilters{}, 50, 10)
	require.NoError(t, err)
	assert.NotNil(t, pastEnd)
	assert.Empty(t, pastEnd)
	assert.Equal(t, allTotal, total)

	// Empty filter result returns non-nil empty slice and total 0.
	empty, total, err := svcRepo.ListServices(invCtx, &ServiceListFilters{Service: "nonexistent"}, 0, 10)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
	assert.Zero(t, total)

	// SkipTotal skips count and returns total 0 with all matching rows.
	skipped, skipTotal, err := svcRepo.ListServices(invCtx, &ServiceListFilters{SkipTotal: true}, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, skipTotal)
	assert.Equal(t, allGroups, skipped)

	// ListServiceHosts: pagination, page past end, and empty result.
	sshHosts, sshTotal, err := svcRepo.ListServiceHosts(invCtx, &ServiceHostFilters{Service: "ssh"}, 0, 2)
	require.NoError(t, err)
	assert.Equal(t, int64(3), sshTotal)
	require.Len(t, sshHosts, 2)

	sshPastEnd, sshPastTotal, err := svcRepo.ListServiceHosts(invCtx, &ServiceHostFilters{Service: "ssh"}, 50, 10)
	require.NoError(t, err)
	assert.NotNil(t, sshPastEnd)
	assert.Empty(t, sshPastEnd)
	assert.Equal(t, int64(3), sshPastTotal)

	sshEmpty, sshEmptyTotal, err := svcRepo.ListServiceHosts(invCtx, &ServiceHostFilters{Service: "nonexistent"}, 0, 10)
	require.NoError(t, err)
	assert.NotNil(t, sshEmpty)
	assert.Empty(t, sshEmpty)
	assert.Zero(t, sshEmptyTotal)
}
