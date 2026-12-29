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
