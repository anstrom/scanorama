//go:build integration

package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/oui"
)

func newHostProductAPI(t *testing.T) *identityAPI {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	// Authenticated catalog routes require a private catalog work directory.
	cfg := createTestConfig()
	cfg.Daemon.WorkDir = t.TempDir()
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{identityTestKey}
	database := newScratchDatabase(t)
	srv, err := New(cfg, database)
	require.NoError(t, err)
	return &identityAPI{database: database, srv: srv}
}

func (a *identityAPI) requestProductJSON(t *testing.T, method, path string, body any) map[string]any {
	t.Helper()
	w := a.serve(method, path, identityTestKey, body)
	require.Equal(t, http.StatusOK, w.Code, "%s %s: %s", method, path, w.Body.String())
	var result map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&result))
	return result
}

func (a *identityAPI) reverseAnswer(t *testing.T, ip, name string) {
	t.Helper()
	cache := db.NewDNSCacheRepository(a.database)
	read, err := cache.BeginRead(t.Context())
	require.NoError(t, err)
	require.NoError(t, cache.Replace(t.Context(), &db.DNSCacheAnswer{
		Direction: "reverse", LookupKey: ip, StartedAt: read.ObservedAt, Snapshot: read.Snapshot,
		Values: []string{name}, TTLSeconds: 60,
	}))
}

func hardwareAnswer(host map[string]any) map[string]any {
	return host["identity"].(map[string]any)["hardware"].(map[string]any)
}

func (a *identityAPI) checkHardware(t *testing.T, id uuid.UUID) map[string]any {
	t.Helper()
	detail := a.requestProductJSON(t, http.MethodGet, "/hosts/"+id.String(), nil)
	assert.NotContains(t, detail, "products")
	assert.NotContains(t, detail, "device_suggestions_disabled")
	answer := hardwareAnswer(detail)
	for _, row := range a.requestProductJSON(t, http.MethodGet, "/hosts", nil)["data"].([]any) {
		host := row.(map[string]any)
		if host["id"] == id.String() {
			assert.Equal(t, answer, hardwareAnswer(host))
			return answer
		}
	}
	t.Fatal("host missing from list")
	return nil
}

func suggestionIDs(answer map[string]any) []string {
	ids := make([]string, 0, len(answer["suggestions"].([]any)))
	for _, suggestion := range answer["suggestions"].([]any) {
		id, _ := suggestion.(map[string]any)["product_id"].(string)
		ids = append(ids, id)
	}
	return ids
}

func TestHostModelDecisions(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.21"
	host := a.addHost(t, ip)
	a.addPort(t, host, "open", "GitLab", "17.8.2", time.Now())
	path := "/hosts/" + host.String()
	a.observeMDNSInfo(t, host, ip, db.MDNSInfo{Name: "Phantom108dB-TEST456.local"})
	const hint = "devialet-phantom-108-db"
	require.Equal(t, []string{hint}, suggestionIDs(a.checkHardware(t, host)))
	var live []string
	for _, tc := range []struct{ action, product, label, state string }{
		{"select", "apple-iphone", "", "accepted"},
		{"select", "devialet-phantom-i-108-db", "", "accepted"},
		{"select", "", "Unlisted speaker", "accepted"},
		{"unknown", "", "", "unknown"},
		{"revoke", "", "", "unidentified"},
	} {
		body := decisionBody(tc.action, tc.product, live...)
		if tc.label != "" {
			body["label"] = tc.label
		}
		body["reason"] = "From the speaker label"
		saved := a.requestProductJSON(t, http.MethodPost, path+"/identity/decisions", body)
		hardware := a.checkHardware(t, host)
		require.Equal(t, hardware, hardwareAnswer(saved))
		require.Equal(t, tc.state, hardware["state"])
		if tc.product != "" {
			assert.Equal(t, tc.product, hardware["product_id"])
		}
		if tc.label != "" {
			assert.Equal(t, tc.label, hardware["label"])
		}
		switch tc.action {
		case "unknown":
			assert.Equal(t, "hidden", hardware["suggestion_state"])
		case "revoke":
			assert.Equal(t, []string{hint}, suggestionIDs(hardware))
		}
		software := saved["identity"].(map[string]any)["software"].([]any)
		require.Len(t, software, 1)
		assert.Equal(t, "gitlab", software[0].(map[string]any)["product_id"])
		if tc.action != "revoke" {
			live = []string{hardware["decision_ids"].([]any)[0].(string)}
		}
	}
}

