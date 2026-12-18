//go:build integration

package db

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scanReportsOS records an OS detection result the way the scanner does:
// UpsertForScan, then the detected fields and os_details through
// CreateOrUpdate.
func scanReportsOS(t *testing.T, repo *HostRepository, ip IPAddr, family, name string) {
	t.Helper()
	ctx := context.Background()
	h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "")
	require.NoError(t, err)
	acc := 100
	details, err := json.Marshal(map[string]any{
		"name": name, "os_family": family, "family": "Xbox 360", "device_class": "game console",
		"open_and_closed_tcp": true,
	})
	require.NoError(t, err)
	h.OSFamily, h.OSName, h.OSConfidence, h.OSDetails = &family, &name, &acc, JSONB(details)
	require.NoError(t, repo.CreateOrUpdate(ctx, h))
}

// TestHostRepository_ManualOS_SurvivesScans covers #1414: a manual OS
// survives a scan reporting a different OS, the scan's match still lands in
// os_details, the manual OS drives the device type, and "automatic"
// restores the detected values.
func TestHostRepository_ManualOS_SurvivesScans(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.57"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	scanReportsOS(t, repo, ip, "Embedded", "Microsoft Xbox 360 Dashboard")
	stored, err := repo.GetByIP(ctx, ip)
	require.NoError(t, err)

	got, err := repo.SetManualOS(ctx, stored.ID,
		&ManualOS{Family: "iOS", Name: "Apple tvOS", Version: "17", Reason: "AirPlay on 7000/tcp"})
	require.NoError(t, err)
	assert.Equal(t, "iOS", *got.OSFamily)
	assert.Equal(t, "Apple tvOS", *got.OSName)
	assert.Equal(t, "17", *got.OSVersion)
	require.NotNil(t, got.OSSource)
	assert.Equal(t, "manual", *got.OSSource)
	require.NotNil(t, got.DeviceType)
	assert.Equal(t, "tv_media", *got.DeviceType, "a manual tvOS is enough to classify the host")

	// A later scan reports the old guess again (with a different name).
	scanReportsOS(t, repo, ip, "Embedded", "Microsoft Xbox One")
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "iOS", *got.OSFamily, "the scan must not overwrite a manual OS")
	assert.Equal(t, "Apple tvOS", *got.OSName)
	assert.Equal(t, "17", *got.OSVersion)
	var details map[string]any
	require.NoError(t, json.Unmarshal(got.OSDetails, &details))
	assert.Equal(t, "Microsoft Xbox One", details["name"], "the scan's raw match is still recorded")
	assert.Equal(t, "AirPlay on 7000/tcp", details["manual_reason"], "the scan must keep the reason")

	require.NoError(t, repo.RefreshDeviceType(ctx, stored.ID))
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "tv_media", *got.DeviceType, "the classifier keeps trusting the manual OS")

	// Automatic restores the last detected values straight away.
	got, err = repo.SetManualOS(ctx, stored.ID, nil)
	require.NoError(t, err)
	assert.Nil(t, got.OSSource)
	assert.Equal(t, "Embedded", *got.OSFamily)
	assert.Equal(t, "Microsoft Xbox One", *got.OSName)
	assert.Nil(t, got.OSVersion)
	details = nil
	require.NoError(t, json.Unmarshal(got.OSDetails, &details))
	assert.NotContains(t, details, "manual_reason", "automatic drops the reason")

	// And the next scan updates them again.
	scanReportsOS(t, repo, ip, "Linux", "Linux 5.4")
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "Linux", *got.OSFamily)
	assert.Equal(t, "Linux 5.4", *got.OSName)

	// PUT /hosts/{id} with an OS also makes it manual.
	family := "Windows"
	got, err = repo.UpdateHost(ctx, stored.ID, UpdateHostInput{OSFamily: &family})
	require.NoError(t, err)
	require.NotNil(t, got.OSSource)
	assert.Equal(t, "manual", *got.OSSource)
}

