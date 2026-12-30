//go:build integration

package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// osView compares the identity and the OS columns across writes, detail and list.
func osView(host map[string]any) map[string]any {
	view := map[string]any{"answer": host["identity"].(map[string]any)["os"]}
	for _, key := range []string{"os", "os_version", "os_family", "os_name", "os_version_detail",
		"os_source", "os_applicability", "os_detected", "os_confidence", "os_reason"} {
		view[key] = host[key]
	}
	return view
}

func (a *identityAPI) checkOS(t *testing.T, path, key string, written map[string]any) map[string]any {
	t.Helper()
	host := routeObject(t, a.serve(http.MethodGet, path, key, nil))
	for _, old := range []string{"os", "os_version", "os_family", "os_name", "os_version_detail", "os_confidence"} {
		require.NotContains(t, host, old)
	}
	detail := osView(host)
	page := routeObject(t, a.serve(http.MethodGet, "/hosts", key, nil))
	rows := page["data"].([]any)
	require.Len(t, rows, 1)
	listed := osView(rows[0].(map[string]any))
	assert.Nil(t, listed["os_detected"])
	fingerprint := detail["os_detected"]
	detail["os_detected"] = nil
	assert.Equal(t, detail, listed)
	detail["os_detected"] = fingerprint
	if written != nil {
		assert.Equal(t, detail, osView(written))
	}
	return detail
}

func TestHostIdentityOSManualRoutes(t *testing.T) {
	for _, tc := range []struct{ name, target, value string }{
		{"Ubuntu", "product_id", "ubuntu"}, {"Example OS", "label", "Example OS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIdentityAPI(t).withServer(t, false, t.TempDir())
			path := "/hosts/" + a.addHost(t, "192.0.2.10").String()
			url := path + "/identity/decisions"
			put := routeObject(t, a.serve(http.MethodPut, path+"/os", "", map[string]any{
				"family": "Linux", "name": tc.name, "version": "24", "reason": "installed",
			}))
			first := a.checkOS(t, path, "", put)
			firstID := decisionOf(t, a.serve(http.MethodGet, url, "", nil))["id"].(string)
			body := decisionBody("select", "", firstID)
			body["kind"], body[tc.target], body["family"] = "os", tc.value, "linux"
			body["version"], body["reason"] = " 24 ", "installed"
			post := routeObject(t, a.serve(http.MethodPost, url, "", body))
			second := a.checkOS(t, path, "", post)
			history := routeObject(t, a.serve(http.MethodGet, url, "", nil))["data"].([]any)
			require.Len(t, history, 2)
			for i, view := range []map[string]any{second, first} {
				row := history[i].(map[string]any)
				answer := view["answer"].(map[string]any)
				assert.Equal(t, []any{row["id"]}, answer["decision_ids"])
				assert.Equal(t, row["decided_at"], answer["evidence"].(map[string]any)["observed_at"])
				assert.Equal(t, tc.name, row["label"])
				assert.Equal(t, tc.name, answer["label"])
				assert.Equal(t, "manual", view["os_source"])
				assert.Equal(t, "Linux", answer["family"])
				assert.Equal(t, "24", answer["version"])
				assert.Equal(t, "", row["reason"])
				delete(answer, "decision_ids")
				delete(answer["evidence"].(map[string]any), "observed_at")
				delete(answer["shown"].(map[string]any), "observed_at")
			}
			assert.Equal(t, first, second)
			assert.Equal(t, "superseded", history[1].(map[string]any)["state"])
			assert.Equal(t, []any{firstID}, history[0].(map[string]any)["supersedes"])
			assert.Equal(t, http.StatusConflict, a.serve(http.MethodPost, url, "", body).Code)
		})
	}
}