func TestHostProductInferredFromStoredNames(t *testing.T) {
	a := newHostProductAPI(t)
	const (
		speaker    = "pHaNtOm108dB-TEST123.example.test."
		router     = "Ubiquiti-UDM-Pro.example.test"
		switchName = "USW-Flex.example.test"
		hpHostname = "HPIABC123"
	)
	type certificateNames struct {
		commonName     string
		sans, verified []string
	}
	cases := []struct {
		name, ip, mdns, hostname, hostnameSource, dnsType, dnsName string
		deviceType, mdnsModel, accepted                            string
		cert                                                       *certificateNames
		want                                                       []string
	}{
		{
			name: "advertised mDNS model", ip: "192.0.2.52", mdnsModel: "USW-Flex",
			accepted: "ubiquiti-usw-flex",
		},
		{
			name: "mDNS name", ip: "192.0.2.30", mdns: "Phantom108dB-TEST456.local",
			want: []string{"devialet-phantom-108-db"},
		},
		{
			name: "PTR record", ip: "192.0.2.31", dnsType: "PTR", dnsName: speaker,
		},
		{
			name: "PTR hostname", ip: "192.0.2.32",
			hostname: speaker, hostnameSource: "ptr",
		},
		{
			// Nothing says when and at which address the name was read.
			name: "mDNS hostname", ip: "192.0.2.33", hostname: speaker, hostnameSource: "mdns",
		},
		{name: "manual hostname", ip: "192.0.2.34", hostname: speaker, hostnameSource: "manual"},
		{name: "DNS record other than PTR", ip: "192.0.2.35", dnsType: "CNAME", dnsName: speaker},
		{name: "different sound level", ip: "192.0.2.36", mdns: "Phantom98dB-TEST456.local"},
		{name: "domain contains model", ip: "192.0.2.37", mdns: "printer.Phantom108dB-TEST456.local"},
		{
			name: "another brand from mDNS", ip: "192.0.2.40", mdns: "UDM-Pro.local",
			want: []string{"ubiquiti-udm-pro"},
		},
		{
			name: "brand and model from PTR", ip: "192.0.2.41", dnsType: "PTR", dnsName: router,
		},
		{
			name: "verified certificate CN with unverified SAN", ip: "192.0.2.42",
			cert: &certificateNames{commonName: router, sans: []string{switchName}, verified: []string{router}},
			want: []string{"ubiquiti-udm-pro"},
		},
		{
			name: "verified certificate SAN with unverified CN", ip: "192.0.2.43",
			cert: &certificateNames{commonName: router, sans: []string{switchName}, verified: []string{switchName}},
			want: []string{"ubiquiti-usw-flex"},
		},
		{
			name: "unverified certificate names", ip: "192.0.2.44",
			cert: &certificateNames{commonName: router, sans: []string{switchName}, verified: []string{}},
		},
		{
			want: []string{"ubiquiti-udm-pro"}, name: "PTR cannot overrule mDNS and certificate", ip: "192.0.2.45",
			mdns: "UDM-Pro.local", dnsType: "PTR", dnsName: switchName,
			cert: &certificateNames{commonName: router, verified: []string{router}},
		},
		{
			name: "certificate and mDNS tie without a dated PTR", ip: "192.0.2.46",
			want: []string{"ubiquiti", "ubiquiti-usw-flex", "ubiquiti-udm-pro"},
			mdns: "UDM-Pro.local", dnsType: "PTR", dnsName: router,
			cert: &certificateNames{commonName: switchName, verified: []string{switchName}},
		},
		{
			name: "numbered Ubiquiti switch name", ip: "192.0.2.47", mdns: "USW-Flex-2.local",
			want: []string{"ubiquiti-usw-flex"},
		},
		{
			name: "HP printer from PTR hostname", ip: "192.0.2.48", deviceType: "printer",
			hostname: hpHostname, hostnameSource: "ptr",
			cert: &certificateNames{commonName: hpHostname, verified: []string{}},
		},
		{
			name: "HP name on a workstation", ip: "192.0.2.49", deviceType: "workstation",
			hostname: hpHostname, hostnameSource: "ptr",
		},
		{
			name: "HP name without a device type", ip: "192.0.2.50",
			hostname: hpHostname, hostnameSource: "ptr",
		},
		{
			name: "printer with unverified HP certificate name alone", ip: "192.0.2.51", deviceType: "printer",
			cert: &certificateNames{commonName: hpHostname, verified: []string{}},
		},
	}
	hosts := make([]uuid.UUID, len(cases))
	for i, tc := range cases {
		hosts[i] = a.addHost(t, tc.ip)
		a.exec(t, `UPDATE hosts
			SET hostname = NULLIF($2, ''), hostname_source = NULLIF($3, ''), device_type = NULLIF($4, '')
			WHERE id = $1`, hosts[i], tc.hostname, tc.hostnameSource, tc.deviceType)
		if tc.mdns != "" || tc.mdnsModel != "" {
			a.observeMDNSInfo(t, hosts[i], tc.ip, db.MDNSInfo{Name: tc.mdns, Model: tc.mdnsModel})
		}
		if tc.dnsType != "" {
			a.exec(t, `INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, $2, $3)`,
				hosts[i], tc.dnsType, tc.dnsName)
		}
		if tc.cert != nil {
			a.observeCertificate(t, tc.ip, &db.Certificate{
				HostID: hosts[i], Port: 443, SubjectCN: &tc.cert.commonName, SANs: tc.cert.sans,
			}, tc.cert.verified...)
		}
	}

	// The copy of a PTR record in host_dns_records has no reliable lookup time.
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer := a.checkHardware(t, hosts[i])
			assert.ElementsMatch(t, tc.want, suggestionIDs(answer))
			if len(tc.want) > 1 {
				assert.Equal(t, tc.want[0], suggestionIDs(answer)[0])
				assert.Equal(t, "unidentified", answer["state"])
			}
			if tc.accepted != "" {
				assert.Equal(t, "accepted", answer["state"])
				assert.Equal(t, tc.accepted, answer["product_id"])
			} else {
				assert.Nil(t, answer["product_id"])
			}
		})
	}
}

