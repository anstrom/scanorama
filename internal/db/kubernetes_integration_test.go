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

func (f *retentionFixture) kubeHost(ip, name, mac string, ports ...int) uuid.UUID {
	f.t.Helper()
	id := f.host(ip)
	f.exec(`UPDATE hosts SET hostname=$2,mac_address=$3::macaddr WHERE id=$1`, id, name, mac)
	for _, port := range ports {
		f.listener(id, port, "open", time.Now())
	}
	return id
}

func (f *retentionFixture) kubeLeaf(id uuid.UUID, ip, own, api, key, name string, port int) {
	f.t.Helper()
	subject, issuer := "kube-apiserver", "kubernetes"
	if port == kubeletPort {
		subject = "system:node:" + name
	}
	cert := &Certificate{HostID: id, Port: port, Read: f.read(time.Now()), SubjectCN: &subject, Issuer: &issuer,
		Fingerprint: name, AuthorityKeyID: key, IPSANs: []net.IP{net.ParseIP(own), net.ParseIP(api)},
		SANs: []string{"kubernetes.default.svc", name}}
	requireHeld(f.t)(NewBannerRepository(f.db).UpsertCertificate(f.ctx, ip, cert))
}

func (f *retentionFixture) kubeCheck(id uuid.UUID, role, origin string, vip bool) {
	f.t.Helper()
	assert.Equal(f.t, 1, f.count(`SELECT count(*) FROM hosts WHERE id=$1 AND kubernetes_role=$2
		AND vip_origin=$3 AND is_vip=$4`, id, role, origin, vip), role)
}