func TestHostIdentityOSDetection(t *testing.T) {
	a := newIdentityAPI(t).withServer(t, true, t.TempDir())
	const ip = "192.0.2.10"
	id := a.addHost(t, ip)
	path := "/hosts/" + id.String()
	url := path + "/identity/decisions"
	check := func(written map[string]any, name, source string) map[string]any {
		t.Helper()
		view := a.checkOS(t, path, identityTestKey, written)
		answer := view["answer"].(map[string]any)
		if name == "" {
			assert.Equal(t, "unidentified", answer["state"])
			assert.Nil(t, answer["shown"])
		} else {
			assert.Equal(t, name, answer["label"])
			assert.NotNil(t, answer["shown"])
		}
		if source == "" {
			assert.Nil(t, view["os_source"])
		} else {
			assert.Equal(t, source, view["os_source"])
		}
		return answer
	}
	check(nil, "", "")
	var snapshot string
	require.NoError(t, a.database.QueryRowContext(t.Context(), "SELECT pg_current_snapshot()::text").Scan(&snapshot))
	family, name, version, at := "Linux", "Ubuntu", "24.04", time.Now()
	ok, err := db.NewHostRepository(a.database).UpdateDetectedOS(t.Context(), ip,
		db.EvidenceRead{Snapshot: snapshot, ObservedAt: at},
		&db.Host{ID: id, OSFamily: &family, OSName: &name, OSVersion: &version, OSDetectedAt: &at,
			OSConfidence: new(100), OSDetails: db.JSONB(`{"open_and_closed_tcp":true}`)})
	require.NoError(t, err)
	require.True(t, ok)
	detected := check(nil, name, "")
	assert.Equal(t, "observed", detected["source"])
	post := func(body map[string]any) map[string]any {
		t.Helper()
		return routeObject(t, a.serve(http.MethodPost, url, identityTestKey, body))
	}
	reject := decisionBody("reject", "ubuntu")
	reject["kind"] = "os"
	hidden := check(post(reject), "", "")
	rejection := hidden["rejected"].([]any)[0].(map[string]any)["decision_id"].(string)
	assert.Equal(t, detected, check(post(decisionBody("revoke", "", rejection)), name, ""))

	confirmed := check(routeObject(t, a.serve(http.MethodPut, path+"/os", identityTestKey, map[string]any{
		"family": family, "name": name, "version": version, "confirm": true,
	})), name, "confirmed")
	pin := decisionBody("select", "debian", confirmed["decision_ids"].([]any)[0].(string))
	pin["kind"], pin["family"], pin["version"] = "os", "Linux", "12"
	manual := check(post(pin), "Debian", "manual")
	undo := decisionBody("revoke", "", manual["decision_ids"].([]any)[0].(string))
	assert.Equal(t, detected, check(post(undo), name, ""))
}

func TestHostIdentityNmapGuess(t *testing.T) {
	a := newIdentityAPI(t).withServer(t, true, t.TempDir())
	const ip = "192.0.2.17"
	id := a.addHost(t, ip)
	repo := db.NewHostRepository(a.database)
	snapshot, err := repo.ScanSnapshot(t.Context())
	require.NoError(t, err)
	at := time.Now()
	const raw = "Lovebox"
	a.exec(t, "UPDATE hosts SET vendor='Example', device_type='printer',device_type_source='manual' WHERE id=$1", id)
	ok, err := repo.UpdateDetectedOS(t.Context(), ip, db.EvidenceRead{Snapshot: snapshot, ObservedAt: at},
		&db.Host{ID: id, OSDetectedAt: &at, OSFamily: new("Linux"), OSName: new(raw), OSVersion: new("4.14"),
			OSDetails: db.JSONB(`{"open_and_closed_tcp":true,"device_class":"storage misc"}`), OSConfidence: new(100)})
	require.NoError(t, err)
	require.True(t, ok)
	view := a.checkOS(t, "/hosts/"+id.String(), identityTestKey, nil)
	assert.Equal(t, "embedded", view["os_applicability"])
	assert.Nil(t, view["os_family"])
	assert.Nil(t, view["os"])
	for _, key := range []string{"os_name", "os_confidence", "os_version", "os_version_detail"} {
		assert.Nil(t, view[key], key)
	}
	guess := view["os_detected"].(map[string]any)
	assert.Equal(t, raw, guess["name"])
	assert.Equal(t, true, guess["open_and_closed_tcp"])
	answer := view["answer"].(map[string]any)
	assert.Nil(t, answer["family"])
	assert.Nil(t, answer["label"])

	for _, format := range []string{"csv", "json"} {
		w := a.serve(http.MethodGet, "/hosts/export?format="+format, identityTestKey, nil)
		require.Equal(t, http.StatusOK, w.Code)
		if format == "csv" {
			rows, err := csv.NewReader(w.Body).ReadAll()
			require.NoError(t, err)
			require.Len(t, rows, 2)
			require.Len(t, rows[0], 27)
			assert.Equal(t, "addresses", rows[0][18])
			assert.Equal(t, ip, rows[1][18])
			assert.Equal(t, "os", rows[0][4])
			assert.Empty(t, rows[1][4])
			assert.NotContains(t, rows[1], raw)
			assert.Equal(t, "Example", rows[1][13])
			assert.Equal(t, "device_description", rows[0][17])
			assert.Equal(t, "Example · Printer", rows[1][17])
			continue
		}
		var rows []map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
		require.Len(t, rows, 1)
		assert.Empty(t, rows[0]["os"])
		assert.NotContains(t, rows[0], "nmap_guess")
		assert.Equal(t, "Example", rows[0]["device"])
		assert.Equal(t, "Example · Printer", rows[0]["device_description"])
	}
}

