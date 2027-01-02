//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceReports(t *testing.T) {
	f := newMergeFixture(t)
	a, b, c := f.host("192.0.2.1"), f.host("192.0.2.2"), f.host("192.0.2.3")
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{a, b}))
	banner := func(id uuid.UUID, port int, service, server string) {
		f.exec(`INSERT INTO port_banners(host_id,port,service,service_guessed,http_response_headers,http_title,origin)
 SELECT h.id,$2,$3,false,jsonb_build_object('Server',$4::text),'Sample',
 ROW(h.ip_address,NULL,now()-interval '2 hours',p.period)::evidence_origin
 FROM hosts h JOIN address_periods p USING(ip_address) WHERE h.id=$1`, id, port, service, server)
	}
	banner(a, 80, "http", "nginx/1.20")
	banner(a, 443, "https", "nginx/1.9")
	banner(b, 8080, "http-proxy", "nginx/1.20")
	banner(c, 443, "https", "nginx/1.21")
	banner(c, 80, "http", "nginx")
	banner(c, 8081, "http", "Closed/3")
	banner(c, 8082, "http", "Moved/4")
	f.port(f.job("completed", 1, "closed"), c, 8081, "closed", "")
	f.exec(`UPDATE port_banners SET origin.period=(origin).period+1 WHERE port=8082`)
	f.exec(`INSERT INTO port_banners(host_id,port,service,service_guessed,raw_banner,origin)
 SELECT h.id,22,'ssh',false,'SSH-2.0-OpenSSH_9.1 SampleOS',
 ROW(h.ip_address,NULL,now(),p.period)::evidence_origin FROM hosts h JOIN address_periods p USING(ip_address)`)
	f.exec(`INSERT INTO certificates(host_id,port,subject_cn,fingerprint,not_after,origin)
 SELECT h.id,443,'site.example.test','sample',now()+interval '30 days',
 ROW(h.ip_address,NULL,now(),p.period)::evidence_origin FROM hosts h JOIN address_periods p USING(ip_address)`)
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	repo := NewServiceInventoryRepository(f.db)
	list := func(filter ReportFilters, offset int, total int64) []ReportGroup {
		g, n, err := repo.ListReport(ctx, filter, offset, 25)
		require.NoError(t, err)
		assert.Equal(t, total, n)
		return g
	}
	devices := func(g ReportGroup, kind string) []ReportDevice {
		d, n, err := repo.ListReportDevices(ctx, kind, g.Key, 0, 25)
		require.NoError(t, err)
		assert.EqualValues(t, g.HostCount, n)
		return d
	}
	web := ReportFilters{Kind: ReportWeb, SortBy: "version", SortOrder: "desc"}
	g := list(web, 0, 1)
	require.Len(t, g, 1)
	assert.Equal(t, []string{"1.21", "1.20", "1.9"}, g[0].Versions)
	d := devices(g[0], ReportWeb)
	require.Len(t, d, 2)
	require.Len(t, d[0].Endpoints, 3)
	assert.Equal(t, "1.9", d[0].Endpoints[1].Version)
	assert.Empty(t, d[1].Endpoints[0].Version)
	assert.Equal(t, []ReportGroup{}, list(web, 100, 1))
	web.Search = "1.9"
	assert.Equal(t, g, list(web, 0, 1))
	cert := list(ReportFilters{Kind: ReportCertificates}, 0, 1)
	require.Len(t, cert, 1)
	assert.Len(t, devices(cert[0], ReportCertificates), 2)
	one, n, err := repo.ListReportDevices(ctx, ReportCertificates, cert[0].Key, 1, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.Len(t, one, 1)
	assert.Empty(t, devices(ReportGroup{Key: "gone"}, ReportWeb))
	ssh := list(ReportFilters{Kind: ReportSSH}, 0, 1)
	require.Len(t, ssh, 1)
	assert.Contains(t, devices(ssh[0], ReportSSH)[0].Endpoints[0].Announcement, "SampleOS")
	hosts, err := v.Identities(ctx, []uuid.UUID{a})
	require.NoError(t, err)
	require.NotEmpty(t, hosts[a].Software)
	for _, answer := range hosts[a].Software {
		require.NotNil(t, answer.Shown)
		if answer.Scope.Port == 22 {
			assert.Equal(t, answer.Shown.Label, ssh[0].Name)
		} else {
			assert.Equal(t, answer.Shown.Label, g[0].Name)
		}
	}
}

