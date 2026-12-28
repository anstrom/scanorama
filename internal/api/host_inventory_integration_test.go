//go:build integration

package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestHostInventoryWithoutDevices(t *testing.T) {
	a := newHostProductAPI(t)
	// Only in this scratch database. Remove these renames when #748 omits
	// the unused tables and column from the baseline.
	a.exec(t, `ALTER TABLE device_known_names RENAME TO unused_names;
		ALTER TABLE device_known_macs RENAME TO unused_macs;
		ALTER TABLE device_suggestions RENAME TO unused_suggestions;
		ALTER TABLE devices RENAME TO unused_devices;
		ALTER TABLE hosts RENAME COLUMN device_id TO unused_id`)

	const ip = "192.0.2.41"
	hosts := db.NewHostRepository(a.database)
	target, err := hosts.CreateHost(t.Context(), db.CreateHostInput{IPAddress: ip, Status: db.HostStatusUp})
	require.NoError(t, err)
	source := a.addHost(t, "192.0.2.42")
	url := "/hosts/" + target.ID.String()
	checkName := func(query, name, origin string) {
		t.Helper()
		list := a.requestProductJSON(t, http.MethodGet, "/hosts?search="+query, nil)
		rows := list["data"].([]any)
		require.Len(t, rows, 1)
		detail := a.requestProductJSON(t, http.MethodGet, url, nil)
		for _, row := range []map[string]any{rows[0].(map[string]any), detail} {
			assert.Equal(t, target.ID.String(), row["id"])
			assert.Equal(t, name, row["display_name"])
			assert.Equal(t, origin, row["display_name_source"])
			assert.NotContains(t, row, "device_id")
			assert.NotContains(t, row, "device_name")
		}
	}
	checkName(ip, ip, "ip")
	snapshot, err := hosts.MDNSSnapshot(t.Context())
	require.NoError(t, err)
	saved, err := hosts.UpdateMDNSInfo(t.Context(), target.ID, target.IPAddress,
		db.MDNSInfo{Name: "screen.local", Model: "Receiver42,1", Snapshot: snapshot})
	require.NoError(t, err)
	require.True(t, saved)
	checkName("SCREEN", "screen", "mdns")
	a.requestProductJSON(t, http.MethodPatch, url+"/custom-name", map[string]string{"custom_name": "Studio"})
	checkName("studio", "Studio", "custom")
	a.requestProductJSON(t, http.MethodPatch, url+"/custom-name", map[string]any{"custom_name": nil})

	// A published observation follows its host through the merge and keeps
	// the address where it was made.
	a.addPort(t, source, "open", "GitLab", "17.8.2", time.Now().Add(-time.Hour))
	before := a.view(t, http.MethodGet, source, "", nil)
	require.Len(t, before.History, 1)
	a.requestProductJSON(t, http.MethodPost, url+"/merge", map[string]string{"source_host_id": source.String()})
	after := a.view(t, http.MethodGet, target.ID, "", nil)
	require.NotEmpty(t, after.History)
	observation := after.History[0].Observation
	assert.Equal(t, before.History[0].Observation.ID, observation.ID)
	assert.Equal(t, target.ID.String(), observation.Subject.HostID)
	assert.Equal(t, "192.0.2.42", observation.Subject.Address)
	checkName("screen", "screen", "mdns")
	byIP, err := hosts.GetByIP(t.Context(), target.IPAddress)
	require.NoError(t, err)
	assert.Equal(t, target.ID, byIP.ID)
	require.NotNil(t, byIP.MDNSModel)
	assert.Equal(t, "Receiver42,1", *byIP.MDNSModel)
}