// TestHostRepository_ManualOS_LegacyHostRestores covers a host scanned
// before scans stored the match name in os_details: setting a manual OS
// saves the detected one there first, so "automatic" brings it back.
func TestHostRepository_ManualOS_LegacyHostRestores(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.58"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "")
	require.NoError(t, err)
	// The shape older scans stored: detected columns, class-only details.
	_, err = db.ExecContext(ctx, `
		UPDATE hosts SET os_family = 'Linux', os_name = 'Linux 4.15', os_version = '4.X',
		       os_details = '{"family":"Linux","device_class":"general purpose"}'
		WHERE id = $1`, h.ID)
	require.NoError(t, err)

	_, err = repo.SetManualOS(ctx, h.ID, &ManualOS{Family: "Embedded", Name: "Shelly"})
	require.NoError(t, err)
	// Setting it again must not overwrite the saved detection with the manual values.
	_, err = repo.SetManualOS(ctx, h.ID, &ManualOS{Family: "Embedded", Name: "Shelly Plus"})
	require.NoError(t, err)

	got, err := repo.SetManualOS(ctx, h.ID, nil)
	require.NoError(t, err)
	assert.Nil(t, got.OSSource)
	require.NotNil(t, got.OSFamily)
	assert.Equal(t, "Linux", *got.OSFamily)
	require.NotNil(t, got.OSName)
	assert.Equal(t, "Linux 4.15", *got.OSName)
	require.NotNil(t, got.OSVersion)
	assert.Equal(t, "4.X", *got.OSVersion)
	var details map[string]any
	require.NoError(t, json.Unmarshal(got.OSDetails, &details))
	assert.Equal(t, "general purpose", details["device_class"], "the stored class is kept")
}

// TestHostRepository_ManualOS_ClearsConfidence: nmap's confidence describes
// the guess a manual OS replaces, so os_confidence is NULL while the OS is
// manual, scans do not bring it back, and "automatic" restores it from
// os_details.accuracy.
func TestHostRepository_ManualOS_ClearsConfidence(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.58"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	scan := func(accuracy int) {
		h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "")
		require.NoError(t, err)
		family, name := "BSD", "FreeBSD 14.1"
		details, err := json.Marshal(map[string]any{"name": name, "os_family": family, "accuracy": accuracy})
		require.NoError(t, err)
		h.OSFamily, h.OSName, h.OSConfidence, h.OSDetails = &family, &name, &accuracy, JSONB(details)
		require.NoError(t, repo.CreateOrUpdate(ctx, h))
	}
	scan(88)
	stored, err := repo.GetByIP(ctx, ip)
	require.NoError(t, err)
	require.NotNil(t, stored.OSConfidence)

	got, err := repo.SetManualOS(ctx, stored.ID, &ManualOS{Family: "BSD", Name: "pfSense"})
	require.NoError(t, err)
	assert.Nil(t, got.OSConfidence, "a manual OS has no detection confidence")

	scan(91)
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Nil(t, got.OSConfidence, "a scan must not bring the confidence back under a manual OS")

	got, err = repo.SetManualOS(ctx, stored.ID, nil)
	require.NoError(t, err)
	require.NotNil(t, got.OSConfidence)
	assert.Equal(t, 91, *got.OSConfidence, "automatic restores the last detected confidence")
}

// TestHostRepository_UpdateHost_ManualOSKeepsConfidenceInDetails: saving an OS
// through UpdateHost clears os_confidence but keeps nmap's value in
// os_details.accuracy.
func TestHostRepository_UpdateHost_ManualOSKeepsConfidenceInDetails(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.59"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "")
	require.NoError(t, err)
	family, acc := "Linux", 77
	h.OSFamily, h.OSConfidence = &family, &acc
	require.NoError(t, repo.CreateOrUpdate(ctx, h))

	newFamily := "BSD"
	got, err := repo.UpdateHost(ctx, h.ID, UpdateHostInput{OSFamily: &newFamily})
	require.NoError(t, err)
	assert.Nil(t, got.OSConfidence)
	var details map[string]any
	require.NoError(t, json.Unmarshal(got.OSDetails, &details))
	assert.EqualValues(t, 77, details["accuracy"])
}