func TestHostProductCorporation(t *testing.T) {
	a := newHostProductAPI(t)
	id := a.addHost(t, "192.0.2.72")
	path := "/hosts/" + id.String()
	a.exec(t, `UPDATE hosts SET device_type='tv_media' WHERE id=$1`, id)
	issuer := "www.linkplay.com"
	a.observeCertificate(t, "192.0.2.72", &db.Certificate{HostID: id, Port: 443, Issuer: &issuer})
	detail := a.requestProductJSON(t, http.MethodGet, path, nil)
	assert.Equal(t, "Linkplay", detail["issuer_organization"])
	assert.Equal(t, []any{"WiiM"}, detail["related_brands"])
	assert.Equal(t, []string{"wiim"}, suggestionIDs(a.checkHardware(t, id)))
	a.exec(t, `UPDATE certificates SET issuer='Sound United' WHERE host_id=$1`, id)
	detail = a.requestProductJSON(t, http.MethodGet, path, nil)
	assert.Empty(t, suggestionIDs(hardwareAnswer(detail)))
	assert.Contains(t, detail["related_brands"], "Denon")
	assert.Contains(t, detail["related_brands"], "Marantz")
	a.observeMDNSInfo(t, id, "192.0.2.72", db.MDNSInfo{Name: "Denon-AVC-X4800H.local"})
	assert.Equal(t, "Sound United", detail["issuer_organization"])
	assert.Equal(t, []string{"denon-avc-x4800h"}, suggestionIDs(a.checkHardware(t, id)))
}

func TestHostProductIssuer(t *testing.T) {
	a := newHostProductAPI(t)
	id := a.addHost(t, "192.0.2.211")
	path := "/hosts/" + id.String()
	a.exec(t, `UPDATE hosts SET device_type='printer' WHERE id=$1`, id)
	name := "HPI123ABC"
	a.observeCertificate(t, "192.0.2.211", &db.Certificate{HostID: id, Port: 443, SubjectCN: &name, Issuer: &name})
	check := func(want ...string) {
		t.Helper()
		assert.ElementsMatch(t, want, suggestionIDs(a.checkHardware(t, id)))
		detail := a.requestProductJSON(t, http.MethodGet, path, nil)
		assert.NotEqual(t, "cert", detail["display_name_source"])
	}
	check("hp-printers")
	a.observeMDNSInfo(t, id, "192.0.2.211", db.MDNSInfo{Model: "USW-Flex"})
	check("hp-printers")
	assert.Equal(t, "ubiquiti-usw-flex", a.checkHardware(t, id)["product_id"])
	// Expiring the observation leaves the display cache intact. The issuer
	// must become usable again in both the list and the detail response.
	a.exec(t, `UPDATE identity_observations SET observed_at=NOW()-INTERVAL '365 days'
 WHERE host_id=$1 AND source='mdns.device'`, id)
	check("hp-printers")
	a.exec(t, `UPDATE certificates SET issuer='Public Web CA' WHERE host_id=$1`, id)
	check()
	a.exec(t, `UPDATE certificates SET issuer='HPI123ABC',origin.observed_at=NOW()-INTERVAL '365 days'
 WHERE host_id=$1`, id)
	check()
	a.exec(t, `UPDATE certificates SET origin.observed_at=NOW() WHERE host_id=$1`, id)
	a.requestProductJSON(t, http.MethodPost, path+"/identity/decisions", decisionBody("unknown", ""))
	check()
}

// observeCertificate stores a certificate read from the host at ip, and which of
// its names DNS resolved to that address.
func (a *identityAPI) observeCertificate(t *testing.T, ip string, cert *db.Certificate, verified ...string) {
	t.Helper()
	expires := time.Now().Add(24 * time.Hour)
	cert.NotAfter = &expires
	banners := db.NewBannerRepository(a.database)
	read, err := banners.BeginRead(t.Context())
	require.NoError(t, err)
	cert.Read = read
	saved, err := banners.UpsertCertificate(t.Context(), ip, cert)
	require.NoError(t, err)
	require.True(t, saved)
	saved, err = banners.SetCertificateDNSNames(t.Context(), ip, cert, verified)
	require.NoError(t, err)
	require.True(t, saved)
}

func (a *identityAPI) observeMDNSInfo(t *testing.T, id uuid.UUID, ip string, info db.MDNSInfo) {
	t.Helper()
	hosts := db.NewHostRepository(a.database)
	snap, err := hosts.MDNSSnapshot(t.Context())
	require.NoError(t, err)
	info.Snapshot, info.ObservedAt = snap, time.Now()
	ok, err := hosts.UpdateMDNSInfo(t.Context(), id, db.IPAddr{IP: net.ParseIP(ip)}, info)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestHostProductMDNSIdentifiers(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.45"
	id := a.addHost(t, ip)
	a.exec(t, `UPDATE hosts SET vendor = $2 WHERE id = $1`, id, oui.RandomizedLabel)
	for code, want := range map[string]string{
		"AppleTV14,1": "apple-tv-4k-3", "iPhone15,4": "apple-iphone-15",
	} {
		a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Name: "Lounge.local", Model: code})
		answer := a.checkHardware(t, id)
		assert.Equal(t, "accepted", answer["state"])
		assert.Equal(t, want, answer["product_id"])
		assert.Empty(t, suggestionIDs(answer))
	}
	a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Model: "AppleTV99,1"})
	reported := a.checkHardware(t, id)
	assert.Equal(t, "reported", reported["state"])
	assert.Equal(t, "AppleTV99,1", reported["label"])
	assert.Nil(t, reported["product_id"])
	assert.Equal(t, "not-assessed", reported["support"])
}