func TestReportDisplayAnswers(t *testing.T) {
	for _, kind := range []string{"operator", "rejected", "virtual", "cluster", "unrecognized"} {
		t.Run(kind, func(t *testing.T) {
			f := newMigratedRetentionFixture(t)
			const ip = "192.0.2.10"
			id := f.host(ip)
			server := `Example\tWidget/1<bad>`
			if kind == "cluster" || kind == "rejected" {
				server = "nginx/1.20"
			}
			if kind == "cluster" {
				f.exec("UPDATE hosts SET kubernetes_role='cluster_address' WHERE id=$1", id)
			}
			f.grabProduct(id, ip, time.Now().Add(-time.Hour), PortBanner{Port: 443,
				HTTPResponseHeaders: JSONB(`{"Server":"` + server + `"}`)})
			choice := softwareChoice(ip, "Sample", 443)
			switch kind {
			case "operator":
				f.choose(id, choice)
			case "virtual":
				choice.Scope.VirtualHost = "site.example.test"
				f.choose(id, choice)
			case "rejected":
				choice.Action, choice.Target = identity.ActionReject, identity.Target{ProductID: "nginx"}
				f.choose(id, choice)
			}
			v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
			require.NoError(t, err)
			defer v.Close()
			ctx := v.Context(f.ctx)
			hosts, err := v.Identities(ctx, []uuid.UUID{id})
			require.NoError(t, err)
			answers := hosts[id].Software
			repo := NewServiceInventoryRepository(f.db)
			groups, _, err := repo.ListReport(ctx, ReportFilters{Kind: ReportWeb}, 0, 25)
			require.NoError(t, err)
			require.Len(t, groups, 1)
			g := groups[0]
			if kind == "operator" || kind == "cluster" {
				require.Len(t, answers, 1)
				require.NotNil(t, answers[0].Shown)
				assert.Equal(t, answers[0].Shown.Label, g.Name)
				return
			}
			assert.Empty(t, g.Name)
			assert.Equal(t, []string{}, g.Versions)
			switch kind {
			case "rejected":
				require.Len(t, answers, 1)
				assert.Nil(t, answers[0].Shown)
			case "virtual":
				require.Len(t, answers, 1)
				assert.NotEmpty(t, answers[0].Scope.VirtualHost)
			default:
				assert.Empty(t, answers)
				d, _, err := repo.ListReportDevices(ctx, ReportWeb, g.Key, 0, 25)
				require.NoError(t, err)
				assert.Equal(t, "ExampleWidget/1<bad>", d[0].Endpoints[0].Announcement)
			}
		})
	}
}

func TestReportMissingFingerprints(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	f.host("192.0.2.31")
	f.exec(`INSERT INTO certificates(host_id,port,subject_cn,sans,issuer,key_type,origin)
 SELECT h.id,x.port,'site.example.test',ARRAY(SELECT 'a'||i||'.test' FROM generate_series(1,3000)i),
 'Example',x.kind,ROW(h.ip_address,NULL,now(),p.period)::evidence_origin
 FROM hosts h JOIN address_periods p USING(ip_address) CROSS JOIN (VALUES (443,'RSA'),(8443,'ECDSA')) x(port,kind)`)
	repo := NewServiceInventoryRepository(f.db)
	list := func() []ReportGroup {
		v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
		require.NoError(t, err)
		defer v.Close()
		groups, _, err := repo.ListReport(v.Context(f.ctx),
			ReportFilters{Kind: ReportCertificates, Search: "a999.test"}, 0, 25)
		require.NoError(t, err)
		require.Len(t, groups, 1)
		return groups
	}
	devices := func(key string) int64 {
		v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
		require.NoError(t, err)
		defer v.Close()
		_, total, err := repo.ListReportDevices(v.Context(f.ctx), ReportCertificates, key, 0, 25)
		require.NoError(t, err)
		return total
	}
	groups := list()
	assert.Equal(t, []int64{443, 8443}, groups[0].Ports)
	assert.Equal(t, 3000, groups[0].OtherNames)
	assert.NotContains(t, groups[0].Name, "a999.test")

	f.exec(`UPDATE certificates c SET origin=ROW(h.ip_address,NULL,now(),p.period)::evidence_origin
 FROM hosts h JOIN address_periods p USING(ip_address) WHERE h.id=c.host_id`)
	assert.Equal(t, groups, list(), "a rescan of the same certificates must keep their rows")
	assert.EqualValues(t, 1, devices(groups[0].Key))

	f.exec(`UPDATE certificates SET not_after=now()+interval '90 days'`)
	assert.Zero(t, devices(groups[0].Key), "a replaced certificate must not appear in the old row")
}

