//go:build integration

package scanning

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// #1907: discovery_count counts sightings by discovery, so storing scan
// results leaves it alone, whether or not the scan detected an OS.
func TestStoreHostResults_LeavesDiscoveryCount(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	const ip = "10.48.71.1"
	jobID := uuid.New()
	createScanJobForTest(t, ctx, database, jobID, ip+"/32")

	scan := func(host Host) {
		t.Helper()
		host.Address, host.Status = ip, db.HostStatusUp
		_, _, err := storeHostResults(ctx, database, jobID, []Host{host})
		require.NoError(t, err)
	}
	requireCount := func(want int, msg string) {
		t.Helper()
		var got int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT discovery_count FROM hosts WHERE ip_address = $1::inet`, ip).Scan(&got))
		assert.Equal(t, want, got, msg)
	}
	ports := Host{Ports: []Port{{Number: 22, Protocol: "tcp", State: "open"}}}
	detected := Host{OSName: "Linux 6.1", OSFamily: "Linux", OSAccuracy: 95, OSMethod: osMethodNmap}

	scan(detected)
	requireCount(0, "a host only scans have seen")

	discovery := db.NewDiscoveryRepository(database)
	for range 2 {
		require.NoError(t, discovery.UpdateDiscoveredHost(ctx, &db.DiscoveredHost{
			IPAddress: ip, Status: db.HostStatusUp, Method: db.DiscoveryMethodPing,
		}))
	}
	requireCount(2, "two sightings by discovery")

	scan(ports)
	requireCount(2, "a port scan")
	scan(detected)
	requireCount(2, "a scan that detects an OS")
}

// #1908: os_detected_at is when the latest scan detected an OS. A scan without
// a detection leaves it alone, and so does a user who sets or confirms the OS.
// Scans still record what they detect on such a host, in os_details, so the
// time moves with that.
func TestStoreHostResults_OSDetectedAt(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	const ip = "10.48.71.2"
	jobID := uuid.New()
	createScanJobForTest(t, ctx, database, jobID, ip+"/32")
	hostRepo := db.NewHostRepository(database)

	get := func() *db.Host {
		t.Helper()
		host, err := hostRepo.GetByIP(ctx, db.IPAddr{IP: net.ParseIP(ip)})
		require.NoError(t, err)
		return host
	}
	scan := func(host Host) *db.Host {
		t.Helper()
		host.Address, host.Status = ip, db.HostStatusUp
		host.ownershipSnapshot = scanSnapshot(t, database)
		_, _, err := storeHostResults(ctx, database, jobID, []Host{host})
		require.NoError(t, err)
		return get()
	}
	requireTime := func(want time.Time, host *db.Host, msg string) {
		t.Helper()
		require.NotNil(t, host.OSDetectedAt, msg)
		assert.True(t, want.Equal(*host.OSDetectedAt), "%s: want %s, got %s", msg, want, host.OSDetectedAt)
	}
	// requireDetected scans with a detection, a minute after the previous one,
	// and checks that its time is stored. The times are well in the past, so
	// that the database's clock may differ from this one's.
	observedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	requireDetected := func(host Host, msg string) time.Time {
		t.Helper()
		observedAt = observedAt.Add(time.Minute)
		host.answeredAt = observedAt
		requireTime(observedAt, scan(host), msg)
		return observedAt
	}
	ports := Host{Ports: []Port{{Number: 22, Protocol: "tcp", State: "open"}}}
	linux := Host{OSName: "Linux 6.1", OSFamily: "Linux", OSAccuracy: 95, OSMethod: osMethodNmap}
	windows := Host{OSName: "Windows 10", OSFamily: "Windows", OSAccuracy: 60, OSMethod: osMethodSMB}

	assert.Nil(t, scan(ports).OSDetectedAt, "no OS detected yet")
	first := requireDetected(linux, "first detection")
	requireTime(first, scan(ports), "a scan that detects no OS")
	second := requireDetected(windows, "a later detection")

	id := get().ID
	_, err := hostRepo.ConfirmOS(ctx, id, db.SeenOS{Family: "Windows", Name: "Windows 10"})
	require.NoError(t, err)
	requireTime(second, get(), "confirming the OS")
	third := requireDetected(linux, "a detection on a host with a confirmed OS")
	require.NotNil(t, get().OSName)
	assert.Equal(t, "Windows 10", *get().OSName, "the confirmed OS stays")

	_, err = hostRepo.SetManualOS(ctx, id, &db.ManualOS{Family: "BSD", Name: "FreeBSD"})
	require.NoError(t, err)
	requireTime(third, get(), "setting the OS by hand")
	fourth := requireDetected(linux, "a detection on a host with a manual OS")
	requireTime(fourth, scan(ports), "a scan that detects no OS on a host with a manual OS")

	// Automatic restores the detected OS, and the time is that of its detection.
	restored, err := hostRepo.SetManualOS(ctx, id, nil)
	require.NoError(t, err)
	require.NotNil(t, restored.OSName)
	assert.Equal(t, "Windows 10", *restored.OSName)
	requireTime(second, restored, "automatic restores the direct SMB detection")
}
