//go:build integration

package db

import (
	"github.com/anstrom/scanorama/internal/identity"
	"testing"
	"time"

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
	banner(a, 443, "https", "nginx/1.20")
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
	g := list(web, 0, 3)
	require.Len(t, g, 3)
	assert.Equal(t, "1.21", g[0].Version)
	assert.Equal(t, "1.20", g[1].Version)
	assert.Empty(t, g[2].Version)
	d := devices(g[1], ReportWeb)
	require.Len(t, d, 1)
	assert.Len(t, d[0].Endpoints, 3)
	assert.Equal(t, []ReportGroup{}, list(web, 100, 3))
	web.Search = "NGINX/1.21"
	assert.Equal(t, g[:1], list(web, 0, 1))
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
			assert.Equal(t, answer.Shown.Label, g[1].Name)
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
			assert.Empty(t, g.Version)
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
		require.Len(t, groups, 2)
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
	assert.NotEqual(t, groups[0].Key, groups[1].Key)
	assert.NotContains(t, groups[0].Name, "a999.test")

	f.exec(`UPDATE certificates c SET origin=ROW(h.ip_address,NULL,now(),p.period)::evidence_origin
 FROM hosts h JOIN address_periods p USING(ip_address) WHERE h.id=c.host_id`)
	assert.Equal(t, groups, list(), "a rescan of the same certificates must keep their rows")
	assert.EqualValues(t, 1, devices(groups[0].Key))

	f.exec(`UPDATE certificates SET not_after=now()+interval '90 days'`)
	assert.Zero(t, devices(groups[0].Key), "a replaced certificate must not appear in the old row")
}