func TestHostProductFamilyFallback(t *testing.T) {
	a := newHostProductAPI(t)
	for _, tc := range []struct{ ip, label, role, device, vendor, name, model, hardware string }{
		{"192.0.2.1", "homey-0123456789abcdef01234567", "smart_home", "athom-homey",
			"Athom", "Athom Homey", "", "athom-homey"},
		{"192.0.2.2", "roborock-vacuum-a70", "appliance", "roborock",
			"Roborock", "Roborock Robot Vacuum", "", "roborock"},
		{"192.0.2.3", "Galaxy-Z-Flip3-5G", "phone", "samsung", "Samsung", "Samsung", "Galaxy Z Flip3 5G",
			"samsung-galaxy-z-flip3-5g"},
		{"192.0.2.4", "Galaxy-Z-Flip99-5G", "phone", "samsung", "Samsung", "Samsung Galaxy", "", "samsung-galaxy"},
		{"192.0.2.5", "roborock-vacuum-a70", "server", "", "", "", "", ""},
		{"192.0.2.6", "homey-backup", "smart_home", "", "", "", "", ""},
	} {
		id := a.addHost(t, tc.ip)
		a.exec(t, `UPDATE hosts SET hostname=$2,hostname_source='ptr',device_type=$3 WHERE id=$1`,
			id, tc.label, tc.role)
		a.observeMDNSInfo(t, id, tc.ip, db.MDNSInfo{Name: tc.label + ".local"})
		var want []string
		if tc.hardware != "" {
			want = []string{tc.hardware}
		}
		assert.ElementsMatch(t, want, suggestionIDs(a.checkHardware(t, id)), tc.label)
	}
}

func (a *identityAPI) talosPort(t *testing.T, id uuid.UUID, state string) {
	t.Helper()
	job := uuid.New()
	a.exec(t, `INSERT INTO scan_jobs(id,status,created_at,started_at,completed_at)
 VALUES($1,'completed',NOW(),NOW(),NOW())`, job)
	a.exec(t, `INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,origin)
 SELECT $1,id,50000,'tcp',$3,NOW(),
        ROW(ip_address,mac_address,NOW(),address_period(ip_address))::evidence_origin
 FROM hosts WHERE id=$2`, job, id, state)
}

func osLabel(host map[string]any) any {
	return osView(host)["answer"].(map[string]any)["label"]
}

func TestHostPlatformCertificate(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.90"
	id := a.addHost(t, ip)
	path := "/hosts/" + id.String()
	read := func() map[string]any { return a.requestProductJSON(t, http.MethodGet, path, nil) }
	cert := &db.Certificate{HostID: id, Port: 50000, SubjectCN: new("node-1"), SANs: []string{"talos", "talos.default"}}
	a.observeCertificate(t, ip, cert)
	require.Nil(t, osLabel(read()), "no open listener")
	a.talosPort(t, id, "open")
	require.Equal(t, "Talos Linux", osLabel(read()))
	require.Nil(t, read()["platform_hints"])
	a.exec(t, "UPDATE hosts SET is_vip=true WHERE id=$1", id)
	vip := read()
	require.Nil(t, osLabel(vip))
	require.Equal(t, []any{map[string]any{"name": "Talos Linux", "shared_address": true, "evidence": []any{
		"50000/tcp", "TLS SAN talos", "TLS SAN talos.default",
	}}}, vip["platform_hints"])
	a.exec(t, "UPDATE hosts SET is_vip=false WHERE id=$1", id)
	a.talosPort(t, id, "closed")
	require.Nil(t, osLabel(read()))
	a.talosPort(t, id, "open")
	require.Nil(t, osLabel(read()), "reopening cannot revive a certificate")
	a.observeCertificate(t, ip, cert)
	require.Equal(t, "Talos Linux", osLabel(read()))
	a.exec(t, `UPDATE certificates SET origin.observed_at=NOW()-INTERVAL '365 days' WHERE host_id=$1`, id)
	require.Nil(t, osLabel(read()))
}

func TestStoredTalosInventory(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.91"
	id := a.addHost(t, ip)
	path := "/hosts/" + id.String()
	a.talosPort(t, id, "open")
	require.Nil(t, a.checkOS(t, path, identityTestKey, nil)["answer"].(map[string]any)["label"])
	a.observeCertificate(t, ip, &db.Certificate{HostID: id, Port: 50000, SANs: []string{"talos", "talos.default"}})
	check := func() {
		t.Helper()
		view := a.checkOS(t, path, identityTestKey, nil)
		answer := view["answer"].(map[string]any)
		require.Equal(t, "accepted", answer["state"])
		require.Equal(t, "talos-linux", answer["product_id"])
		assert.Equal(t, "certificate", answer["evidence"].(map[string]any)["source"])
		assert.Empty(t, answer["suggestions"])
		assert.Equal(t, "Talos Linux", answer["shown"].(map[string]any)["label"])
		assert.Equal(t, "Linux", answer["family"])
		assert.Nil(t, answer["version"])
		assert.Nil(t, view["os_confidence"])
	}
	check()
	list := a.requestProductJSON(t, http.MethodGet, "/hosts?os=Linux", nil)["data"].([]any)
	require.Len(t, list, 1)
	assert.Equal(t, "Talos Linux", osLabel(list[0].(map[string]any)))
	counts, err := db.NewStatsRepository(a.database).HostsByOSFamily(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []db.OSFamilyCount{{Family: "Linux", Count: 1}}, counts)
	signals, _, err := db.NewHostRepository(a.database).LoadDeviceTypeSignals(t.Context(), id)
	require.NoError(t, err)
	assert.True(t, signals.OSReported)
	assert.Equal(t, "Talos Linux", signals.OSName)

	read, err := db.NewBannerRepository(a.database).BeginRead(t.Context())
	require.NoError(t, err)
	saved, err := db.NewHostRepository(a.database).UpdateDetectedOS(t.Context(), ip, read, &db.Host{
		ID: id, OSFamily: new("Linux"), OSName: new("Linux"), OSVersion: new("6.1"), OSDetectedAt: &read.ObservedAt,
		OSConfidence: new(100), OSMethod: new("nmap"), OSDetails: db.JSONB(`{"open_and_closed_tcp":true}`),
	})
	require.NoError(t, err)
	require.True(t, saved)
	check()
	pin := a.requestProductJSON(t, http.MethodPut, path+"/os", map[string]any{"family": "Linux", "name": "Debian"})
	assert.Equal(t, "Debian", a.checkOS(t, path, identityTestKey, pin)["answer"].(map[string]any)["label"])
}