func TestApplianceOSViews(t *testing.T) {
	a := newIdentityAPI(t).withServer(t, true, t.TempDir())
	const ip = "192.0.2.93"
	id := a.addHost(t, ip)
	path := "/hosts/" + id.String()
	hosts := db.NewHostRepository(a.database)
	snapshot, err := hosts.MDNSSnapshot(t.Context())
	require.NoError(t, err)
	ok, err := hosts.SaveMDNSServices(t.Context(), ip, snapshot, time.Now(),
		[]db.MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV6,2"}})
	require.NoError(t, err)
	require.True(t, ok)
	check := func(label, source string) {
		t.Helper()
		answer := a.checkOS(t, path, identityTestKey, nil)["answer"].(map[string]any)
		require.NotNil(t, answer["shown"])
		shown := answer["shown"].(map[string]any)
		assert.Equal(t, label, shown["label"])
		assert.Equal(t, source, shown["source"])
		w := a.serve(http.MethodGet, "/hosts/export?format=json", identityTestKey, nil)
		var rows []map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
		require.Len(t, rows, 1)
		assert.Equal(t, label, rows[0]["os"])
		assert.Equal(t, label, rows[0]["device_os"])
	}
	check("tvOS", "catalog")
	ok, err = hosts.SaveMDNSServices(t.Context(), ip, snapshot, time.Now(),
		[]db.MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV6,2", Version: "18.2"}})
	require.NoError(t, err)
	require.True(t, ok)
	check("tvOS 18.2", "mdns.service")
	snmp := db.NewSNMPRepository(a.database)
	read, err := snmp.BeginRead(t.Context())
	require.NoError(t, err)
	ok, err = snmp.UpsertSNMPData(t.Context(), ip, &db.HostSNMPData{HostID: id, SysDescr: new("tvOS 18.4"), Read: read})
	require.NoError(t, err)
	require.True(t, ok)
	check("tvOS 18.4", "snmp")
}

func TestFirmwareAPI(t *testing.T) {
	a := newIdentityAPI(t).withServer(t, true, t.TempDir())
	id := a.addHost(t, "192.0.2.83")
	path := "/hosts/" + id.String()
	a.exec(t, "UPDATE hosts SET device_type='nas',device_type_source='manual' WHERE id=$1", id)
	pin := decisionBody("select", "synology-dsm")
	pin["kind"], pin["version"] = "os", "7.2"
	post := routeObject(t, a.serve(http.MethodPost, path+"/identity/decisions", identityTestKey, pin))
	body := map[string]any{"name": "DSM", "version": "7.2"}
	put := routeObject(t, a.serve(http.MethodPut, path+"/os", identityTestKey, body))
	get := routeObject(t, a.serve(http.MethodGet, path, identityTestKey, nil))
	for _, host := range []map[string]any{post, put, get} {
		assert.Equal(t, "embedded", host["os_applicability"])
		answer := osView(host)["answer"].(map[string]any)
		assert.Equal(t, "DSM 7.2", answer["shown"].(map[string]any)["label"])
		assert.Equal(t, "7.2", answer["version"])
		assert.NotContains(t, host, "os_family")
	}
}