func TestReportRedirects(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.45"
	id := f.host(ip)
	for _, port := range []int{80, 81, 82, 83, 84, 85, 443} {
		f.grabProduct(id, ip, time.Now().Add(-time.Hour), PortBanner{Port: port, Service: strPtr("http"),
			HTTPResponseHeaders: JSONB(`{"Server":"nginx/1.26.3",
 "Location":"https://user:pass@site.example/path?token=hidden"}`)})
	}
	f.exec(`UPDATE port_banners SET
 http_status_code=CASE WHEN port=80 THEN 301 WHEN port IN (82,443) THEN 200 ELSE 302 END,
 http_redirect=CASE WHEN port IN (82,83,84) THEN 'https://other.example/?secret=1' WHEN port=85 THEN '/login' END`)
	f.exec(`UPDATE port_banners SET origin.period=(origin).period+1 WHERE port=83`)
	f.exec(`UPDATE port_banners SET origin.observed_at=now()-interval '40 days' WHERE port=84`)
	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	ctx := v.Context(f.ctx)
	repo := NewServiceInventoryRepository(f.db)
	groups, _, err := repo.ListReport(ctx, ReportFilters{Kind: ReportWeb, Search: "site.example/path"}, 0, 25)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	devices, _, err := repo.ListReportDevices(ctx, ReportWeb, groups[0].Key, 0, 25)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	endpoints := devices[0].Endpoints
	// A followed redirect (82) and one within the server (85) stay normal ports.
	require.Len(t, endpoints, 5)
	for i, port := range []int{82, 85, 443} {
		assert.Equal(t, port, endpoints[i].Port)
		assert.Empty(t, endpoints[i].Redirect)
		assert.Equal(t, "nginx/1.26.3", endpoints[i].Announcement)
	}
	for i, port := range []int{80, 81} {
		assert.Equal(t, port, endpoints[3+i].Port)
		assert.Equal(t, "https://site.example/path", endpoints[3+i].Redirect)
		assert.Empty(t, endpoints[3+i].Announcement)
	}
}