func (a *identityAPI) discoverAdapter(t *testing.T, ip, mac, vendor string) {
	t.Helper()
	_, err := db.NewDiscoveryRepository(a.database).RecordDiscoveredHost(t.Context(), &db.DiscoveredHost{
		IPAddress: ip, MACAddress: mac, Vendor: vendor, Method: "arp", Status: "up",
	}, "192.0.2.0/24", nil, false)
	require.NoError(t, err)
}

func TestVirtualMachineInventory(t *testing.T) {
	a := newHostProductAPI(t)
	id := a.addHost(t, "192.0.2.71")
	a.addHost(t, "192.0.2.72")
	a.exec(t, `UPDATE hosts SET mac_address='bc:24:11:00:53:01', device_type='unknown',
		device_type_source='inferred' WHERE id=$1`, id)
	require.NoError(t, a.srv.reclassifier.RefreshAll(t.Context()))
	const filter = "?device_type=virtual_machine"
	list := a.requestProductJSON(t, http.MethodGet, "/hosts"+filter, nil)["data"].([]any)
	require.Len(t, list, 1)
	path := "/hosts/" + id.String()
	for _, host := range []map[string]any{
		list[0].(map[string]any), a.requestProductJSON(t, http.MethodGet, path, nil),
	} {
		assert.Equal(t, "virtual_machine", host["device_type"])
		assert.Equal(t, float64(40), host["device_type_confidence"])
		assert.Equal(t, "virtual", host["hardware"])
	}
	count := a.requestProductJSON(t, http.MethodGet, "/hosts/coverage"+filter, nil)
	assert.Equal(t, float64(1), count["total"])
	assert.Equal(t, float64(0), count["missing"].(map[string]any)["device_type"])
	var rows []map[string]any
	w := a.serve(http.MethodGet, "/hosts/export"+filter+"&format=json", identityTestKey, nil)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "virtual_machine", rows[0]["device_type"])
	for _, tc := range []struct {
		edit map[string]any
		want string
	}{
		{map[string]any{"is_vip": true}, "unknown"},
		{map[string]any{"is_vip": false}, "virtual_machine"},
		{map[string]any{"hardware": "physical"}, "unknown"},
		{map[string]any{"hardware": "automatic"}, "virtual_machine"},
	} {
		updated := a.requestProductJSON(t, http.MethodPut, path, tc.edit)
		assert.Equal(t, tc.want, updated["device_type"])
	}
	set := a.requestProductJSON(t, http.MethodPut, path+"/device-type",
		map[string]any{"device_type": "virtual_machine"})
	assert.Equal(t, "manual", set["device_type_source"])
}

func TestDeviceAnswerAcrossFilteredViews(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.94"
	id := a.addHost(t, ip)
	a.addHost(t, "192.0.2.95")
	a.exec(t, `UPDATE hosts SET device_type='appliance' WHERE id=$1`, id)
	a.discoverAdapter(t, ip, "02:00:5e:00:00:94", "Beijing Roborock Technology")
	a.reverseAnswer(t, ip, "roborock-vacuum-z9876.example")
	answer := a.checkHardware(t, id)
	require.Equal(t, "accepted", answer["state"])
	require.Equal(t, "roborock", answer["product_id"])
	evidence := answer["evidence"].(map[string]any)
	assert.Equal(t, "dns.reverse", evidence["source"])
	assert.NotEmpty(t, evidence["adapter_observed_at"])
	const filter = "?device_type=appliance"
	list := a.requestProductJSON(t, http.MethodGet, "/hosts"+filter, nil)["data"].([]any)
	require.Len(t, list, 1)
	assert.Equal(t, answer, hardwareAnswer(list[0].(map[string]any)))
	count := a.requestProductJSON(t, http.MethodGet, "/hosts/coverage"+filter, nil)
	assert.Equal(t, float64(1), count["total"])
	assert.Equal(t, float64(0), count["missing"].(map[string]any)["device_type"])
	const export = "/hosts/export" + filter + "&format="
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(a.serve(http.MethodGet, export+"json", identityTestKey, nil).Body.Bytes(), &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, answer["label"], rows[0]["device"])
	assert.Equal(t, answer["state"], rows[0]["device_state"])
	csvRows, err := csv.NewReader(a.serve(http.MethodGet, export+"csv", identityTestKey, nil).Body).ReadAll()
	require.NoError(t, err)
	require.Len(t, csvRows, 2)
	assert.Equal(t, []string{answer["label"].(string), "accepted", "dns.reverse + mac-vendor", "empty"},
		csvRows[1][13:17])
	assert.Empty(t, csvRows[1][17])
}

