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
		{"none", "", "", "none"},
		{"revoke", "", "", "suggested"},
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
		case "none", "unknown":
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
		deviceType, mdnsModel                                      string
		cert                                                       *certificateNames
		want                                                       []string
	}{
		{
			name: "advertised mDNS model", ip: "192.0.2.52", mdnsModel: "USW-Flex",
			want: []string{"ubiquiti-usw-flex"},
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
			name: "certificate conflicts with mDNS and PTR", ip: "192.0.2.46",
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

	// PTR and copied hostnames have no evidence period. Only current mDNS and verified names count.
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer := a.checkHardware(t, hosts[i])
			assert.ElementsMatch(t, tc.want, suggestionIDs(answer))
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
	check()
	assert.Equal(t, "conflicting", a.checkHardware(t, id)["suggestion_state"])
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
	a.requestProductJSON(t, http.MethodPost, path+"/identity/decisions", decisionBody("none", ""))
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
		"AppleTV14,1": "apple-tv-4k-3", "AppleTV99,1": "apple-tv", "iPhone15,4": "apple-iphone-15",
	} {
		a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Name: "Lounge.local", Model: code})
		assert.Equal(t, []string{want}, suggestionIDs(a.checkHardware(t, id)))
	}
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

func TestHostPlatformCertificate(t *testing.T) {
	a := newHostProductAPI(t)
	id := a.addHost(t, "192.0.2.90")
	name := "node-1"
	a.observeCertificate(t, "192.0.2.90", &db.Certificate{
		HostID: id, Port: 50000, SubjectCN: &name, SANs: []string{"talos", "talos.default"},
	})
	path := "/hosts/" + id.String()
	read := func() any { return a.requestProductJSON(t, http.MethodGet, path, nil)["platform_hints"] }
	require.Nil(t, read())
	job := uuid.New()
	a.exec(t, `INSERT INTO scan_jobs(id,status,created_at,started_at,completed_at)
 VALUES($1,'completed',NOW(),NOW(),NOW())`, job)
	a.exec(t, `INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,origin)
 SELECT $1,id,50000,'tcp','open',NOW(),
        ROW(ip_address,mac_address,NOW(),address_period(ip_address))::evidence_origin
 FROM hosts WHERE id=$2`, job, id)
	require.Equal(t, []any{map[string]any{"name": "Talos Linux", "evidence": []any{
		"50000/tcp", "TLS SAN talos", "TLS SAN talos.default",
	}}}, read())
	a.exec(t, `UPDATE certificates SET origin.observed_at=NOW()-INTERVAL '365 days' WHERE host_id=$1`, id)
	require.Nil(t, read())
}