func TestCertificateReportGroupsWithoutFingerprint(t *testing.T) {
	f := newMergeFixture(t)
	first := f.host("192.0.2.25")
	second := f.host("192.0.2.26")
	now := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	expires := now.Add(-time.Hour)
	insert := func(id uuid.UUID, port int, fingerprint, issuer string, expiry time.Time) {
		f.exec(`INSERT INTO certificates(host_id,port,subject_cn,fingerprint,issuer,not_after,origin)
 SELECT h.id,$2,'sample.example',$3,$4,$5,
 ROW(h.ip_address,NULL,now(),p.period)::evidence_origin FROM hosts h JOIN address_periods p USING(ip_address)
 WHERE h.id=$1`, id, port, fingerprint, issuer, expiry)
	}
	insert(first, 443, "", "sample.example", expires)
	insert(first, 8443, "", "sample.example", expires)
	insert(second, 443, "", "sample.example", expires)
	insert(second, 8443, "", "Another Issuer", expires)
	insert(second, 9443, "", "sample.example", expires.Add(time.Hour*48))
	insert(first, 9443, "different", "sample.example", expires)
	insert(first, 10443, "boundary", "Sample CA", now)
	insert(first, 11443, "window", "Sample CA", now.Add(certificateExpiryWindow))
	insert(first, 12443, "later", "Sample CA", now.Add(certificateExpiryWindow+time.Microsecond))
	v := NewIdentityRepository(f.db).PrepareInventory(func() time.Time { return now })
	require.NoError(t, v.open(f.ctx))
	defer v.Close()
	ctx := v.Context(f.ctx)
	repo := NewServiceInventoryRepository(f.db)
	filters := ReportFilters{Kind: ReportCertificates}
	rows, total, counts, err := repo.ListCertificateReport(ctx, filters, 0, 25)
	require.NoError(t, err)
	require.EqualValues(t, 7, total)
	assert.Equal(t, CertificateReportCounts{All: 7, Expired: 4, Next30Days: 2, Hosts: 2}, counts)
	var grouped ReportGroup
	for _, row := range rows {
		if row.HostCount == 2 {
			grouped = row
		}
	}
	require.NotEmpty(t, grouped.Key)
	assert.Equal(t, []int64{443, 8443}, grouped.Ports)
	assert.Equal(t, "Itself", grouped.Issuer)
	assert.Equal(t, expires, rows[0].Expires.UTC())
	assert.Equal(t, now, rows[3].Expires.UTC())
	devices, n, err := repo.ListReportDevices(ctx, ReportCertificates, grouped.Key, 0, 25)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	require.Len(t, devices, 2)
	assert.Len(t, devices[0].Endpoints, 2)
	assert.Equal(t, first, devices[0].Endpoints[1].HostID)

	filters.Expiry = CertificatesNext30Days
	rows, total, filteredCounts, err := repo.ListCertificateReport(ctx, filters, 1, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 2, total)
	assert.Equal(t, counts, filteredCounts)
	assert.Equal(t, now.Add(certificateExpiryWindow), rows[0].Expires.UTC())
	rows, total, _, err = repo.ListCertificateReport(ctx, filters, 2, 1)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.EqualValues(t, 2, total)

	filters.Expiry, filters.Search = CertificatesExpired, "192.0.2.26"
	rows, total, _, err = repo.ListCertificateReport(ctx, filters, 0, 25)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	require.Len(t, rows, 2)
	assert.Contains(t, []string{rows[0].Key, rows[1].Key}, grouped.Key)
}

func TestCertificateReportSearchesJoinedHostNames(t *testing.T) {
	f := newMergeFixture(t)
	serving := f.host("192.0.2.35")
	peer := f.host("192.0.2.36")
	require.NoError(t, f.hosts.JoinHosts(f.ctx, []uuid.UUID{serving, peer}))
	f.exec(`INSERT INTO host_snmp_data(host_id,sys_name) VALUES ($1,'  Archive room  ')`, peer)
	f.exec(`UPDATE hosts SET vendor='Sample maker' WHERE id=$1`, peer)
	f.exec(`INSERT INTO certificates(host_id,port,subject_cn,fingerprint,issuer,not_after,origin)
 SELECT h.id,443,'files.example','fixture','Example CA',now()+interval '2 days',
 ROW(h.ip_address,NULL,now(),p.period)::evidence_origin FROM hosts h JOIN address_periods p USING(ip_address)
 WHERE h.id=$1`, serving)

	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	repo := NewServiceInventoryRepository(f.db)
	ctx := v.Context(f.ctx)
	for _, search := range []string{"archive room", "192.0.2.36", "192.0.2.35", "files.example", "Example CA"} {
		t.Run(search, func(t *testing.T) {
			rows, count, _, err := repo.ListCertificateReport(ctx, ReportFilters{Search: search}, 0, 25)
			require.NoError(t, err)
			require.EqualValues(t, 1, count)
			require.Len(t, rows, 1)
			assert.Equal(t, "files.example", rows[0].Name)
		})
	}
	rows, count, _, err := repo.ListCertificateReport(ctx, ReportFilters{Search: "Sample maker"}, 0, 25)
	require.NoError(t, err)
	assert.Zero(t, count)
	assert.Empty(t, rows)
}