func TestDeviceAnswerPrivateIdentifiers(t *testing.T) {
	models := []string{"Serial_No: ZYX98", "SN_ZYX98", "SerialNumber_ZYX98", "Device_MAC_A1B2",
		"S/N 12345678", "Serial Number: 1234567890", "SN: ABCD1234XYZ", "MAC 02 00 5E 00 53 42",
		"Device-02005E-005342", "Serial: 123456-123456-123456",
		"02:00:5e:00:53:42", "02005e005342", "02-00-5E-00-53-42", "0200.5e00.5342",
		"02:00:5e:ff:fe:00:53:42", "02005efffe005342", "123456789012345678", "Bosch-TEST42-02005e005342",
		"Miele-02005efffe005342", "Siemens-Oven-123456789012345678",
		"SerialNo123456789012345678", "SerialNumber123456789012345678", "Device02005E005342", "Miele02005efffe005342",
		"Sample123456789012Plus",
		"SN123456789012345678", "S/N123456789012345678", "serial123456789012345678", "MAC02005E005342",
		"Serial: 123456789012345678", "SN-123456789012345678", "s/n 123456789012345678", "mac:02:00:5e:00:53:42"}
	for batch := range slices.Chunk(models, 12) {
		a := newHostProductAPI(t)
		const ip = "192.0.2.92"
		id := a.addHost(t, ip)
		for _, model := range batch {
			a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Model: model})
			encoded, err := json.Marshal(a.checkHardware(t, id))
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), model)
			for _, format := range []string{"csv", "json"} {
				w := a.serve(http.MethodGet, "/hosts/export?format="+format, identityTestKey, nil)
				require.Equal(t, http.StatusOK, w.Code)
				assert.NotContains(t, w.Body.String(), model)
			}
		}
	}
}

func TestDeviceAnswerShortModels(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.92"
	id := a.addHost(t, ip)
	for _, model := range []string{"12345", "AB12CD", "AX5400", "DS990+", "WH-1000XM5"} {
		a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Model: model})
		assert.Equal(t, model, a.checkHardware(t, id)["label"])
	}
}

func TestDeviceAnswerAppliance(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.91"
	id := a.addHost(t, ip)
	a.exec(t, `UPDATE hosts SET vendor='BSH Hausgerate',mac_address='02:00:5e:00:53:42' WHERE id=$1`, id)
	a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Name: "GAGGENAU-GT42-02005E005343.local"})
	assert.Equal(t, "unidentified", a.checkHardware(t, id)["state"])
	a.addPort(t, id, "open", "", "", time.Now())
	assert.Equal(t, "unidentified", a.checkHardware(t, id)["state"])
	a.discoverAdapter(t, ip, "02:00:5e:00:53:42", "BSH Hausgerate")
	got := a.checkHardware(t, id)
	assert.Equal(t, "Gaggenau GT42", got["label"])
	assert.Equal(t, "accepted", got["state"])
	assert.Nil(t, got["product_id"])
	assert.Equal(t, "not-assessed", got["support"])
	ev, ok := got["evidence"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"maker": "Gaggenau", "model": "GT42", "matched_mac": false}, ev["appliance"])
	reject := decisionBody("reject", "")
	reject["label"] = "Gaggenau GT42"
	a.requestProductJSON(t, http.MethodPost, "/hosts/"+id.String()+"/identity/decisions", reject)
	after := a.checkHardware(t, id)
	assert.NotEqual(t, "accepted", after["state"])
	assert.Empty(t, after["suggestions"])
	assert.Len(t, after["rejected"], 1)
}

func TestDeviceAnswerHiddenConflict(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.44"
	id := a.addHost(t, ip)
	for _, model := range []string{"Sample & Co", "Speaker #2", "Device02005E005342", strings.Repeat("x", 121)} {
		a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Conflict: []string{"iPhone15,4", model}})
		got := a.checkHardware(t, id)
		assert.Equal(t, "conflicting", got["suggestion_state"], model)
		assert.Equal(t, "unidentified", got["state"])
		assert.Equal(t, []string{"apple-iphone-15"}, suggestionIDs(got))
		assert.Nil(t, got["product_id"])
		assert.Equal(t, "not-assessed", got["support"])
		encoded, err := json.Marshal(got)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), model)
	}
}