func TestKubernetesFailover(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	r := NewHostRepository(f.db)
	const a, b = "02:00:00:00:00:01", "02:00:00:00:00:02"
	const ip, v, s, second = "192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4"
	n := f.kubeHost(ip, "alpha.example", a, 6443, 10250, 9100)
	api := f.kubeHost(v, "cluster.example", a, 6443, 10250)
	service := f.kubeHost(s, "app.example", a, 80, 443)
	f.kubeLeaf(n, ip, ip, v, "first", "alpha", 6443)
	f.kubeLeaf(api, v, ip, v, "first", "alpha", 6443)
	f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac,mac_source) VALUES($1,$2,'arp')`, service, b)
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now()))
	f.kubeCheck(n, controlPlane, "", false)
	f.kubeCheck(api, clusterAddress, vipDetected, true)
	f.kubeCheck(service, serviceAddress, vipDetected, true)
	assert.Zero(t, f.count("SELECT count(*) FROM host_mac_conflicts"))
	assert.Equal(t, 3, f.count(`SELECT count(*) FROM hosts
		WHERE device_type IN ('server','cluster_address','service_address')`))
	host, err := r.GetHost(f.ctx, n)
	require.NoError(t, err)
	assert.Equal(t, "kube-apiserver", host.Ports[0].Service)
	assert.Equal(t, "node-exporter", host.Ports[1].Service)
	assert.Equal(t, "kubelet", host.Ports[2].Service)
	_, total, err := NewServiceInventoryRepository(f.db).ListServices(f.ctx,
		&ServiceListFilters{Service: "node-exporter"}, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	node2 := f.kubeHost(second, "beta.example", b, 6443, 10250)
	f.kubeLeaf(node2, second, second, v, "first", "beta", 6443)
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now()))
	for _, address := range []string{v, s} {
		_, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
			IPAddress: address, MACAddress: b, Method: "arp", Status: "up",
		}, "192.0.2.0/24", nil, true)
		require.NoError(t, err)
	}
	assert.Zero(t, f.count("SELECT count(*) FROM host_mac_conflicts"))
	assert.Equal(t, 4, f.count("SELECT count(*) FROM hosts WHERE NOT ip_vacated"))
	assert.Equal(t, 2, f.count("SELECT count(*) FROM hosts WHERE is_vip AND mac_address=$1", b))
	members, err := NewIdentityRepository(f.db).KubernetesMembers(f.ctx, service)
	require.NoError(t, err)
	require.Len(t, members, 4)
	for _, m := range members {
		assert.Equal(t, m.ID == node2, m.Answers)
	}
	f.exec("DELETE FROM certificates")
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now()))
	f.kubeCheck(api, clusterAddress, vipDetected, true)
	f.kubeCheck(service, serviceAddress, vipDetected, true)
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now().Add(90*24*time.Hour)))
	f.kubeCheck(api, "", "", false)
	f.kubeCheck(service, "", "", false)
}

func TestKubernetesUserAndWorker(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	r := NewHostRepository(f.db)
	const mac = "02:00:00:00:00:11"
	const ip, v, w, s = "192.0.2.11", "192.0.2.12", "192.0.2.13", "192.0.2.14"
	n := f.kubeHost(ip, "alpha.example", mac, 6443, 10250)
	api := f.kubeHost(v, "cluster.example", mac, 6443)
	node := f.kubeHost(w, "worker.example", "02:00:00:00:00:12", 10250)
	service := f.kubeHost(s, "service.example", mac, 443)
	f.kubeLeaf(n, ip, ip, v, "first", "alpha", 6443)
	f.kubeLeaf(api, v, ip, v, "first", "alpha", 6443)
	f.kubeLeaf(node, w, w, w, "first", "worker", 10250)
	no, yes := false, true
	_, err := r.UpdateHost(f.ctx, api, UpdateHostInput{IsVIP: &no})
	require.NoError(t, err)
	_, err = r.UpdateHost(f.ctx, service, UpdateHostInput{IsVIP: &yes})
	require.NoError(t, err)
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now()))
	f.kubeCheck(api, "", vipUser, false)
	f.kubeCheck(service, serviceAddress, vipUser, true)
	f.kubeCheck(node, worker, "", false)
	assert.Equal(t, 3, f.count("SELECT count(*) FROM hosts WHERE kubernetes_group='ca:first'"))
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now().Add(90*24*time.Hour)))
	f.kubeCheck(service, "", vipUser, true)
	f.kubeCheck(api, "", vipUser, false)
	f.kubeCheck(node, "", "", false)
}

func TestKubernetesSharedDNSName(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	r := NewHostRepository(f.db)
	const ip, v, mac = "192.0.2.31", "192.0.2.34", "02:00:00:00:00:31"
	one := f.kubeHost(ip, "alpha.example", mac, 6443, 10250)
	api := f.kubeHost(v, "cluster.example", mac, 6443, 10250)
	for address, id := range map[string]uuid.UUID{ip: one, v: api} {
		f.kubeLeaf(id, address, ip, v, "first", "alpha", 6443)
	}
	f.exec("UPDATE certificates SET sans = array_append(sans, 'cluster.example')")
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now()))
	f.kubeCheck(one, "", "", false)
	f.kubeCheck(api, "", "", false)

	for _, node := range []struct{ ip, name, mac string }{
		{"192.0.2.32", "beta", "02:00:00:00:00:32"},
		{"192.0.2.33", "gamma", "02:00:00:00:00:33"},
	} {
		id := f.kubeHost(node.ip, node.name+".example", node.mac, 6443, 10250)
		f.kubeLeaf(id, node.ip, node.ip, v, "first", node.name, 6443)
		f.exec("UPDATE certificates SET sans = array_append(sans, 'cluster.example') WHERE host_id=$1", id)
	}
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now()))
	f.kubeCheck(api, clusterAddress, vipDetected, true)
	f.kubeCheck(one, controlPlane, "", false)
	assert.Equal(t, 3, f.count(`SELECT count(*) FROM hosts
		WHERE kubernetes_role='control_plane' AND kubernetes_group='ca:first'`))
}

// One control node and its floating address, with no names to tell them apart.
func TestKubernetesSingleNode(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	r := NewHostRepository(f.db)
	const v, ip, mac = "192.0.2.41", "192.0.2.42", "02:00:00:00:00:41"
	api := f.kubeHost(v, "", mac, 6443, 10250, 50000)
	node := f.kubeHost(ip, "", mac, 6443, 10250, 50000)
	f.kubeLeaf(api, v, ip, v, "first", "alpha", 6443)
	f.kubeLeaf(node, ip, ip, v, "first", "alpha", 6443)
	refresh := func() { require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now())) }
	refresh()
	f.kubeCheck(node, "", "", false)
	f.kubeCheck(api, "", "", false)

	f.listener(node, 4240, "open", time.Now().Add(-90*24*time.Hour))
	refresh()
	f.kubeCheck(node, "", "", false)

	f.listener(node, 4240, "open", time.Now())
	refresh()
	f.kubeCheck(node, controlPlane, "", false)
	f.kubeCheck(api, clusterAddress, vipDetected, true)
	assert.Equal(t, 2, f.count("SELECT count(*) FROM hosts WHERE kubernetes_group='ca:first'"))

	f.listener(node, 4240, "closed", time.Now())
	refresh()
	f.kubeCheck(node, controlPlane, "", false)
	f.kubeCheck(api, clusterAddress, vipDetected, true)

	no := false
	_, err := r.UpdateHost(f.ctx, api, UpdateHostInput{IsVIP: &no})
	require.NoError(t, err)
	f.listener(node, 4240, "open", time.Now())
	refresh()
	f.kubeCheck(node, controlPlane, "", false)
	f.kubeCheck(api, "", vipUser, false)
}

// Scans can reach the addresses in any order. Later evidence corrects a first
// answer, also where Cilium listens on every address.
func TestKubernetesSingleNodeCorrection(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	r := NewHostRepository(f.db)
	const v, ip, mac = "192.0.2.43", "192.0.2.44", "02:00:00:00:00:43"
	api := f.kubeHost(v, "", mac, 6443, 10250, 4240)
	node := f.kubeHost(ip, "", mac, 6443, 10250)
	f.kubeLeaf(api, v, ip, v, "first", "alpha", 6443)
	f.kubeLeaf(node, ip, ip, v, "first", "alpha", 6443)
	refresh := func() { require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now())) }
	refresh()
	f.kubeCheck(api, controlPlane, "", false)
	f.kubeCheck(node, clusterAddress, vipDetected, true)

	f.listener(node, 4240, "open", time.Now())
	refresh()
	assert.Zero(t, f.count("SELECT count(*) FROM hosts WHERE kubernetes_role<>'' OR is_vip"), "both answer")

	f.listener(api, 4240, "closed", time.Now())
	refresh()
	f.kubeCheck(node, controlPlane, "", false)
	f.kubeCheck(api, clusterAddress, vipDetected, true)

	f.exec("DELETE FROM certificates WHERE host_id=$1", api)
	f.listener(api, 4240, "open", time.Now())
	refresh()
	f.kubeCheck(api, clusterAddress, vipDetected, true)
}

func TestClusterHealthPortScanned(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	assert.Equal(t, 5, f.count(`SELECT count(*) FROM scan_profiles
		WHERE built_in AND ports ~ '^T:[0-9,-]*,4240,.*,U:'`))
}

func TestKubernetesSharedAddress(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	r := NewHostRepository(f.db)
	const mac = "02:00:00:00:00:21"
	const a, b, c, v = "192.0.2.21", "192.0.2.22", "192.0.2.23", "192.0.2.24"
	n1 := f.kubeHost(a, "alpha.example", mac, 6443)
	n2 := f.kubeHost(b, "beta.example", "02:00:00:00:00:22", 6443)
	n3 := f.kubeHost(c, "gamma.example", "02:00:00:00:00:23", 6443)
	api := f.kubeHost(v, "cluster.example", mac, 6443)
	f.kubeLeaf(n1, a, a, v, "first", "alpha", 6443)
	f.kubeLeaf(n2, b, b, v, "first", "beta", 6443)
	f.kubeLeaf(n3, c, c, c, "second", "gamma", 6443)
	router := f.kubeHost("198.51.100.1", "router.example", "02:00:00:00:00:24", 443)
	other := f.kubeHost("192.0.2.25", "router.example", "02:00:00:00:00:24", 80)
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now()))
	f.kubeCheck(api, clusterAddress, vipDetected, true)
	f.kubeCheck(router, "", "", false)
	f.kubeCheck(other, "", "", false)
	assert.Equal(t, 3, f.count("SELECT count(*) FROM hosts WHERE kubernetes_group='ca:first'"))
	assert.Equal(t, 1, f.count("SELECT count(*) FROM hosts WHERE kubernetes_group='ca:second'"))
}

// Talos names need proof that the node runs Talos. A service recognized on the
// port itself stays.
func TestClusterPortNames(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	r := NewHostRepository(f.db)
	const mac = "02:00:00:00:00:21"
	const nodeIP, vipIP, otherIP, plainIP = "192.0.2.21", "192.0.2.22", "192.0.2.23", "192.0.2.24"
	listeners := []int{4240, 4244, 6443, 10250, 50000, 50001}
	node := f.kubeHost(nodeIP, "alpha.example", mac, listeners...)
	vip := f.kubeHost(vipIP, "cluster.example", mac, listeners...)
	other := f.kubeHost(otherIP, "beta.example", "02:00:00:00:00:23", listeners...)
	plain := f.kubeHost(plainIP, "plain.example", "02:00:00:00:00:24", 4244, 50000, 50001)
	f.exec(`UPDATE port_scans SET service_name=CASE port WHEN 50000 THEN 'ibm-db2' WHEN 50001 THEN ''
		ELSE 'vrml-multi-use' END`)
	talos := func(id uuid.UUID, ip string) {
		cert := &Certificate{HostID: id, Port: 50000, Read: f.read(time.Now()), Fingerprint: "talos",
			SANs: []string{"alpha", "talos", "talos.default"}}
		requireHeld(t)(NewBannerRepository(f.db).UpsertCertificate(f.ctx, ip, cert))
	}
	f.kubeLeaf(node, nodeIP, nodeIP, vipIP, "first", "alpha", 6443)
	f.kubeLeaf(vip, vipIP, nodeIP, vipIP, "first", "alpha", 6443)
	f.kubeLeaf(other, otherIP, otherIP, vipIP, "first", "beta", 6443)
	talos(node, nodeIP)
	talos(vip, vipIP)
	talos(plain, plainIP)
	refresh := func() { require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now())) }
	refresh()
	names := func(id uuid.UUID) map[int]string {
		t.Helper()
		host, err := r.GetHost(f.ctx, id)
		require.NoError(t, err)
		out := make(map[int]string)
		for _, p := range host.Ports {
			out[p.Port] = p.Service
		}
		return out
	}
	want := map[int]string{4240: "cilium-health", 4244: "hubble-peer", 6443: "kube-apiserver", 10250: "kubelet",
		50000: "talos-apid", 50001: "talos-trustd"}
	assert.Equal(t, want, names(node))
	assert.Equal(t, want, names(vip), "a cluster address answers for its node")
	unproven := map[int]string{4240: "cilium-health", 4244: "hubble-peer", 6443: "kube-apiserver", 10250: "kubelet",
		50000: "ibm-db2", 50001: ""}
	assert.Equal(t, unproven, names(other))
	assert.Equal(t, map[int]string{4244: "vrml-multi-use", 50000: "ibm-db2", 50001: ""}, names(plain),
		"not part of a cluster")

	v, err := NewIdentityRepository(f.db).BeginInventory(f.ctx)
	require.NoError(t, err)
	defer v.Close()
	row := &Host{ID: node}
	require.NoError(t, v.AddressServices(v.Context(f.ctx), []*Host{row}, true))
	listed := make(map[int]string)
	for _, p := range row.Ports {
		listed[p.Port] = p.Service
	}
	assert.Equal(t, want, listed, "the host list and exports")
	v.Close()
	identified := func(id uuid.UUID) int {
		t.Helper()
		details, err := r.HostCoverageDetails(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		require.Len(t, details, 1)
		return details[0].IdentifiedPorts
	}
	assert.Equal(t, 6, identified(node))
	assert.Equal(t, 4, identified(other), "the Talos ports are open questions")
	assert.Zero(t, identified(plain))

	// Lists and filters use the same names.
	services := NewServiceInventoryRepository(f.db)
	for name, count := range map[string]int64{"talos-apid": 2, "talos-trustd": 2, "hubble-peer": 3} {
		rows, _, err := services.ListServices(f.ctx, &ServiceListFilters{Service: name}, 0, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1, name)
		_, total, err := r.ListHosts(f.ctx, &HostFilters{Expr: &FilterExpr{
			Field: "service", Cmp: "is", Value: name}}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, count, total, name)
	}

	f.exec("UPDATE hosts SET os_source='manual', os_name='Talos Linux', os_family='Linux' WHERE id=$1", other)
	refresh()
	assert.Equal(t, want, names(other), "the operator named the OS")
	f.exec("UPDATE hosts SET os_source=NULL, os_name=NULL, os_family=NULL WHERE id=$1", other)
	refresh()
	assert.Equal(t, unproven, names(other))

	f.exec("UPDATE port_scans SET service_name='http', service_product='Golang net/http server' WHERE port=4240")
	f.exec("UPDATE port_scans SET service_name='postgresql', service_product='PostgreSQL DB' WHERE port=4244")
	got := names(node)
	assert.Equal(t, "cilium-health", got[4240], "a transport is not a service")
	assert.Equal(t, "postgresql", got[4244])

	f.exec("UPDATE port_scans SET service_name='http', service_product='Jetty' WHERE port=50000")
	f.exec("UPDATE port_scans SET service_name='db2', service_product='IBM DB2' WHERE port=50001")
	got = names(node)
	assert.Equal(t, "talos-apid", got[50000])
	assert.Equal(t, "db2", got[50001])

	// A banner counts like nmap's own recognition, unless it is only a guess.
	f.exec("UPDATE port_scans SET service_name='vrml-multi-use', service_product='' WHERE port IN (4240, 4244)")
	f.exec(`INSERT INTO port_banners(host_id,port,protocol,service,service_guessed,origin)
		SELECT id,p,'tcp',s,guessed,ROW(ip_address,mac_address,now(),address_period(ip_address))::evidence_origin
		FROM hosts, (VALUES (4240,'ssh',true),(4244,'ssh',false)) b(p,s,guessed) WHERE id=$1`, node)
	got = names(node)
	assert.Equal(t, "cilium-health", got[4240], "a guess")
	assert.NotEqual(t, "hubble-peer", got[4244])
	rows, _, err := services.ListServices(f.ctx, &ServiceListFilters{Service: "hubble-peer"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 2, rows[0].HostCount)

	platforms := func() int { return f.count("SELECT count(*) FROM hosts WHERE kubernetes_platform<>''") }
	require.Equal(t, 2, platforms())
	f.listener(node, 50000, "closed", time.Now())
	f.listener(vip, 50000, "closed", time.Now())
	refresh()
	assert.Zero(t, platforms(), "the certificate's port has closed")
	assert.Equal(t, 1, f.count("SELECT count(*) FROM hosts WHERE id=$1 AND kubernetes_role='control_plane'", node))
}

// A shared address keeps its role for a while after its node is gone, but not
// a platform nothing shows any more. Leaving the cluster clears both.
func TestClusterPlatformEnds(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	r := NewHostRepository(f.db)
	id := f.kubeHost("192.0.2.31", "cluster.example", "02:00:00:00:00:31", 6443, 50000)
	f.exec(`UPDATE hosts SET kubernetes_role='cluster_address', kubernetes_group='ca:first', kubernetes_seen_at=now(),
		kubernetes_platform='talos-linux', is_vip=true, vip_origin='detected' WHERE id=$1`, id)
	f.exec("UPDATE hosts SET os_source='manual', os_name='Debian', os_family='Linux' WHERE id=$1", id)
	f.kubeLeaf(id, "192.0.2.31", "192.0.2.31", "192.0.2.31", "", "old", 10250)
	require.NoError(t, r.RefreshKubernetes(f.ctx, time.Now()))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM hosts WHERE id=$1 AND kubernetes_platform=''`, id))
}
