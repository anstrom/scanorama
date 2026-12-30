package db

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKubernetesRefreshRetries(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewHostRepository(db)
	fail := func(code pqerror.Code) {
		mock.ExpectBegin()
		mock.ExpectQuery("WITH certs").WillReturnError(&pq.Error{Code: code})
		mock.ExpectRollback()
	}
	for range 2 {
		fail(pqerror.TRSerializationFailure)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("WITH certs").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	require.NoError(t, repo.RefreshKubernetes(t.Context(), time.Now()))

	for range 3 {
		fail(pqerror.TRSerializationFailure)
	}
	err := repo.RefreshKubernetes(t.Context(), time.Now())
	require.NotNil(t, pq.As(err))
	assert.Equal(t, pqerror.TRSerializationFailure, pq.As(err).Code)

	fail(pqerror.UndefinedTable)
	err = repo.RefreshKubernetes(t.Context(), time.Now())
	require.NotNil(t, pq.As(err))
	assert.Equal(t, pqerror.UndefinedTable, pq.As(err).Code)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, repo.RefreshKubernetes(ctx, time.Now()), context.Canceled)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestKubernetesWorkerNeedsEvidence(t *testing.T) {
	const ip = "192.0.2.90"
	host := &kubeHost{ip: ip, kubelet: true, agent: kubeCert{ips: []string{ip}, key: "ordinary"}}
	hosts := kubeInventory{ip: host}
	assert.Empty(t, hosts.detect(), "ordinary certificate on 10250")
	host.proxy = true
	assert.Equal(t, worker, hosts.detect()[ip].role)
	host.proxy = false
	host.agent.subject = "system:node:alpha"
	assert.Equal(t, worker, hosts.detect()[ip].role)
	host.conflict = true
	assert.Empty(t, hosts.detect())
}

func TestKubernetesHealthPort(t *testing.T) {
	const a, b = "192.0.2.1", "192.0.2.2"
	for name, tt := range map[string]struct {
		first, second         bool
		name                  string
		firstRole, secondRole string
	}{
		"first":   {first: true, firstRole: controlPlane, secondRole: clusterAddress},
		"second":  {second: true, firstRole: clusterAddress, secondRole: controlPlane},
		"neither": {},
		"both":    {first: true, second: true},
		"both and a name": {first: true, second: true, name: "alpha",
			firstRole: controlPlane, secondRole: clusterAddress},
		"port over a name": {second: true, name: "alpha", firstRole: clusterAddress, secondRole: controlPlane},
	} {
		t.Run(name, func(t *testing.T) {
			cert := kubeCert{key: "one", fingerprint: "leaf", ips: []string{a, b}, at: time.Now(),
				names: []string{"kubernetes.default.svc", "alpha"}}
			host := func(ip string, health bool) *kubeHost {
				return &kubeHost{ip: ip, mac: "a", up: true, nodePorts: true, kubelet: true, health: health, api: cert}
			}
			hosts := kubeInventory{a: host(a, tt.first), b: host(b, tt.second)}
			hosts[a].names = []string{tt.name}
			found := hosts.detect()
			assert.Equal(t, tt.firstRole, found[a].role)
			assert.Equal(t, tt.secondRole, found[b].role)
			assert.Equal(t, found[a].group, found[b].group)
		})
	}
}

// Several servers can share one certificate. Another machine's missing port
// says nothing about its address.
func TestKubernetesHealthPortOtherMachines(t *testing.T) {
	const a, b, v = "192.0.2.1", "192.0.2.2", "192.0.2.3"
	cert := kubeCert{key: "one", fingerprint: "leaf", ips: []string{a, b, v}, at: time.Now(),
		names: []string{"kubernetes.default.svc", "alpha", "beta"}}
	hosts := kubeInventory{
		a: {ip: a, mac: "a", up: true, kubelet: true, health: true, api: cert, names: []string{"alpha"}},
		b: {ip: b, mac: "b", up: true, kubelet: true, api: cert, names: []string{"beta"}},
		v: {ip: v, mac: "a", up: true, kubelet: true, api: cert},
	}
	assert.Empty(t, hosts.detect())
	delete(hosts, v)
	hosts[b].names = nil
	hosts[a].names = nil
	hosts[a].mac, hosts[b].mac = "", ""
	assert.Empty(t, hosts.detect(), "unknown MAC addresses")
}

func TestKubernetesInventory(t *testing.T) {
	const n = "192.0.2.1"
	const v = "192.0.2.2"
	const s = "192.0.2.3"
	now := time.Now()
	cert := kubeCert{key: "one", fingerprint: "leaf", ips: []string{n, v}, at: now,
		names: []string{"kubernetes.default.svc", "alpha"}}
	hosts := kubeInventory{
		n: {ip: n, mac: "a", up: true, nodePorts: true, openAt: now},
		v: {ip: v, mac: "a", up: true, nodePorts: true, openAt: now},
		s: {ip: s, mac: "a", up: true, openAt: now},
	}
	assert.Empty(t, hosts.detect(), "ordinary multihomed host")
	hosts[n].api = cert
	assert.Empty(t, hosts.detect(), "an unnamed API listener alone could be the floating address")
	hosts[v].api = cert
	assert.Empty(t, hosts.detect(), "one certificate on two indistinguishable endpoints")
	hosts[n].names = []string{"alpha.example"}
	result := hosts.detect()
	assert.Equal(t, controlPlane, result[n].role)
	assert.Equal(t, clusterAddress, result[v].role)
	assert.Equal(t, serviceAddress, result[s].role)
	hosts[s].nodePorts = true
	assert.Empty(t, hosts.detect()[s].role)
	hosts[s].nodePorts = false
	hosts[n].api.ips = append(hosts[n].api.ips, s)
	assert.Empty(t, hosts.detect()[s].role, "cannot label an address in the node certificate as a service")
	hosts[n].api = cert
	hosts[v].api = kubeCert{}
	assert.Empty(t, hosts.detect()[v].role, "one node listing the address is insufficient")
	const other = "192.0.2.4"
	hosts[other] = &kubeHost{ip: other, mac: "a", up: true, nodePorts: true,
		api: kubeCert{key: "two", fingerprint: "another",
			ips: []string{other, v}, names: cert.names, at: now}}
	result = hosts.detect()
	assert.NotEqual(t, result[n].group, result[other].group)
	assert.Empty(t, result[v].role, "different authorities")
	assert.Empty(t, result[s].role, "two possible owners")
	hosts[other].api.key = ""
	hosts[n].api.key = ""
	result = hosts.detect()
	assert.Equal(t, clusterAddress, result[v].role)
	assert.Equal(t, result[n].group, result[other].group)
	const extra = "192.0.2.5"
	hosts[extra] = &kubeHost{ip: extra}
	for _, ip := range []string{n, other} {
		hosts[ip].api.ips = append(hosts[ip].api.ips, extra)
	}
	result = hosts.detect()
	assert.Equal(t, clusterAddress, result[extra].role)
	assert.Equal(t, result[n].group, result[extra].group)
	assert.Equal(t, result[n].group, result[v].group)
}