func TestImportedSweepAdapter(t *testing.T) {
	for _, mode := range []string{"mac-return", "fresh", "current", "address-return", "waiting", "local-wait", "move"} {
		t.Run(mode, func(t *testing.T) {
			a := newHostProductAPI(t)
			ip := "192.0.2.2"
			const mac = "00:00:5e:00:53:12"
			id := a.addHost(t, ip)
			a.exec(t, "UPDATE hosts SET mac_address=$1, vendor='Denon' WHERE id=$2", mac, id)
			started := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
			a.exec(t, "UPDATE address_periods SET changed_at=$1 WHERE ip_address=$2", started.Add(-time.Hour), ip)
			if mode == "move" {
				ip = "192.0.2.3"
			}
			store := func() error {
				if mode == "local-wait" {
					repo := db.NewDiscoveryRepository(a.database)
					_, err := repo.RecordDiscoveredHost(t.Context(), &db.DiscoveredHost{
						IPAddress: ip, Method: "arp", Status: "up", MACAddress: mac, Vendor: "Denon",
					}, "192.0.2.0/29", nil, true)
					return err
				}
				return a.importAdapter(t, ip, mac, started)
			}
			switch mode {
			case "mac-return":
				a.exec(t, "UPDATE hosts SET mac_address='00:00:5e:00:53:88' WHERE id=$1", id)
				a.exec(t, "UPDATE hosts SET mac_address=$1 WHERE id=$2", mac, id)
			case "address-return":
				a.exec(t, "UPDATE hosts SET ip_address='192.0.2.3' WHERE id=$1", id)
				a.exec(t, "UPDATE hosts SET ip_address=$1 WHERE id=$2", ip, id)
			case "fresh":
				a.exec(t, "SELECT record_adapter_sighting($1,$2,'Denon',$3,NULL)",
					ip, mac, started.Add(time.Minute))
			}
			if mode == "waiting" || mode == "local-wait" {
				tx, err := a.database.BeginTx(t.Context())
				require.NoError(t, err)
				defer func() { _ = tx.Rollback() }()
				var pid int
				require.NoError(t, tx.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&pid))
				_, err = tx.ExecContext(t.Context(), "UPDATE hosts SET mac_address='00:00:5e:00:53:88' WHERE id=$1", id)
				require.NoError(t, err)
				done := make(chan error, 1)
				go func() { done <- store() }()
				require.Eventually(t, func() bool {
					var wait bool
					return a.database.GetContext(t.Context(), &wait, `SELECT EXISTS(
						SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid))
						AND query LIKE '%FOR UPDATE%')`, pid) == nil && wait
				}, 5*time.Second, 10*time.Millisecond)
				_, err = tx.ExecContext(t.Context(), "UPDATE hosts SET mac_address=$1 WHERE id=$2", mac, id)
				require.NoError(t, err)
				require.NoError(t, tx.Commit())
				require.NoError(t, <-done)
			} else {
				require.NoError(t, store())
			}
			a.reverseAnswer(t, ip, "AVC-X4800H.example")
			got := a.checkHardware(t, id)
			switch mode {
			case "current", "fresh", "move":
				require.Equal(t, "accepted", got["state"])
				evidence := got["evidence"].(map[string]any)
				seen, err := time.Parse(time.RFC3339Nano, evidence["adapter_observed_at"].(string))
				require.NoError(t, err)
				if mode != "fresh" {
					assert.True(t, seen.Equal(started), "got %v want %v", seen, started)
				} else {
					assert.True(t, seen.Equal(started.Add(time.Minute)))
				}
			default:
				assert.Equal(t, "unidentified", got["state"])
			}
		})
	}
}

func (a *identityAPI) importAdapter(t *testing.T, ip, mac string, started time.Time) error {
	xml := fmt.Sprintf(`<nmaprun scanner="nmap" start="%d"><host><status state="up" reason="arp-response"/>
<address addr=%q addrtype="ipv4"/><address addr=%q addrtype="mac" vendor="Denon"/></host>
<runstats><finished exit="success"/><hosts up="1" down="5" total="6"/></runstats></nmaprun>`, started.Unix(), ip, mac)
	_, err := discovery.NewEngine(a.database).ImportReport(t.Context(), discovery.ImportInput{
		Network: "192.0.2.0/29", Method: "arp", Partial: true, Report: []byte(xml),
	})
	return err
}

func TestDelayedSweepPreservesAdapter(t *testing.T) {
	const ip, first, other = "192.0.2.2", "00:00:5e:00:53:12", "00:00:5e:00:53:13"
	for _, mode := range []string{"conflict", "changed MAC"} {
		t.Run(mode, func(t *testing.T) {
			a := newHostProductAPI(t)
			id := a.addHost(t, ip)
			started := time.Now().Truncate(time.Second).Add(-2 * time.Minute)
			a.exec(t, "UPDATE address_periods SET changed_at=$1 WHERE ip_address=$2", started.Add(-time.Hour), ip)
			require.NoError(t, a.importAdapter(t, ip, first, started.Add(-time.Minute)))
			require.NoError(t, a.importAdapter(t, ip, other, started.Add(time.Minute)))
			if mode == "changed MAC" {
				repo := db.NewHostRepository(a.database)
				_, err := repo.ResolveHostMACConflict(t.Context(), id, other, db.MACConflictActionSameHost)
				require.NoError(t, err)
				a.discoverAdapter(t, ip, other, "Example Devices")
			}
			// Include MAC history and the pending conflict. A stale import must leave both intact.
			state := func() string {
				var row string
				require.NoError(t, a.database.GetContext(t.Context(), &row, `SELECT row(h.mac_address,h.vendor,s.*,
					(SELECT json_agg(m ORDER BY m.mac_address) FROM host_known_macs m WHERE m.host_id=h.id),
					(SELECT json_agg(c) FROM host_mac_conflicts c WHERE c.host_id=h.id))::text
					FROM hosts h JOIN adapter_sightings s ON s.host_id=h.id WHERE h.id=$1`, id))
				return row
			}
			before := state()
			require.Contains(t, before, other)
			require.NoError(t, a.importAdapter(t, ip, first, started))
			assert.Equal(t, before, state())
			if mode == "conflict" {
				require.NoError(t, a.importAdapter(t, ip, first, started.Add(90*time.Second)))
				assert.NotContains(t, state(), other, "a later observation can clear the conflict")
			}
		})
	}
}

