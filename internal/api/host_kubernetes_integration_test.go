//go:build integration

package api

import (
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestKubernetesAddressAcrossViews(t *testing.T) {
	a := newHostProductAPI(t)
	const ip, api, service = "192.0.2.11", "192.0.2.12", "192.0.2.13"
	node, vip, app := a.addHost(t, ip), a.addHost(t, api), a.addHost(t, service)
	a.exec(t, `UPDATE hosts SET mac_address='02:00:00:00:00:11',os_family='Linux',vendor='Example'`)
	a.exec(t, `UPDATE hosts SET hostname='alpha.example' WHERE id=$1`, node)
	a.exec(t, `UPDATE hosts SET hostname='cluster.example' WHERE id=$1`, vip)
	for address, id := range map[string]uuid.UUID{ip: node, api: vip} {
		a.observeCertificate(t, address, &db.Certificate{
			HostID: id, Port: 6443, SANs: []string{"kubernetes.default.svc", "alpha"},
			IPSANs: []net.IP{net.ParseIP(ip), net.ParseIP(api)}, Fingerprint: "leaf", AuthorityKeyID: "one",
		})
	}
	a.addPort(t, app, "open", "", "", time.Now())
	require.NoError(t, db.NewHostRepository(a.database).RefreshKubernetes(t.Context(), time.Now()))
	zones := db.NewDNSZoneRepository(a.database)
	zone, err := zones.Create(t.Context(), db.DNSZoneInput{
		Name: "services", ZoneName: "example", Provider: db.DNSZoneProviderAXFR,
		Config: db.DNSZoneConfig{Server: "127.0.0.1:53"}, Enabled: true, SyncIntervalMinutes: 60,
	})
	require.NoError(t, err)
	const wildcard = "*.k8s.example"
	const filter = "?device_type=service_address"
	for _, tc := range []struct {
		names []string
		want  string
	}{
		{[]string{wildcard}, wildcard},
		{[]string{"a.k8s.example", "b.k8s.example", wildcard}, wildcard},
		{[]string{"a.k8s.example", "b.k8s.example"}, "k8s.example"},
	} {
		records := make([]db.DNSZoneRecordInput, 0, len(tc.names))
		for _, name := range tc.names {
			records = append(records, db.DNSZoneRecordInput{
				FQDN: name, RecordType: "A", Value: service, ResolvedIP: service})
		}
		_, err = zones.ReplaceZoneRecords(t.Context(), zone.ID, zone.ConfigVersion, nil, records)
		require.NoError(t, err)
		detail := a.requestProductJSON(t, http.MethodGet, "/hosts/"+app.String(), nil)
		assert.Equal(t, tc.want, detail["display_name"])
		assert.Len(t, detail["name_candidates"], len(tc.names))
		assert.Equal(t, "unidentified", hardwareAnswer(detail)["state"])
		assert.Empty(t, detail["os_family"])
		assert.NotContains(t, detail, "os_applicability")
		assert.NotContains(t, detail, "os_detected")
		cluster := detail["kubernetes"].(map[string]any)
		assert.Equal(t, "cluster.example", cluster["name"])
		assert.Equal(t, node.String(), cluster["answering_node"].(map[string]any)["id"])
		list := a.requestProductJSON(t, http.MethodGet, "/hosts"+filter, nil)["data"].([]any)
		require.Len(t, list, 1)
		assert.Equal(t, tc.want, list[0].(map[string]any)["display_name"])
		var rows []map[string]any
		w := a.serve(http.MethodGet, "/hosts/export"+filter+"&format=json", identityTestKey, nil)
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
		require.Len(t, rows, 1)
		assert.Equal(t, tc.want, rows[0]["display_name"])
		assert.Equal(t, "service_address", rows[0]["device_type"])
		assert.Empty(t, rows[0]["os"])
	}
	count := a.requestProductJSON(t, http.MethodGet, "/hosts/coverage"+filter, nil)
	assert.Equal(t, float64(1), count["total"])
	assert.Zero(t, count["os_general"])
	assert.Zero(t, count["os_undetermined"])
	assert.Zero(t, count["missing"].(map[string]any)["os"])
	assert.Equal(t, float64(0), count["missing"].(map[string]any)["device_type"])
}
