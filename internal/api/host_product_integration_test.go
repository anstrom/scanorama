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

func TestHostProductModelRoundTrip(t *testing.T) {
	a := newHostProductAPI(t)
	host := a.addHost(t, "192.0.2.21")
	a.addPort(t, host, "open", "GitLab", "17.8.2", time.Now().Add(-time.Hour))
	path := "/hosts/" + host.String()
	request := func(method, url string, body any) map[string]any {
		t.Helper()
		return a.requestProductJSON(t, method, url, body)
	}

	const suggested = "Phantom I 108 dB"
	var models []any
	for _, item := range request(http.MethodGet, "/products", nil)["products"].([]any) {
		product := item.(map[string]any)
		if product["id"] == "devialet" {
			models = product["models"].([]any)
		}
	}
	require.Contains(t, models, suggested)
	automatic := request(http.MethodGet, path+"/products", nil)
	assert.NotContains(t, automatic, "user_product")

	const reason = "From the speaker label"
	for _, model := range []string{suggested, "Unlisted speaker", ""} {
		saved := request(http.MethodPut, path+"/product", map[string]string{
			"status": "confirmed", "product_id": "devialet", "model": model, "reason": reason,
		})
		matches := request(http.MethodGet, path+"/products", nil)
		assert.Equal(t, saved, matches["user_product"])
		assert.Equal(t, "confirmed", saved["status"])
		assert.Equal(t, reason, saved["reason"])
		delete(matches, "user_product")
		assert.Equal(t, automatic, matches)

		device := map[string]any{
			"kind": "device", "product_id": "devialet", "name": "Devialet", "manufacturer": "Devialet",
		}
		if model == "" {
			assert.NotContains(t, saved, "model")
		} else {
			assert.Equal(t, model, saved["model"])
			device["model"] = model
		}
		want := []any{device, map[string]any{
			"kind": "software", "product_id": "gitlab", "name": "GitLab", "manufacturer": "GitLab",
		}}
		assert.Equal(t, want, request(http.MethodGet, path, nil)["products"])
		if model == suggested {
			changed := request(http.MethodPut, path, map[string]string{"hostname": "living-room"})
			assert.Equal(t, want, changed["products"])
		}
		rows := request(http.MethodGet, "/hosts", nil)["data"].([]any)
		require.Len(t, rows, 1)
		assert.Equal(t, want, rows[0].(map[string]any)["products"])
	}
}

const inferredPhantomModel = "Phantom 108 dB"

func devialetSummaries(model, source string) []any {
	return namedDeviceSummary("devialet", "Devialet", model, source)
}

func namedDeviceSummary(id, brand, model, source string) []any {
	product := map[string]any{
		"kind": "device", "product_id": id, "name": brand, "manufacturer": brand,
	}
	if model != "" {
		product["model"] = model
	}
	if source != "" {
		product["detection_source"] = source
		product["hardware_product_id"] = map[string]string{
			"Phantom 108 dB": "devialet-phantom-108-db", "USW-Flex": "ubiquiti-usw-flex",
			"UDM-Pro": "ubiquiti-udm-pro", "": "hp-printers",
		}[model]
	}
	return []any{product}
}