func TestDisplayVendorCannotResolveModelConflict(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.2"
	id := a.addHost(t, ip)
	a.exec(t, "UPDATE hosts SET vendor='Ubiquiti Inc' WHERE id=$1", id)
	a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Conflict: []string{"UDM-Pro", "iPhone15,4"}})
	got := a.checkHardware(t, id)
	assert.Equal(t, "conflicting", got["suggestion_state"])
	assert.Nil(t, got["product_id"])
}

func TestAmbiguousSwitchName(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.41"
	id := a.addHost(t, ip)
	a.discoverAdapter(t, ip, "00:00:5e:00:53:41", "Ubiquiti Inc")
	a.reverseAnswer(t, ip, "USW-Flex-47.example")
	answer := a.checkHardware(t, id)
	assert.Equal(t, "unidentified", answer["state"])
	assert.Nil(t, answer["product_id"])
	assert.Equal(t, []string{"ubiquiti-usw-flex"}, suggestionIDs(answer))
	assert.Equal(t, "not-assessed", answer["support"])
	a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Model: "USW-Flex"})
	assert.Equal(t, "ubiquiti-usw-flex", a.checkHardware(t, id)["product_id"])
}

func TestReceiverModelConflict(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.42"
	id := a.addHost(t, ip)
	repo := db.NewHostRepository(a.database)
	snap, err := repo.MDNSSnapshot(t.Context())
	require.NoError(t, err)
	_, err = repo.SaveMDNSServices(t.Context(), ip, snap, time.Now(), []db.MDNSService{
		{Type: "_airplay._tcp", Port: 7000, Model: "WiiM Pro Plus Receiver"},
		{Type: "_raop._tcp", Port: 5000, Model: "WiiM Pro Plus Receiver"},
		{Type: "_googlecast._tcp", Port: 8009, Model: "WiiM Pro Receiver"},
	})
	require.NoError(t, err)
	a.exec(t, "UPDATE hosts SET vendor='Example Audio', device_type='tv_media' WHERE id=$1", id)
	answer := a.checkHardware(t, id)
	assert.Equal(t, "unidentified", answer["state"])
	assert.Nil(t, answer["label"])
	assert.Equal(t, "conflicting", answer["suggestion_state"])
	assert.Nil(t, answer["product_id"])
	assert.Equal(t, "not-assessed", answer["support"])
	suggestions := answer["suggestions"].([]any)
	labels := make([]string, 0, len(suggestions))
	for _, v := range suggestions {
		labels = append(labels, v.(map[string]any)["label"].(string))
	}
	assert.Equal(t, []string{"WiiM Pro Plus", "WiiM Pro Receiver"}, labels)
	a.requestProductJSON(t, http.MethodPost, "/hosts/"+id.String()+"/identity/decisions",
		decisionBody("select", "wiim-pro-plus"))
	accepted := a.checkHardware(t, id)
	assert.Equal(t, "wiim-pro-plus", accepted["product_id"])
	assert.Equal(t, "conflicting", accepted["suggestion_state"])
}

func TestCatalogCountsMatchHostFilter(t *testing.T) {
	a := newHostProductAPI(t)
	get := func(path string) map[string]any {
		return a.requestProductJSON(t, http.MethodGet, path, nil)
	}
	const countsPath = "/catalog/product-counts"
	assert.Empty(t, get(countsPath))
	const ip = "192.0.2.51"
	id := a.addHost(t, ip)
	other := a.addHost(t, "192.0.2.52")
	a.addPort(t, id, "open", "GitLab", "17.8.2", time.Now())
	a.addPort(t, other, "open", "GitLab", "17.8.2", time.Now())
	a.exec(t, "UPDATE hosts SET status='gone' WHERE id=$1", other)
	a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Name: "Phantom108dB-TEST456.local"})
	const hint = "devialet-phantom-108-db"
	require.Equal(t, float64(1), get(countsPath)[hint])
	body := decisionBody("select", "apple-iphone-6")
	body["reason"] = "Model label"
	path := "/hosts/" + id.String()
	a.requestProductJSON(t, http.MethodPost, path+"/identity/decisions", body)
	_, err := db.NewHostRepository(a.database).SetManualOS(t.Context(), id,
		&db.ManualOS{Family: "Linux", Name: "Debian", Reason: "Test"})
	require.NoError(t, err)
	counts := get(countsPath)
	assert.Equal(t, map[string]any{"apple-iphone-6": float64(1), "debian": float64(1), "gitlab": float64(2)}, counts)
	for _, product := range []string{"apple-iphone-6", "debian", "gitlab", hint, "apple-iphone"} {
		result := get("/hosts?page_size=1&product=" + product)
		want, _ := counts[product].(float64)
		assert.Equal(t, want, result["pagination"].(map[string]any)["total_items"], product)
		if want == 1 {
			assert.Equal(t, id.String(), result["data"].([]any)[0].(map[string]any)["id"])
		}
	}
	assert.Len(t, get("/hosts?product=gitlab&status=gone")["data"], 1)
}