func (a *identityAPI) listedHostProducts(t *testing.T) map[string]any {
	t.Helper()
	rows, ok := a.requestProductJSON(t, http.MethodGet, "/hosts", nil)["data"].([]any)
	require.True(t, ok, "the hosts list should contain an array of hosts")
	listed := make(map[string]any, len(rows))
	for _, row := range rows {
		h := row.(map[string]any)
		listed[h["id"].(string)] = h["products"]
	}
	return listed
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
		want                                                       []any
	}{
		{
			name: "advertised mDNS model", ip: "192.0.2.52", mdnsModel: "USW-Flex",
			want: namedDeviceSummary("ubiquiti", "Ubiquiti", "USW-Flex", "mdns"),
		},
		{
			name: "mDNS name", ip: "192.0.2.30", mdns: "Phantom108dB-TEST456.local",
			want: devialetSummaries(inferredPhantomModel, "mdns"),
		},
		{
			name: "PTR record", ip: "192.0.2.31", dnsType: "PTR", dnsName: speaker,
			want: devialetSummaries(inferredPhantomModel, "ptr"),
		},
		{
			name: "PTR hostname", ip: "192.0.2.32",
			hostname: speaker, hostnameSource: "ptr", want: devialetSummaries(inferredPhantomModel, "ptr"),
		},
		{
			name: "mDNS hostname", ip: "192.0.2.33",
			hostname: speaker, hostnameSource: "mdns", want: devialetSummaries(inferredPhantomModel, "mdns"),
		},
		{name: "manual hostname", ip: "192.0.2.34", hostname: speaker, hostnameSource: "manual"},
		{name: "DNS record other than PTR", ip: "192.0.2.35", dnsType: "CNAME", dnsName: speaker},
		{name: "different sound level", ip: "192.0.2.36", mdns: "Phantom98dB-TEST456.local"},
		{name: "domain contains model", ip: "192.0.2.37", mdns: "printer.Phantom108dB-TEST456.local"},
		{
			name: "another brand from mDNS", ip: "192.0.2.40", mdns: "UDM-Pro.local",
			want: namedDeviceSummary("ubiquiti", "Ubiquiti", "UDM-Pro", "mdns"),
		},
		{
			name: "brand and model from PTR", ip: "192.0.2.41", dnsType: "PTR", dnsName: router,
			want: namedDeviceSummary("ubiquiti", "Ubiquiti", "UDM-Pro", "ptr"),
		},
		{
			name: "verified certificate CN with unverified SAN", ip: "192.0.2.42",
			cert: &certificateNames{commonName: router, sans: []string{switchName}, verified: []string{router}},
			want: namedDeviceSummary("ubiquiti", "Ubiquiti", "UDM-Pro", "cert"),
		},
		{
			name: "verified certificate SAN with unverified CN", ip: "192.0.2.43",
			cert: &certificateNames{commonName: router, sans: []string{switchName}, verified: []string{switchName}},
			want: namedDeviceSummary("ubiquiti", "Ubiquiti", "USW-Flex", "cert"),
		},
		{
			name: "unverified certificate names", ip: "192.0.2.44",
			cert: &certificateNames{commonName: router, sans: []string{switchName}, verified: []string{}},
		},
		{
			name: "PTR conflicts with mDNS and certificate", ip: "192.0.2.45",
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
			want: namedDeviceSummary("ubiquiti", "Ubiquiti", "USW-Flex", "mdns"),
		},
		{
			name: "HP printer from PTR hostname", ip: "192.0.2.48", deviceType: "printer",
			hostname: hpHostname, hostnameSource: "ptr",
			cert: &certificateNames{commonName: hpHostname, verified: []string{}},
			want: namedDeviceSummary("hp-printers", "HP", "", "ptr"),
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
			SET mdns_name = NULLIF($2, ''), hostname = NULLIF($3, ''), hostname_source = NULLIF($4, ''),
			    device_type = NULLIF($5, '')
			WHERE id = $1`, hosts[i], tc.mdns, tc.hostname, tc.hostnameSource, tc.deviceType)
		if tc.mdnsModel != "" {
			a.observeMDNSInfo(t, hosts[i], tc.ip, db.MDNSInfo{Model: tc.mdnsModel})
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

	listed := a.listedHostProducts(t)
	require.Len(t, listed, len(cases))
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hostID := hosts[i].String()
			path := "/hosts/" + hostID
			want := tc.want
			if want == nil {
				want = []any{}
			}
			assert.Equal(t, want, listed[hostID])
			assert.Equal(t, want, a.requestProductJSON(t, http.MethodGet, path, nil)["products"])
			assert.NotContains(t, a.requestProductJSON(t, http.MethodGet, path+"/products", nil), "user_product")
		})
	}
}

func TestHostProductInferredModelRespectsOperatorAnswer(t *testing.T) {
	a := newHostProductAPI(t)
	host := a.addHost(t, "192.0.2.38")
	path := "/hosts/" + host.String()
	assertSummary := func(t *testing.T, want []any) {
		t.Helper()
		assert.Equal(t, want, a.requestProductJSON(t, http.MethodGet, path, nil)["products"])
		assert.Equal(t, want, a.listedHostProducts(t)[host.String()])
	}
	saveAnswer := func(t *testing.T, body map[string]string) map[string]any {
		t.Helper()
		return a.requestProductJSON(t, http.MethodPut, path+"/product", body)
	}
	assertAnswer := func(t *testing.T, want map[string]any) {
		t.Helper()
		assert.Equal(t, want, a.requestProductJSON(t, http.MethodGet, path+"/products", nil)["user_product"])
	}
	rename := func(name string) {
		t.Helper()
		a.exec(t, `UPDATE hosts SET mdns_name = $2 WHERE id = $1`, host, name)
	}

	brand := saveAnswer(t, map[string]string{
		"status": "confirmed", "product_id": "devialet", "reason": "From the speaker label",
	})
	assert.NotContains(t, brand, "model")
	assertSummary(t, devialetSummaries("", ""))
	rename("Phantom108dB-TEST789.local")
	inferred := devialetSummaries(inferredPhantomModel, "mdns")
	assertSummary(t, inferred)
	assertAnswer(t, brand)

	rename("living-room.local")
	assertSummary(t, devialetSummaries("", ""))
	assertAnswer(t, brand)
	rename("Phantom108dB-TEST012.local")
	assertSummary(t, inferred)

	const exactModel = "Phantom I 108 dB"
	exact := saveAnswer(t, map[string]string{"status": "confirmed", "product_id": "devialet", "model": exactModel})
	assertSummary(t, devialetSummaries(exactModel, ""))
	assertAnswer(t, exact)
	rename("living-room.local")
	assertSummary(t, devialetSummaries(exactModel, ""))
	assertAnswer(t, exact)
	rename("Phantom108dB-TEST345.local")

	other := saveAnswer(t, map[string]string{"status": "confirmed", "product_id": "wiim-pro"})
	assertSummary(t, []any{map[string]any{
		"kind": "device", "product_id": "wiim-pro", "name": "WiiM Pro", "manufacturer": "WiiM",
	}})
	assertAnswer(t, other)

	for _, status := range []string{"unknown", "none"} {
		t.Run(status, func(t *testing.T) {
			override := saveAnswer(t, map[string]string{"status": status})
			assertSummary(t, []any{})
			assertAnswer(t, override)
			detail := a.requestProductJSON(t, http.MethodGet, path, nil)
			assert.Equal(t, true, detail["device_suggestions_disabled"])
		})
	}
	w := a.serve(http.MethodDelete, path+"/product", identityTestKey, nil)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assertSummary(t, inferred)
	assert.NotContains(t, a.requestProductJSON(t, http.MethodGet, path, nil), "device_suggestions_disabled")
	assert.NotContains(t, a.requestProductJSON(t, http.MethodGet, path+"/products", nil), "user_product")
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
	want := []any{map[string]any{
		"kind": "device", "manufacturer": "WiiM", "name": "WiiM", "product_id": "wiim",
		"hardware_product_id": "wiim", "detection_source": "cert_corporation",
	}}
	assert.Equal(t, want, detail["products"])
	assert.Equal(t, want, a.listedHostProducts(t)[id.String()])
	a.exec(t, `UPDATE certificates SET issuer='Sound United' WHERE host_id=$1`, id)
	detail = a.requestProductJSON(t, http.MethodGet, path, nil)
	assert.Empty(t, detail["products"])
	assert.Contains(t, detail["related_brands"], "Denon")
	assert.Contains(t, detail["related_brands"], "Marantz")
	a.exec(t, `UPDATE hosts SET hostname='Denon-AVC-X4800H',hostname_source='ptr' WHERE id=$1`, id)
	detail = a.requestProductJSON(t, http.MethodGet, path, nil)
	assert.Equal(t, "Sound United", detail["issuer_organization"])
	rows := detail["products"].([]any)
	require.Len(t, rows, 1)
	assert.Equal(t, "denon-avc-x4800h", rows[0].(map[string]any)["hardware_product_id"])
}

func TestHostProductIssuer(t *testing.T) {
	a := newHostProductAPI(t)
	id := a.addHost(t, "192.0.2.211")
	path := "/hosts/" + id.String()
	a.exec(t, `UPDATE hosts SET device_type='printer' WHERE id=$1`, id)
	name := "HPI123ABC"
	a.observeCertificate(t, "192.0.2.211", &db.Certificate{HostID: id, Port: 443, SubjectCN: &name, Issuer: &name})
	check := func(want []any) {
		t.Helper()
		assert.Equal(t, want, a.listedHostProducts(t)[id.String()])
		detail := a.requestProductJSON(t, http.MethodGet, path, nil)
		assert.Equal(t, want, detail["products"])
		assert.NotEqual(t, "cert", detail["display_name_source"])
	}
	check(namedDeviceSummary("hp-printers", "HP", "", "cert_issuer"))
	a.observeMDNSInfo(t, id, "192.0.2.211", db.MDNSInfo{Model: "USW-Flex"})
	check([]any{})
	assert.Equal(t, true, a.requestProductJSON(t, http.MethodGet, path, nil)["device_suggestions_disabled"])
	// Expiring the observation leaves the display cache intact. The issuer
	// must become usable again in both the list and the detail response.
	a.exec(t, `UPDATE identity_observations SET observed_at=NOW()-INTERVAL '365 days'
 WHERE host_id=$1 AND source='mdns.device'`, id)
	check(namedDeviceSummary("hp-printers", "HP", "", "cert_issuer"))
	a.exec(t, `UPDATE certificates SET issuer='Public Web CA' WHERE host_id=$1`, id)
	check([]any{})
	a.exec(t, `UPDATE certificates SET issuer='HPI123ABC',origin.observed_at=NOW()-INTERVAL '365 days'
 WHERE host_id=$1`, id)
	check([]any{})
	a.exec(t, `UPDATE certificates SET origin.observed_at=NOW() WHERE host_id=$1`, id)
	a.requestProductJSON(t, http.MethodPut, path+"/product", map[string]string{"status": "none"})
	check([]any{})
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
	path := "/hosts/" + id.String()
	observe := func(model string) {
		t.Helper()
		a.observeMDNSInfo(t, id, ip, db.MDNSInfo{Name: "Lounge.local", Model: model})
	}
	for _, tc := range []struct{ code, family, name, model, target string }{
		{"AppleTV14,1", "apple-tv", "Apple TV", "4K (3rd generation)", "apple-tv-4k-3"},
		{"AppleTV99,1", "apple-tv", "Apple TV", "", "apple-tv"},
		{"iPhone15,4", "apple-iphone", "Apple iPhone", "15", "apple-iphone-15"},
	} {
		observe(tc.code)
		row := map[string]any{"kind": "device", "name": tc.name, "manufacturer": "Apple", "product_id": tc.family,
			"hardware_product_id": tc.target, "detection_source": "mdns.device"}
		if tc.model != "" {
			row["model"] = tc.model
		}
		require.Equal(t, []any{row}, a.listedHostProducts(t)[id.String()])
		require.Equal(t, []any{row}, a.requestProductJSON(t, http.MethodGet, path, nil)["products"])
		assert.NotContains(t, a.requestProductJSON(t, http.MethodGet, path+"/products", nil), "user_product")
	}
	a.requestProductJSON(t, http.MethodPut, path+"/product", map[string]string{
		"status": "confirmed", "product_id": "apple-tv", "model": "HD",
	})
	observe("AppleTV14,1")
	require.Equal(t, []any{map[string]any{
		"kind": "device", "name": "Apple TV", "manufacturer": "Apple", "product_id": "apple-tv", "model": "HD",
	}}, a.listedHostProducts(t)[id.String()])
	a.requestProductJSON(t, http.MethodPut, path+"/product", map[string]string{"status": "none"})
	assert.Empty(t, a.listedHostProducts(t)[id.String()])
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
		want := []any{}
		if tc.device != "" {
			row := map[string]any{"kind": "device", "product_id": tc.device, "manufacturer": tc.vendor, "name": tc.name,
				"hardware_product_id": tc.hardware, "detection_source": "ptr"}
			if tc.model != "" {
				row["model"] = tc.model
			}
			want = append(want, row)
		}
		assert.Equal(t, want, a.listedHostProducts(t)[id.String()], tc.label)
		assert.Equal(t, want, a.requestProductJSON(t, http.MethodGet, "/hosts/"+id.String(), nil)["products"], tc.label)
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
